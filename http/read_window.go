package http

import (
	"github.com/logdyhq/logdy-core/models"
)

// ReadWindowRequest describes a bounded read of the message buffer.
//
// Exactly one paging mode applies:
//
//   - After != nil: messages with Seq > *After, oldest first (paging forward)
//   - Around != nil: a window centred on that seq, ordered by seq
//   - otherwise: the newest Tail messages (what an agent asking "what just
//     broke" wants)
type ReadWindowRequest struct {
	After      *uint64
	Around     *uint64
	Before     int
	AfterCount int
	Tail       int

	// Limit caps the returned messages (<=0: no cap).
	Limit int
	// Scan caps how many buffered messages are examined (<=0: no cap). A
	// filtered read needs it: a query that matches nothing would otherwise walk
	// the entire buffer on every poll.
	Scan int
	// Bytes caps the summed payload size of the returned messages (<=0: no cap).
	Bytes int

	// Filter decides whether a message is returned. It runs without the ring
	// lock held, so evaluating a query cannot stall ingest.
	Filter func(models.Message) (bool, error)
}

// ReadWindowResult is one bounded read plus what a client needs to page on.
type ReadWindowResult struct {
	Window  WindowInfo
	Dropped uint64
	Scanned int
	// Truncated means a cap (limit, bytes or scan) cut the read short, not that
	// the buffer simply ended.
	Truncated bool
	// NextSeq is the seq to continue after. Zero means "nothing to continue
	// from" (empty buffer, or the read reached the end).
	NextSeq uint64
	Items   []models.Message
}

// ReadWindow copies the records a request needs while holding the ring lock and
// evaluates the filter afterwards. The copy is bounded by Scan (filtered reads)
// or by the requested limit (plain reads), so a request costs what it returns
// rather than what is buffered.
func (c *ClientsStruct) ReadWindow(req ReadWindowRequest) (ReadWindowResult, error) {
	c.ringMu.RLock()

	window := c.windowLocked()
	size := window.Count
	result := ReadWindowResult{Window: window}

	bound := req.Limit
	if req.Filter != nil {
		bound = req.Scan
	}

	switch {
	case req.After != nil:
		result.Dropped = gapFor(*req.After, window)
		from := c.indexOfFirstAfter(*req.After)
		available := size - from
		take := available
		if bound > 0 && take > bound {
			take = bound
		}
		candidates := c.ring.Slice(from, from+take)
		c.ringMu.RUnlock()

		result.Truncated = take < available

		return applyReadFilter(result, candidates, req)

	case req.Around != nil:
		idx := c.indexOfNearest(*req.Around)
		before := req.Before
		if before < 0 {
			before = 0
		}
		after := req.AfterCount
		if after < 0 {
			after = 0
		}

		from := idx - before
		if from < 0 {
			from = 0
		}
		to := idx + after + 1
		if to > size {
			to = size
		}

		items := c.ring.Slice(from, to)
		c.ringMu.RUnlock()

		result.Dropped = gapFor(*req.Around, window)
		result.Scanned = len(items)
		result.Items = items
		if len(items) > 0 {
			result.NextSeq = items[len(items)-1].Seq
		}

		return result, nil

	default:
		tail := req.Tail
		if tail <= 0 {
			tail = req.Limit
		}
		if tail < 0 {
			tail = 0
		}

		if req.Filter == nil {
			from := size - tail
			if from < 0 {
				from = 0
			}
			items := c.ring.Slice(from, size)
			c.ringMu.RUnlock()

			// The byte cap applies to tail reads as well: a page of very large
			// lines must not be able to ignore it just because no filter ran.
			return applyReadFilter(result, items, req)
		}

		// A filtered tail read wants the newest matching records. Examine the
		// newest Scan records (not just the newest Limit ones, or a query for a
		// rare line would come back empty while matches sit further back), then
		// keep the newest matches and hand them back oldest first.
		examined := size
		if req.Scan > 0 && examined > req.Scan {
			examined = req.Scan
		}
		from := size - examined
		if from < 0 {
			from = 0
		}
		items := c.ring.Slice(from, size)
		c.ringMu.RUnlock()

		return applyTailFilter(result, items, req)
	}
}

// applyReadFilter walks candidates oldest-first, keeping matching records until
// a limit, byte or scan cap is hit.
func applyReadFilter(result ReadWindowResult, candidates []models.Message, req ReadWindowRequest) (ReadWindowResult, error) {
	items := make([]models.Message, 0, len(candidates))
	bytes := 0
	scanned := 0
	lastSeq := uint64(0)

	for _, msg := range candidates {
		scanned++
		lastSeq = msg.Seq

		matched := true
		if req.Filter != nil {
			ok, err := req.Filter(msg)
			if err != nil {
				return result, err
			}
			matched = ok
		}
		if !matched {
			continue
		}

		if req.Limit > 0 && len(items) >= req.Limit {
			result.Truncated = true
			break
		}
		if req.Bytes > 0 && len(items) > 0 && bytes+messagePayloadSize(msg) > req.Bytes {
			result.Truncated = true
			break
		}

		items = append(items, msg)
		bytes += messagePayloadSize(msg)
	}

	if req.Scan > 0 && scanned > req.Scan {
		scanned = req.Scan
		result.Truncated = true
	}

	result.Items = items
	result.Scanned = scanned
	result.NextSeq = lastSeq

	return result, nil
}

// applyTailFilter keeps the newest matching records of a candidate window,
// bounded by the limit and byte caps, and returns them oldest first.
func applyTailFilter(result ReadWindowResult, candidates []models.Message, req ReadWindowRequest) (ReadWindowResult, error) {
	matches := make([]models.Message, 0, len(candidates))
	scanned := 0

	for _, msg := range candidates {
		scanned++

		if req.Filter != nil {
			ok, err := req.Filter(msg)
			if err != nil {
				return result, err
			}
			if !ok {
				continue
			}
		}

		matches = append(matches, msg)
	}

	selected := make([]models.Message, 0, len(matches))
	bytes := 0
	for i := len(matches) - 1; i >= 0; i-- {
		if req.Limit > 0 && len(selected) >= req.Limit {
			result.Truncated = true
			break
		}
		size := messagePayloadSize(matches[i])
		if req.Bytes > 0 && len(selected) > 0 && bytes+size > req.Bytes {
			result.Truncated = true
			break
		}

		selected = append(selected, matches[i])
		bytes += size
	}

	reverseMessages(selected)

	result.Items = selected
	result.Scanned = scanned
	if len(selected) > 0 {
		result.NextSeq = selected[len(selected)-1].Seq
	}

	return result, nil
}

func (c *ClientsStruct) indexOfFirstAfter(seq uint64) int {
	size := c.ring.Len()
	for i := 0; i < size; i++ {
		msg, _ := c.ring.At(i)
		if msg.Seq > seq {
			return i
		}
	}

	return size
}

func (c *ClientsStruct) indexOfNearest(seq uint64) int {
	size := c.ring.Len()
	if size == 0 {
		return 0
	}

	for i := 0; i < size; i++ {
		msg, _ := c.ring.At(i)
		if msg.Seq >= seq {
			return i
		}
	}

	return size - 1
}

// gapFor is how many messages between the cursor and the oldest retained record
// were evicted before this request could read them.
func gapFor(after uint64, window WindowInfo) uint64 {
	if window.Count == 0 || after+1 >= window.FirstSeq {
		return 0
	}

	return window.FirstSeq - after - 1
}

func messagePayloadSize(m models.Message) int {
	return len(m.Content) + len(m.JsonContent)
}

func reverseMessages(items []models.Message) []models.Message {
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}

	return items
}
