package http

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/logdyhq/logdy-core/models"
)

// queryMemoLimit is how many distinct queries keep a verdict memo.
const queryMemoLimit = 4

// queryMemo remembers the expression filter's verdict per record for one query.
//
// The records read, the facet count and the histogram all evaluate the same
// expression over the same buffer, and an evaluation parses the record's JSON
// (a dominant cost — a full-buffer query scan is seconds). The memo turns the
// three scans into one evaluation per record, and a later poll only evaluates
// what arrived since.
type queryMemo struct {
	mu   sync.Mutex
	base uint64
	vals []uint8 // 0 unknown, 1 matches, 2 does not match
}

func newQueryMemo() *queryMemo { return &queryMemo{} }

// get returns the recorded verdict, when there is one for the record.
func (m *queryMemo) get(seq uint64) (bool, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if seq < m.base {
		return false, false
	}
	idx := seq - m.base
	if idx >= uint64(len(m.vals)) {
		return false, false
	}
	switch m.vals[idx] {
	case 1:
		return true, true
	case 2:
		return false, true
	}
	return false, false
}

// put records the verdict for one record.
func (m *queryMemo) put(seq uint64, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if seq < m.base {
		return
	}
	idx := int(seq - m.base)
	if idx >= len(m.vals) {
		// geometric growth: appending one record at a time would copy the
		// whole verdict slice per record (a full scan became quadratic)
		next := len(m.vals) * 2
		if next <= idx {
			next = idx + 1
		}
		grown := make([]uint8, next)
		copy(grown, m.vals)
		m.vals = grown
	}
	if ok {
		m.vals[idx] = 1
	} else {
		m.vals[idx] = 2
	}
}

// prune drops the verdicts of records the ring has evicted: the sequences are
// contiguous, so the front goes in one reslice.
func (m *queryMemo) prune(firstSeq uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if firstSeq <= m.base {
		return
	}
	drop := firstSeq - m.base
	if drop >= uint64(len(m.vals)) {
		m.vals = nil
		m.base = firstSeq
		return
	}
	m.vals = m.vals[drop:]
	m.base = firstSeq
}

// queryMemoEntry is one memo and when it was last asked for.
type queryMemoEntry struct {
	memo     *queryMemo
	lastUsed time.Time
}

// queryFilter builds the expression filter for a query with its verdicts
// memoised across requests and endpoints — the filter has the same signature,
// so every read path picks the memo up without knowing about it.
func (c *ClientsStruct) queryFilter(query string) (func(models.Message) (bool, error), error) {
	base, err := buildQueryFilter(query)
	if err != nil || base == nil {
		return base, err
	}

	memo := c.queryMemoFor(query)

	return func(msg models.Message) (bool, error) {
		if ok, found := memo.get(msg.Seq); found {
			return ok, nil
		}
		ok, err := base(msg)
		if err != nil {
			// an evaluation error is not a verdict: do not remember it
			return false, err
		}
		memo.put(msg.Seq, ok)
		return ok, nil
	}, nil
}

// queryMemoFor returns the memo of a query, pruning evicted records and
// keeping only a handful of recent queries.
func (c *ClientsStruct) queryMemoFor(query string) *queryMemo {
	key := strings.TrimSpace(query)

	// the window is read before the memo lock: the two locks never nest in
	// this direction elsewhere
	firstSeq := c.Window().FirstSeq

	c.queryMemoMu.Lock()
	defer c.queryMemoMu.Unlock()

	if c.queryMemos == nil {
		c.queryMemos = map[string]*queryMemoEntry{}
	}
	if entry, ok := c.queryMemos[key]; ok {
		entry.lastUsed = time.Now()
		entry.memo.prune(firstSeq)
		return entry.memo
	}

	// make room: the least recently asked query goes
	for len(c.queryMemos) >= queryMemoLimit {
		oldest := ""
		var when time.Time
		for name, entry := range c.queryMemos {
			if oldest == "" || entry.lastUsed.Before(when) {
				oldest, when = name, entry.lastUsed
			}
		}
		delete(c.queryMemos, oldest)
	}

	memo := newQueryMemo()
	memo.base = firstSeq
	c.queryMemos[key] = &queryMemoEntry{memo: memo, lastUsed: time.Now()}
	return memo
}

// withRequestContext makes a record-by-record filter stop when the client goes
// away: a cancelled request ends the scan instead of pinning CPU until the
// scan budget is used up (an expensive Breser expression over a large window).
func withRequestContext(ctx context.Context, filter func(models.Message) (bool, error)) func(models.Message) (bool, error) {
	if filter == nil || ctx == nil {
		return filter
	}
	return func(msg models.Message) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return filter(msg)
	}
}
