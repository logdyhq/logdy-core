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
