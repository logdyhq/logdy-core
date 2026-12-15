package http

import (
	"sort"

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
	// BeforeSeq pages backwards: the window holds messages with Seq < *BeforeSeq
	// and keeps the newest matches, which is what scrolling up needs.
	BeforeSeq *uint64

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
	// FromTs and ToTs are the timestamps the caller wants (0: unbounded). They
	// narrow the scan itself on a buffer whose timestamps are non-decreasing: the
	// read then binary-searches the window instead of walking records it cannot
	// match. The filter still runs, so a stale bound costs nothing but a re-check.
	FromTs int64
	ToTs   int64

	// Facets, when set, is called for every record the filter matched so the read
	// can count facets over the whole scanned window instead of only the page it
	// returns. It is called whether or not the record fits in the page.
	Facets func(models.Message) []models.Facet
	// LayoutFacets marks Facets as the layout's own counter (clients.FacetsFor):
	// the facet scan may then read the arena in place instead of
	// materialising every message.
	LayoutFacets bool
	// CacheKey names the facet question (query, selection, window): the same
	// key over a growing buffer counts only the rows that arrived since the
	// last read. Empty means no incremental state.
	CacheKey string
	// FacetMatch is the UI's facet selection, compiled against the arena's
	// name ids (AND across names, OR within one). It is checked against the
	// indexed facets — the arena or the memo — so a facet-only filter never
	// materialises a record. Only Filter (the expression query) needs the body.
	FacetMatch *facetSelector
	// SelfExclude makes the facet count per group: a group counts a row that
	// matches every selected name except its own, so the sidebar keeps the
	// sibling values of a selected group (and several values of one group can
	// be picked). The other groups' counts keep the whole selection.
	SelfExclude bool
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
	// Facets are the facet counts over the scanned window: name -> value ->
	// count. Nil unless the request asked for them.
	Facets map[string]map[string]int
	// FacetRecords is how many matching records those counts cover.
	FacetRecords int
}

// tsBoundsLocked returns the [lo, hi) slice of the ring whose timestamps fall in
// the request's time window.
//
// Without a window, or on a buffer that is not sorted by time, it is the whole
// ring: a backdated feed must behave exactly as it did before, only slower.
func (c *ClientsStruct) tsBoundsLocked(req ReadWindowRequest) (int, int) {
	size := c.ring.Len()

	if (req.FromTs <= 0 && req.ToTs <= 0) || !c.tsSorted {
		return 0, size
	}

	lo := 0
	if req.FromTs > 0 {
		lo = sort.Search(size, func(i int) bool {
			msg, ok := c.ring.At(i)

			return !ok || msg.Ts >= req.FromTs
		})
	}

	hi := size
	if req.ToTs > 0 {
		hi = sort.Search(size, func(i int) bool {
			msg, ok := c.ring.At(i)

			return !ok || msg.Ts > req.ToTs
		})
	}

	if hi < lo {
		hi = lo
	}

	return lo, hi
}

