package http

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
	// entry is 40 bytes (the slice header would have been 24 more, tens of MB
	// for a full-buffer question).
	group string
	extra *[]string
}

type histState struct {
	// scannedUpTo is the highest sequence evaluated for this question.
	scannedUpTo uint64
	// evaluated counts records the filter ever saw, for the scan report.
	evaluated int64
	// matched is sorted by seq and append-only (fills are gated by
	// scannedUpTo): a dense slice at ~40B an entry against ~80B+ of map
	// slot. Pruning drops from the front.
	matched []histMatch
	// minTs and maxTs are the matches' timestamp range, kept as the matches
	// are appended (and recomputed when the front is pruned): the chart's
	// axis without walking the matches.
	minTs, maxTs int64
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
		total += len(s.matched)
	}
	budget := histEntryCap
	if bufferCount*2 > budget {
		budget = bufferCount * 2
	}
	for len(c.histOrder) > 0 && total+bufferCount > budget {
		oldest := c.histOrder[0]
		c.histOrder = c.histOrder[1:]
		if s, ok := c.histStates[oldest]; ok {
			total -= len(s.matched)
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
