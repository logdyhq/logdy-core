package http

import (
	"sync"
	"sync/atomic"
)

// The chart asks the same question every tick: same query, same facet
// selection, same group — over a buffer that only grows. Evaluating the
// filter per record per tick (a JSON parse each) made every refresh cost a
// full scan; this keeps the answer and only evaluates what arrived since.
//
// The cache is the incremental histogram: matched records are remembered per
// question, new records are evaluated as they come, and every tick buckets
// the remembered set — O(matches), not O(records × parse).

type histMatch struct {
	seq uint64
	ts  int64
	// group is the record's group value and extra points at the remaining
	// values of a multi-valued facet. A layout facet holds one value per
	// record: the common case stores a plain string and a nil pointer, so the
	// entry is 48 bytes (the slice header would have been 24 more, tens of MB
	// for a full-buffer question).
	group string
	extra *[]string
	// The facet selection is applied when bucketing, not when matching, so a
	// facet click filters remembered matches instead of re-walking the
	// buffer. That needs the record's facet range and origin: the arena
	// position and origin id packed as originID<<12 | facetCount.
	base uint32
	pack uint32
}

// facetCount and originID unpack the selection context.
func (m *histMatch) facetCount() uint16 { return uint16(m.pack & 0xfff) }
func (m *histMatch) originID() uint32   { return m.pack >> 12 }

const histMatchSize = 48

// histView is one facet selection's view of a state: the indexes of the
// remembered matches that carry the selection, their time range and how far
// into the state's matches the view has absorbed. It costs 4 bytes per
// matched entry, so a selection costs an index list — not another match array
// and not a walk.
type histView struct {
	indexes      []uint32
	minTs, maxTs int64
	counted      int    // the state's matched length the view has absorbed
	pruned       uint32 // the state's prune generation the indexes are valid for
}

// histViewsCap bounds the selections one state remembers (an index list per
// selection).
const histViewsCap = 8

// histCacheBytes caps the total memory the histogram's remembered matches may
// hold. The 2x-buffer allowance was unbounded: at the 1M-record limit it was
// 2M entries (~110MB).
const histCacheBytes = 64 << 20

type histState struct {
	// mu guards the state (its matches, range, watermark and views). The reads
	// of one question serialize on it; different questions run in parallel.
	mu sync.Mutex
	// scannedUpTo is the highest sequence evaluated for this question.
	scannedUpTo uint64
	// evaluated counts records the filter ever saw, for the scan report.
	evaluated int64
	// matched is sorted by seq and append-only (fills are gated by
	// scannedUpTo): a dense slice at ~48B an entry against ~80B+ of map
	// slot. Pruning drops from the front.
	matched []histMatch
	// minTs and maxTs are the matches' timestamp range, kept as the matches
	// are appended (and recomputed when the front is pruned): the chart's
	// axis without walking the matches.
	minTs, maxTs int64
	// views maps a facet selection key to its index view of matched.
	views map[string]*histView
	// pruned bumps whenever the front of matched is resliced: the views'
	// indexes are no longer valid and their next read rebuilds them.
	pruned uint32
	// matchedLen mirrors len(matched) for the budget accounting under histMu
	// (a read holding mu may ask the cache to drop the state, so the cache
	// cannot take mu to measure the states).
	matchedLen atomic.Int64
}

const histStateCap = 4

// histEntryCap bounds the TOTAL cached match entries across questions. An
// entry costs ~80 bytes (map slot + histMatch + groups); one question can
// match the whole buffer, so the question count alone is no budget — four
// full matches of a 200k buffer cost ~100MB of live heap.
const histEntryCap = 250_000

// dropHistState forgets a question's cache (it outgrew its budget).
func (c *ClientsStruct) dropHistState(key string) {
	delete(c.histStates, key)
	for i, k := range c.histOrder {
		if k == key {
			c.histOrder = append(c.histOrder[:i], c.histOrder[i+1:]...)
			break
		}
	}
}

// histBudgetEntries is how many match entries the histogram cache may hold
// for a buffer of bufferCount records: one full-buffer question always fits
// (nothing smaller would keep a full-buffer chart warm), the second (the
// query's ungrouped/grouped pair) where the byte cap allows. The cap bounds
// what the buffer-scaled allowance used to leave unbounded: 2x the 1M-record
// limit was 2M entries (~110MB).
func histBudgetEntries(bufferCount int) int {
	budget := histEntryCap
	if bufferCount*2 > budget {
		budget = bufferCount * 2
	}
	if capEntries := histCacheBytes / histMatchSize; budget > capEntries {
		budget = capEntries
	}
	if budget < bufferCount {
		budget = bufferCount
	}
	return budget
}

// histStateFor returns the state for one question, creating or evicting as
// needed. Callers hold histMu. bufferCount is the current record count: the
// cache budget scales with it, because one entry per record is the natural
// ceiling and anything smaller would make a full-buffer chart cold forever.
func (c *ClientsStruct) histStateFor(key string, bufferCount int) *histState {
	if c.histStates == nil {
		c.histStates = map[string]*histState{}
	}
	if state, ok := c.histStates[key]; ok {
		return state
	}

	// budget by entries: evict the oldest questions until a worst-case new
	// question (the whole buffer matching) fits
	total := 0
	for _, s := range c.histStates {
		total += int(s.matchedLen.Load())
	}
	budget := histBudgetEntries(bufferCount)
	for len(c.histOrder) > 0 && total+bufferCount > budget {
		oldest := c.histOrder[0]
		c.histOrder = c.histOrder[1:]
		if s, ok := c.histStates[oldest]; ok {
			total -= int(s.matchedLen.Load())
		}
		delete(c.histStates, oldest)
	}

	if len(c.histOrder) >= histStateCap {
		oldest := c.histOrder[0]
		c.histOrder = c.histOrder[1:]
		delete(c.histStates, oldest)
	}

	state := &histState{}
	c.histStates[key] = state
	c.histOrder = append(c.histOrder, key)
	return state
}