// ReadWindow copies the records a request needs while holding the ring lock and
// evaluates the filter afterwards. The copy is bounded by Scan (filtered reads)
// or by the requested limit (plain reads), so a request costs what it returns
// rather than what is buffered.
func (c *ClientsStruct) ReadWindow(req ReadWindowRequest) (ReadWindowResult, error) {
	c.ringMu.RLock()

	window := c.windowLocked()
	result := ReadWindowResult{Window: window}

	// A time window narrows the scan itself when the buffer is time-sorted, so a
	// five minute selection does not walk a day of records.
	lo, hi := c.tsBoundsLocked(req)

	bound := req.Limit
	if req.Filter != nil || req.Facets != nil || req.FacetMatch != nil {
		// A facet count describes the whole examined window, so the window has to
		// be the scan budget rather than the page size.
		bound = req.Scan
	}

	switch {
	case req.After != nil:
		result.Dropped = gapFor(*req.After, window)
		from := c.indexOfFirstAfter(*req.After)
		if from < lo {
			from = lo
		}
		if from > hi {
			from = hi
		}
		available := hi - from
		take := available
		if bound > 0 && take > bound {
			take = bound
		}
		candidates := c.ring.Slice(from, from+take)

		result.Truncated = take < available

		if req.Filter == nil {
			out, err := c.applyReadRows(result, candidates, req)
			c.ringMu.RUnlock()
			return out, err
		}
		c.ringMu.RUnlock()

		return c.applyReadFilter(result, c.rowsToMessages(candidates), req)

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
		if from < lo {
			from = lo
		}
		to := idx + after + 1
		if to > hi {
			to = hi
		}

		items := c.rowsToMessages(c.ring.Slice(from, to))
		c.ringMu.RUnlock()

		result.Dropped = gapFor(*req.Around, window)
		result.Scanned = len(items)
		result.Items = items
		if len(items) > 0 {
			result.NextSeq = items[len(items)-1].Seq
		}

		return result, nil

	case req.BeforeSeq != nil:
		to := c.indexOfFirstAtOrAfter(*req.BeforeSeq)
		if to > hi {
			to = hi
		}
		budget := to - lo
		if req.Scan > 0 && budget > req.Scan {
			budget = req.Scan
		}
		tail := req.Tail
		if tail <= 0 {
			tail = req.Limit
		}
		if tail < 0 {
			tail = 0
		}
		if req.Filter == nil {
			// the scroll-up page (with or without a selection): the newest
			// matches below the cursor, within the scan budget; the walk reads
			// the ring in place and stops once the page is full
			out, err := c.applyTailScan(result, req, lo, to, budget)
			c.ringMu.RUnlock()
			return out, err
		}
		rows := windowedTail(c.ring.Slice(lo, to), req, budget)
		candidates := c.rowsToMessages(rows)
		c.ringMu.RUnlock()

		result.Scanned = len(candidates)
		return c.applyTailFilter(result, candidates, req)

	default:
		tail := req.Tail
		if tail <= 0 {
			tail = req.Limit
		}
		if tail < 0 {
			tail = 0
		}

		if req.Filter == nil && req.Facets == nil && req.FacetMatch == nil {
			// Even without a query the time window decides what the page
			// holds: the newest rows OF THE WINDOW, not the newest rows of
			// the buffer (which a zoom outside them would never see). A
			// request with no limit still asks for nothing.
			//
			// A facet selection is a filter too: with one the read must scan
			// the window for the newest matches, not just filter the newest
			// Limit rows.
			var items []models.Message
			if tail > 0 {
				items = c.rowsToMessages(c.tailRows(lo, hi, tail, req))
			}
			c.ringMu.RUnlock()

			// The byte cap applies to tail reads as well: a page of very large
			// lines must not be able to ignore it just because no filter ran.
			return c.applyReadFilter(result, items, req)
		}

		// A filtered tail read wants the newest matching records. Examine the
		// newest Scan records (not just the newest Limit ones, or a query for a
		// rare line would come back empty while matches sit further back), then
		// keep the newest matches and hand them back oldest first.
		budget := hi - lo
		if req.Scan > 0 && budget > req.Scan {
			budget = req.Scan
		}
		if req.Filter == nil {
			// no expression filter: the rows carry everything the scan needs
			// (the selection and the facet count read the index), so the scan
			// stops once the page is full unless facets are being counted
			out, err := c.applyTailScan(result, req, lo, hi, budget)
			c.ringMu.RUnlock()
			return out, err
		}
		rows := windowedTail(c.ring.Slice(lo, hi), req, budget)
		items := c.rowsToMessages(rows)
		c.ringMu.RUnlock()

		return c.applyTailFilter(result, items, req)
	}
}

// applyReadRows is applyReadFilter without an expression filter: the scan
// walks rows, checks the selection and counts facets from the index, and only
// the returned page is turned into messages. Callers hold ringMu.
func (c *ClientsStruct) applyReadRows(result ReadWindowResult, rows []models.Row, req ReadWindowRequest) (ReadWindowResult, error) {
	epoch := uint64(0)
	if set := c.currentSet(); set != nil {
		epoch = set.Epoch()
	}

	items := make([]models.Message, 0, len(rows))
	bytes := 0
	scanned := 0
	lastSeq := uint64(0)
	lastIncluded := uint64(0)
	full := false
	var byName []map[string]int

	for _, row := range rows {
		if outsideWindow(req, row.Ts) {
			continue
		}

		scanned++
		lastSeq = row.Seq

		if req.FacetMatch != nil && !c.rowMatchesFacets(row, req.FacetMatch, epoch) {
			continue
		}

		// Facets describe the filtered window, not the page: keep counting
		// after the page is full so a facet count never depends on the page
		// size.
		if req.Facets != nil {
			if c.facetEpochOf(row.Seq) == epoch && row.FacetCount > 0 {
				byName = c.facets.tallyByName(row.FacetBase, row.FacetCount, byName)
			} else if facets, ok := c.cachedRowFacets(row.Seq, epoch); ok {
				result.Facets = addFacetCounts(result.Facets, facets)
			} else {
				result.Facets = addFacetCounts(result.Facets, req.Facets(c.rowMessage(row)))
			}
		}

		if full {
			continue
		}

		if req.Limit > 0 && len(items) >= req.Limit {
			result.Truncated = true
			full = true
			continue
		}

		msg := c.rowMessage(row)
		if req.Bytes > 0 && len(items) > 0 && bytes+messagePayloadSize(msg) > req.Bytes {
			result.Truncated = true
			full = true
			continue
		}

		items = append(items, msg)
		bytes += messagePayloadSize(msg)
		lastIncluded = msg.Seq
	}

	c.mergeNameCounts(&result.Facets, byName)

	if req.Scan > 0 && scanned > req.Scan {
		scanned = req.Scan
		result.Truncated = true
	}

	result.Items = items
	result.Scanned = scanned

	// Continue after the last returned record. Using the last scanned one would
	// skip records when the page filled before the scan window ended.
	result.NextSeq = lastIncluded
	if len(items) == 0 {
		result.NextSeq = lastSeq
	}

	return result, nil
}

