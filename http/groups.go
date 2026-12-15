package http

import "github.com/logdyhq/logdy-core/models"

// groupValuesOfRow returns the values a row holds for one chart group straight
// from the facet arena. The grouped chart used to build a Message, copy the
// facet slice (name ids to strings) and look the layout up again per record
// just to read one group's value; the arena already holds exactly that.
//
// ok=false means the row belongs to an older layout epoch (its facets are not
// the arena's) or the group is the synthetic origins one; the caller then takes
// the decoded path. The returned slice is fresh, so the state can keep it.
func (c *ClientsStruct) groupValueOfRow(row models.Row, group string, epoch uint64) (first string, extra *[]string, ok bool) {
	c.ringMu.RLock()
	defer c.ringMu.RUnlock()

	if group == ORIGIN_GROUP {
		return c.originLabelOfRow(row), nil, true
	}
	if c.facetEpochOf(row.Seq) != epoch || row.FacetCount == 0 {
		return "", nil, false
	}
	id, ok := c.facets.nameIds[group]
	if !ok {
		return NONE_GROUP_VALUE, nil, true
	}
	base, count := int(row.FacetBase), int(row.FacetCount)
	if base < 0 || base+count > len(c.facets.slab) {
		return NONE_GROUP_VALUE, nil, true
	}
	found := false
	for _, rec := range c.facets.slab[base : base+count] {
		if rec.NameID != id {
			continue
		}
		if !found {
			first, found = rec.Value, true
			continue
		}
		if extra == nil {
			rest := []string{rec.Value}
			extra = &rest
			continue
		}
		*extra = append(*extra, rec.Value)
	}
	if !found {
		return NONE_GROUP_VALUE, nil, true
	}
	return first, extra, true
}

// groupValuesOfMessage is the decoded fallback for a row the arena cannot
// answer (an older layout's facets).
func (c *ClientsStruct) groupValuesOfMessage(row models.Row, group string) (first string, extra *[]string) {
	c.ringMu.RLock()
	message := c.rowMessage(row)
	c.ringMu.RUnlock()
	values := groupValues(c.FacetsFor(message), message, group)
	first = values[0]
	if len(values) > 1 {
		rest := values[1:]
		extra = &rest
	}
	return first, extra
}

// addGroupCounts adds one match's group value to the chart's series at the
// bucket, folding values past the cap into (other).
func addGroupCounts(series map[string]*HistogramGroup, buckets, index int, value string) {
	group, ok := series[value]
	if !ok {
		if len(series) >= MAX_GROUP_VALUES {
			value = OTHER_GROUP_VALUE
			group = series[value]
			if group == nil {
				group = &HistogramGroup{Value: value, Counts: make([]int, buckets)}
				series[value] = group
			}
		} else {
			group = &HistogramGroup{Value: value, Counts: make([]int, buckets)}
			series[value] = group
		}
	}
	group.Counts[index]++
	group.Total++
}

// histMatchMatches reports whether a remembered match carries the facet
// selection. A row from the state's layout epoch answers from the facet arena
// (under the ring lock); an older layout's row goes through the memo and, if
// the memo missed, the decoded path (the row's body).
func (c *ClientsStruct) histMatchMatches(m *histMatch, sel *facetSelector, epoch uint64) bool {
	if sel == nil {
		return true
	}
	wantsOrigin := sel.wantsOrigin()

	c.ringMu.RLock()
	originLabel := ""
	if wantsOrigin {
		originLabel = c.originLabelByID(m.originID())
	}
	if c.facetEpochOf(m.seq) == epoch {
		ok := sel.matchesArena(&c.facets, m.base, m.facetCount(), originLabel)
		c.ringMu.RUnlock()
		return ok
	}
	row, rowOK := c.rowBySeqLocked(m.seq)
	message := models.Message{}
	if rowOK {
		message = c.rowMessage(row)
	}
	c.ringMu.RUnlock()

	if !rowOK {
		return false
	}
	if facets, ok := c.cachedRowFacets(m.seq, epoch); ok {
		return sel.matchesMessageLabel(facets, originLabel)
	}
	return sel.matchesMessageLabel(c.FacetsFor(message), originLabel)
}

// rowBySeqLocked finds the row with the given sequence: the ring is ordered by
// it, so a remembered match's row is a binary search away. Callers hold
// ringMu.
func (c *ClientsStruct) rowBySeqLocked(seq uint64) (models.Row, bool) {
	lo, hi := 0, c.ring.Len()
	for lo < hi {
		mid := (lo + hi) / 2
		row, ok := c.ring.At(mid)
		if !ok || row.Seq < seq {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	row, ok := c.ring.At(lo)
	if !ok || row.Seq != seq {
		return models.Row{}, false
	}
	return row, true
}
