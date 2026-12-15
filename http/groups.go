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
func (c *ClientsStruct) groupValuesOfRow(row models.Row, group string, epoch uint64) ([]string, bool) {
	c.ringMu.RLock()
	defer c.ringMu.RUnlock()

	if group == ORIGIN_GROUP {
		return []string{c.originLabelOfRow(row)}, true
	}
	if c.facetEpochOf(row.Seq) != epoch || row.FacetCount == 0 {
		return nil, false
	}
	id, ok := c.facets.nameIds[group]
	if !ok {
		return []string{NONE_GROUP_VALUE}, true
	}
	base, count := int(row.FacetBase), int(row.FacetCount)
	if base < 0 || base+count > len(c.facets.slab) {
		return []string{NONE_GROUP_VALUE}, true
	}
	var values []string
	for _, rec := range c.facets.slab[base : base+count] {
		if rec.NameID == id {
			values = append(values, rec.Value)
		}
	}
	if len(values) == 0 {
		return []string{NONE_GROUP_VALUE}, true
	}
	return values, true
}

// groupValuesOfMessage is the decoded fallback for a row the arena cannot
// answer (an older layout's facets).
func (c *ClientsStruct) groupValuesOfMessage(row models.Row, group string) []string {
	c.ringMu.RLock()
	message := c.rowMessage(row)
	c.ringMu.RUnlock()
	return groupValues(c.FacetsFor(message), message, group)
}