// applyTailRows is the tail read without an expression filter: it walks the
// rows, checks the facet selection and counts facets from the index, and only
// the returned page is turned into messages. Callers hold ringMu.
// tailRows returns the newest tail window rows of [lo, hi), oldest first. It
// walks backwards from the newest row and stops as soon as the page is full:
// the whole window is never copied just to take its tail.
func (c *ClientsStruct) tailRows(lo, hi, tail int, req ReadWindowRequest) []models.Row {
	if tail <= 0 || hi <= lo {
		return nil
	}
	rows := make([]models.Row, 0, tail)
	for i := hi - 1; i >= lo && len(rows) < tail; i-- {
		row, ok := c.ring.At(i)
		if !ok {
			break
		}
		if outsideWindow(req, row.Ts) {
			continue
		}
		rows = append(rows, row)
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows
}

// applyTailScan examines the newest rows of [lo, hi) within the time window and
// the scan budget and returns the page: the newest Limit matches, oldest first.
// It walks backwards from the newest row and stops once the page is full — a
// facet selection over a buffer that is 99.9% one value must not copy and walk
// the whole buffer to return the newest 500 rows. The facet counts, when asked
// for, need the whole scanned window, so that walk continues. The caller holds
// ringMu; the rows are read in place.
func (c *ClientsStruct) applyTailScan(result ReadWindowResult, req ReadWindowRequest, lo, hi, budget int) (ReadWindowResult, error) {
	epoch := uint64(0)
	if set := c.currentSet(); set != nil {
		epoch = set.Epoch()
	}

	counting := req.Facets != nil
	var byName []map[string]int
	capHint := budget
	if req.Limit > 0 && req.Limit < capHint {
		capHint = req.Limit
	}
	if capHint < 0 {
		capHint = 0
	}
	if capHint > 4096 {
		capHint = 4096
	}
	page := make([]models.Row, 0, capHint)
	scanned := 0
	more := false

	for i := hi - 1; i >= lo; i-- {
		if budget > 0 && scanned >= budget {
			more = true
			break
		}
		row, ok := c.ring.At(i)
		if !ok {
			break
		}
		if outsideWindow(req, row.Ts) {
			continue
		}
		scanned++

		if req.FacetMatch != nil && !c.rowMatchesFacets(row, req.FacetMatch, epoch) {
			continue
		}

		if counting {
			if c.facetEpochOf(row.Seq) == epoch && row.FacetCount > 0 {
				byName = c.facets.tallyByName(row.FacetBase, row.FacetCount, byName)
			} else if facets, ok := c.cachedRowFacets(row.Seq, epoch); ok {
				result.Facets = addFacetCounts(result.Facets, facets)
			} else {
				result.Facets = addFacetCounts(result.Facets, req.Facets(c.rowMessage(row)))
			}
		}

		if req.Limit > 0 && len(page) >= req.Limit {
			// the page is full: this match (and those older) are not returned
			more = true
			if !counting {
				break
			}
			continue
		}
		page = append(page, row)
	}

	c.mergeNameCounts(&result.Facets, byName)

	selected := make([]models.Message, 0, len(page))
	bytes := 0
	for _, row := range page {
		msg := c.rowMessage(row)
		size := messagePayloadSize(msg)
		if req.Bytes > 0 && len(selected) > 0 && bytes+size > req.Bytes {
			result.Truncated = true
			break
		}
		selected = append(selected, msg)
		bytes += size
	}
	reverseMessages(selected)

	result.Items = selected
	result.Scanned = scanned
	if more {
		result.Truncated = true
	}
	if len(selected) > 0 {
		result.NextSeq = selected[len(selected)-1].Seq
	}

	return result, nil
}

// mergeNameCounts folds the name-id indexed counts into the result. Callers
// hold ringMu. A name can already have counts from stale-epoch rows, so the
// merge adds instead of replacing.
func (c *ClientsStruct) mergeNameCounts(counts *map[string]map[string]int, byName []map[string]int) {
	if byName == nil {
		return
	}
	for id, values := range byName {
		if len(values) == 0 {
			continue
		}
		entry := *counts
		if entry == nil {
			entry = map[string]map[string]int{}
			*counts = entry
		}
		name := c.facets.nameOf(uint16(id))
		existing := entry[name]
		if existing == nil {
			entry[name] = values
			continue
		}
		for value, n := range values {
			existing[value] += n
		}
	}
}

// windowedTail keeps the newest records within the time window, up to the
// scan budget. The budget counts WINDOW rows: on an unsorted buffer the
// newest records in the ring can sit far away from the window, and spending
// the budget on them makes a zoom come back empty.
func windowedTail(all []models.Row, req ReadWindowRequest, budget int) []models.Row {
	if req.FromTs == 0 && req.ToTs == 0 {
		if budget > 0 && len(all) > budget {
			return all[len(all)-budget:]
		}
		return all
	}

	if budget <= 0 || budget > len(all) {
		budget = len(all)
	}
	kept := make([]models.Row, 0, budget)
	for i := len(all) - 1; i >= 0 && len(kept) < budget; i-- {
		if outsideWindow(req, all[i].Ts) {
			continue
		}
		kept = append(kept, all[i])
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	return kept
}

// outsideWindow reports whether a record falls outside the requested time
// window. The window is a hard bound on what a read examines.
func outsideWindow(req ReadWindowRequest, ts int64) bool {
	if req.FromTs > 0 && ts < req.FromTs {
		return true
	}
	return req.ToTs > 0 && ts > req.ToTs
}

// FacetCounts counts facet values over the whole scanned window, without
// returning records.
//
// Facets belong to the question ("what is in the buffer for this query"), not to
// the page: a client that scrolled to older records must not see the counts
// change under it.
func (c *ClientsStruct) FacetCounts(req ReadWindowRequest) (ReadWindowResult, error) {
	c.ringMu.RLock()
	window := c.windowLocked()
	result := ReadWindowResult{Window: window}

	lo, hi := c.tsBoundsLocked(req)

	budget := hi - lo
	if req.Scan > 0 && budget > req.Scan {
		budget = req.Scan
	}
	// the facet memo's ceiling follows the window being counted: after a
	// layout change every row is stale and recomputed through it
	if budget > 0 {
		c.facetCacheLimit.Store(int64(budget))
	}

	c.ringMu.RUnlock()

	c.beginScan("facets", int64(budget))
	defer c.endScan("facets")

	// The layout-facets fast path: no filter, so the counting reads the rows
	// and their arena records in place — no message copy, no facet slice,
	// no per-row allocation. Rows from an older layout fall back to the
	// materialised path.
	if req.LayoutFacets && req.Facets != nil && req.Filter == nil {
		epoch := uint64(0)
		if set := c.currentSet(); set != nil {
			epoch = set.Epoch()
		}

		acc := facetCountAcc{}
		sel := req.FacetMatch
		if req.SelfExclude && sel != nil {
			acc.want, acc.exclusive = sel.exclusiveMask()
		}

		// The incremental question: the same key, the same epoch, the same
		// buffer generation and first sequence. Only the rows after the
		// watermark are counted and merged into the remembered counts.
		if req.CacheKey != "" && req.Scan == 0 {
			gen := c.facetCountGen.Load()
			c.facetCountsMu.Lock()
			if state := c.facetStateLocked(req.CacheKey); state != nil &&
				state.epoch == epoch && state.gen == gen && state.firstSeq == window.FirstSeq {
				state.acc.want, state.acc.exclusive = acc.want, acc.exclusive
				start, end := c.ringIndexAfterSeq(state.watermark)
				for start < end {
					chunkEnd := start + 4096
					if chunkEnd > end {
						chunkEnd = end
					}
					// the arena reads (selection, tally) need the ring lock the
					// full scan holds around its chunks
					c.ringMu.RLock()
					rows := c.ring.Slice(start, chunkEnd)
					for _, row := range rows {
						c.countFacetRow(row, &req, sel, epoch, &state.acc)
						if row.Seq > state.watermark {
							state.watermark = row.Seq
						}
					}
					c.ringMu.RUnlock()
					start = chunkEnd
				}
				res := ReadWindowResult{Window: window}
				c.facetResultFromAcc(&res, &state.acc)
				c.facetCountsMu.Unlock()
				return res, nil
			}
			c.facetCountsMu.Unlock()
		}

		// the full scan: newest-first chunks, like windowedTail, until the
		// budget is used
		end := hi
		for end > lo && acc.scanned < budget {
			start := end - 4096
			if start < lo {
				start = lo
			}
			c.ringMu.RLock()
			chunk := c.ring.Slice(start, end)
			for _, row := range chunk {
				if acc.scanned >= budget {
					break
				}
				c.countFacetRow(row, &req, sel, epoch, &acc)
			}
			c.ringMu.RUnlock()
			end = start
		}

		// remember the counts under the question's key for the next read
		if req.CacheKey != "" && req.Scan == 0 {
			c.facetCountsMu.Lock()
			c.facetStatePut(req.CacheKey, &facetCountsState{
				epoch: epoch, firstSeq: window.FirstSeq, watermark: window.LastSeq,
				gen: c.facetCountGen.Load(),
				acc: facetCountAcc{
					byName: acc.byName, stale: acc.stale, origins: acc.origins,
					scanned: acc.scanned, matched: acc.matched,
				},
			})
			c.facetCountsMu.Unlock()
		}

		c.facetResultFromAcc(&result, &acc)
		return result, nil
	}

	c.ringMu.RLock()
	candidates := c.rowsToMessages(windowedTail(c.ring.Slice(lo, hi), req, budget))
	c.ringMu.RUnlock()

	scanned := 0
	matched := 0
	var origins map[string]int
	sel := req.FacetMatch
	want, exclusive := uint64(0), false
	if req.SelfExclude && sel != nil {
		want, exclusive = sel.exclusiveMask()
	}

	for _, msg := range candidates {
		var facets []models.Facet
		if req.Facets != nil {
			facets = req.Facets(msg)
		}

		hit := want
		selected := true
		if sel != nil {
			if exclusive {
				hit = sel.messageHitMask(facets, msg.Origin)
			} else if !sel.matchesMessage(facets, msg.Origin) {
				selected = false
			}
		}

		queryOK := true
		if selected && req.Filter != nil {
			var err error
			queryOK, err = req.Filter(c.materialize(msg))
			if err != nil {
				return result, err
			}
		}

		scanned++
		ok := selected && queryOK && hit == want
		if ok {
			matched++
		}
		c.tickScan("facets", ok)

		if queryOK && req.Facets != nil {
			originQual := want
			if exclusive {
				originQual = want &^ sel.originBitMask
			}
			if hit&originQual == originQual {
				if origins == nil {
					origins = map[string]int{}
				}
				origins[originLabelOf(msg.Origin)]++
			}
		}

		if !selected || !queryOK {
			continue
		}
		if req.Facets != nil {
			if exclusive {
				result.Facets = addFacetCountsMatch(result.Facets, facets, want, hit, sel.nameBits)
			} else {
				result.Facets = addFacetCounts(result.Facets, facets)
			}
		}
	}

	if len(origins) > 0 {
		if result.Facets == nil {
			result.Facets = map[string]map[string]int{}
		}
		result.Facets[ORIGIN_GROUP] = origins
	}

	result.Scanned = scanned
	result.FacetRecords = matched

	return result, nil
}

// applyReadFilter walks candidates oldest-first, keeping matching records until
// a limit, byte or scan cap is hit.
func (c *ClientsStruct) applyReadFilter(result ReadWindowResult, candidates []models.Message, req ReadWindowRequest) (ReadWindowResult, error) {
	items := make([]models.Message, 0, len(candidates))
	bytes := 0
	scanned := 0
	lastSeq := uint64(0)
	lastIncluded := uint64(0)
	full := false

	for _, msg := range candidates {
		if outsideWindow(req, msg.Ts) {
			// The time window is a hard bound and a cheap one: rows outside
			// it are skipped with a comparison, never with a query
			// evaluation. (tsBounds narrows the candidate slice when the
			// buffer is time-sorted; out-of-order records disable that
			// shortcut, and this keeps a zoom cheap regardless.)
			continue
		}

		scanned++
		lastSeq = msg.Seq

		matched := true
		if req.FacetMatch != nil && !req.FacetMatch.matchesMessage(c.FacetsFor(msg), msg.Origin) {
			matched = false
		}
		if matched && req.Filter != nil {
			ok, err := req.Filter(c.materialize(msg))
			if err != nil {
				return result, err
			}
			matched = ok
		}
		if !matched {
			continue
		}

		// Facets describe the filtered window, not the page: keep counting after
		// the page is full so a facet count never depends on the page size.
		if req.Facets != nil {
			result.Facets = addFacetCounts(result.Facets, req.Facets(msg))
		}

		if full {
			continue
		}

		if req.Limit > 0 && len(items) >= req.Limit {
			result.Truncated = true
			full = true
			continue
		}
		if req.Bytes > 0 && len(items) > 0 && bytes+messagePayloadSize(msg) > req.Bytes {
			result.Truncated = true
			full = true
			continue
		}

		items = append(items, msg)
		bytes += messagePayloadSize(msg)
		lastIncluded = msg.Seq
	}

	if req.Scan > 0 && scanned > req.Scan {
		scanned = req.Scan
		result.Truncated = true
	}

	result.Items = items
	result.Scanned = scanned

	// Continue after the last returned record. Using the last scanned one would
	// skip records when the page filled before the scan window ended.
	result.NextSeq = lastIncluded
	if len(items) == 0 {
		result.NextSeq = lastSeq
	}

	return result, nil
}

// addFacetCountsMatch adds one record's facets for the self-excluding count:
// a group counts the record when it matches every selected name except its
// own (nameBits maps a selected name to its bit in want/hit).
func addFacetCountsMatch(counts map[string]map[string]int, facets []models.Facet, want, hit uint64, nameBits map[string]uint64) map[string]map[string]int {
	for _, facet := range facets {
		qual := want &^ nameBits[facet.Name]
		if hit&qual != qual {
			continue
		}
		if counts == nil {
			counts = make(map[string]map[string]int, len(facets))
		}
		values := counts[facet.Name]
		if values == nil {
			values = make(map[string]int)
			counts[facet.Name] = values
		}
		values[facet.Value]++
	}
	return counts
}

// addFacetCounts folds one record's facet values into the running counts.
func addFacetCounts(counts map[string]map[string]int, facets []models.Facet) map[string]map[string]int {
	if len(facets) == 0 {
		return counts
	}

	if counts == nil {
		counts = make(map[string]map[string]int, len(facets))
	}

	for _, facet := range facets {
		values := counts[facet.Name]
		if values == nil {
			values = make(map[string]int)
			counts[facet.Name] = values
		}

		values[facet.Value]++
	}

	return counts
}

// applyTailFilter keeps the newest matching records of a candidate window,
// bounded by the limit and byte caps, and returns them oldest first.
func (c *ClientsStruct) applyTailFilter(result ReadWindowResult, candidates []models.Message, req ReadWindowRequest) (ReadWindowResult, error) {
	matches := make([]models.Message, 0, len(candidates))
	scanned := 0

	for _, msg := range candidates {
		if outsideWindow(req, msg.Ts) {
			continue
		}
		scanned++

		// the facet selection reads the indexed facets; only the query
		// filter below pays for the body
		if req.FacetMatch != nil && !req.FacetMatch.matchesMessage(c.FacetsFor(msg), msg.Origin) {
			continue
		}

		if req.Filter != nil {
			ok, err := req.Filter(c.materialize(msg))
			if err != nil {
				return result, err
			}
			if !ok {
				continue
			}
		}

		if req.Facets != nil {
			result.Facets = addFacetCounts(result.Facets, req.Facets(msg))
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

// indexOfFirstAtOrAfter returns the index of the first message with Seq >= seq,
// or the number of buffered messages when there is none.
func (c *ClientsStruct) indexOfFirstAtOrAfter(seq uint64) int {
	size := c.ring.Len()
	for i := 0; i < size; i++ {
		msg, _ := c.ring.At(i)
		if msg.Seq >= seq {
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
	if m.HasRef() {
		return int(m.ContentRef.Len)
	}
	return len(m.Content) + len(m.JsonContent)
}

func reverseMessages(items []models.Message) []models.Message {
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}

	return items
}
