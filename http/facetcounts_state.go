package http

import (
	"github.com/logdyhq/logdy-core/models"
)

// Incremental facet counts: the sidebar asks the same question on every tick
// (the same query, selection and window) over a buffer that only grows. The
// first read counts the whole buffer; the next ones count only the records
// that arrived since (the rows after the seq watermark) and merge them into
// the remembered counts. Any change to the question (its cache key), the
// layout epoch, the buffer's first sequence (an eviction or a trim) or a
// reset/purge recomputes.

// facetCountAcc accumulates one facet-counts read: the current-epoch rows'
// counts by the arena's facet name ids, the older-epoch rows' counts by name,
// the synthetic origins counts, and the scanned/matched totals.
type facetCountAcc struct {
	byName    []map[string]int
	stale     map[string]map[string]int
	origins   map[string]int
	scanned   int
	matched   int
	want      uint64
	exclusive bool
}

type facetCountsState struct {
	epoch     uint64
	firstSeq  uint64 // the buffer's first seq the counts are valid for
	watermark uint64 // the highest seq counted
	gen       uint64
	acc       facetCountAcc
}

const facetCountsStateCap = 4

// facetStateLocked looks a remembered question up. Callers hold facetCountsMu.
func (c *ClientsStruct) facetStateLocked(key string) *facetCountsState {
	if c.facetCountStates == nil {
		return nil
	}
	return c.facetCountStates[key]
}

// facetStatePut stores a state as the newest for its key, evicting the oldest
// questions beyond the cap. Callers hold facetCountsMu.
func (c *ClientsStruct) facetStatePut(key string, state *facetCountsState) {
	if c.facetCountStates == nil {
		c.facetCountStates = map[string]*facetCountsState{}
	}
	if _, ok := c.facetCountStates[key]; !ok {
		for len(c.facetCountOrder) >= facetCountsStateCap {
			oldest := c.facetCountOrder[0]
			c.facetCountOrder = c.facetCountOrder[1:]
			delete(c.facetCountStates, oldest)
		}
		c.facetCountOrder = append(c.facetCountOrder, key)
	}
	c.facetCountStates[key] = state
}

// dropFacetStates forgets every remembered facet question: the buffer or the
// layout changed under them.
func (c *ClientsStruct) dropFacetStates() {
	c.facetCountsMu.Lock()
	c.facetCountStates = nil
	c.facetCountOrder = nil
	c.facetCountsMu.Unlock()
}

// countFacetRow counts one row into the accumulator, exactly as the full scan
// always did. It reports whether the row was inside the time window.
func (c *ClientsStruct) countFacetRow(row models.Row, req *ReadWindowRequest, sel *facetSelector, epoch uint64, acc *facetCountAcc) bool {
	if outsideWindow(*req, row.Ts) {
		return false
	}
	acc.scanned++
	hit := acc.want
	if acc.exclusive {
		// which selected names the row matches; the counting below exempts
		// each group from its own selection
		label := ""
		if sel.wantsOrigin() {
			label = c.originLabelOfRow(row)
		}
		hit = sel.arenaHitMask(&c.facets, row.FacetBase, row.FacetCount, label)
	} else if sel != nil && !c.rowMatchesFacets(row, sel, epoch) {
		c.tickScan("facets", false)
		return true
	}
	if hit == acc.want {
		acc.matched++
		c.tickScan("facets", true)
	} else {
		c.tickScan("facets", false)
	}

	if req.Facets == nil {
		return true
	}
	originQual := acc.want
	if acc.exclusive {
		originQual = acc.want &^ sel.originBitMask
	}
	if hit&originQual == originQual {
		if acc.origins == nil {
			acc.origins = map[string]int{}
		}
		acc.origins[c.originLabelOfRow(row)]++
	}
	if c.facetEpochOf(row.Seq) == epoch && row.FacetCount > 0 {
		if acc.exclusive {
			acc.byName = c.facets.tallyByNameMatch(row.FacetBase, row.FacetCount, acc.byName, acc.want, hit, sel.idBits)
		} else {
			acc.byName = c.facets.tallyByName(row.FacetBase, row.FacetCount, acc.byName)
		}
		return true
	}
	if facets, ok := c.cachedRowFacets(row.Seq, epoch); ok {
		// the memo already holds the re-evaluated facets: no message copy
		if acc.exclusive {
			acc.stale = addFacetCountsMatch(acc.stale, facets, acc.want, hit, sel.nameBits)
		} else {
			acc.stale = addFacetCounts(acc.stale, facets)
		}
		return true
	}
	facets := req.Facets(c.rowMessage(row))
	if acc.exclusive {
		acc.stale = addFacetCountsMatch(acc.stale, facets, acc.want, hit, sel.nameBits)
	} else {
		acc.stale = addFacetCounts(acc.stale, facets)
	}
	return true
}

// mergeFacetCounts adds src's counts into dst by value: the result a request
// returns must not alias the state another request updates.
func mergeFacetCounts(dst *map[string]map[string]int, src map[string]map[string]int) {
	if len(src) == 0 {
		return
	}
	if *dst == nil {
		*dst = map[string]map[string]int{}
	}
	for name, values := range src {
		entry := (*dst)[name]
		if entry == nil {
			entry = make(map[string]int, len(values))
			(*dst)[name] = entry
		}
		for value, n := range values {
			entry[value] += n
		}
	}
}

// facetResultFromAcc assembles the read result from an accumulator: the name
// ids become the facet names (under the ring lock the arena is guarded by) and
// the origins facet joins them. The counts are copies, so the caller may hold
// them while the next read updates the state.
func (c *ClientsStruct) facetResultFromAcc(result *ReadWindowResult, acc *facetCountAcc) {
	if acc.byName != nil {
		c.ringMu.RLock()
		merged := map[string]map[string]int{}
		for id, values := range acc.byName {
			if len(values) == 0 {
				continue
			}
			name := c.facets.nameOf(uint16(id))
			entry := merged[name]
			if entry == nil {
				entry = make(map[string]int, len(values))
				merged[name] = entry
			}
			for value, n := range values {
				entry[value] += n
			}
		}
		c.ringMu.RUnlock()
		mergeFacetCounts(&result.Facets, merged)
	}
	mergeFacetCounts(&result.Facets, acc.stale)
	if len(acc.origins) > 0 {
		if result.Facets == nil {
			result.Facets = map[string]map[string]int{}
		}
		origins := make(map[string]int, len(acc.origins))
		for value, n := range acc.origins {
			origins[value] = n
		}
		existing := result.Facets[ORIGIN_GROUP]
		if existing == nil {
			result.Facets[ORIGIN_GROUP] = origins
		} else {
			for value, n := range origins {
				existing[value] += n
			}
		}
	}
	result.Scanned = acc.scanned
	result.FacetRecords = acc.matched
}

// ringIndexAfterSeq is the ring index of the first row with a seq past the
// watermark, and the ring's length: the rows an incremental read counts.
func (c *ClientsStruct) ringIndexAfterSeq(seq uint64) (start, end int) {
	c.ringMu.RLock()
	defer c.ringMu.RUnlock()

	end = c.ring.Len()
	lo, hi := 0, end
	for lo < hi {
		mid := (lo + hi) / 2
		row, ok := c.ring.At(mid)
		if !ok || row.Seq <= seq {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo, end
}

// sliceOnce takes one chunk of the ring for a counting pass.
func (c *ClientsStruct) sliceOnce(start, end int) []models.Row {
	c.ringMu.RLock()
	defer c.ringMu.RUnlock()
	return c.ring.Slice(start, end)
}
