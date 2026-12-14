package http

import (
	"strings"

	"github.com/logdyhq/logdy-core/models"
)

// parseFacetSelection turns repeated `facet=name:value` parameters into the
// selection the UI draws in its facet sidebar.
//
// Values may repeat a name (level:error and level:warn) to mean "either", and
// different names are combined with AND, which is what clicking two facets does.
func parseFacetSelection(raw []string) map[string]map[string]bool {
	if len(raw) == 0 {
		return nil
	}

	selection := make(map[string]map[string]bool, len(raw))

	for _, entry := range raw {
		name, value, ok := strings.Cut(entry, ":")
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)

		if !ok || name == "" {
			continue
		}

		if selection[name] == nil {
			selection[name] = make(map[string]bool)
		}

		selection[name][value] = true
	}

	if len(selection) == 0 {
		return nil
	}

	return selection
}

// facetSelector is a parsed facet selection with its names resolved to the
// arena's name ids: the per-row check compares ids and reads the values —
// no map iteration and no string compare per record (a facet count paid a
// map iterator init per row).
type facetSelector struct {
	names  []facetSelectorName
	byName map[string]map[string]bool
}

type facetSelectorName struct {
	id     uint16
	known  bool
	values map[string]bool
}

// compileFacetMatch resolves the selection's names to the arena's ids.
func (c *ClientsStruct) compileFacetMatch(selection map[string]map[string]bool) *facetSelector {
	if len(selection) == 0 {
		return nil
	}

	sel := &facetSelector{byName: selection, names: make([]facetSelectorName, 0, len(selection))}

	c.ringMu.RLock()
	for name, values := range selection {
		id, ok := c.facets.nameIds[name]
		sel.names = append(sel.names, facetSelectorName{id: id, known: ok, values: values})
	}
	c.ringMu.RUnlock()

	return sel
}

// matchesArena reports whether a row's facet run carries the selected values
// (AND across names, OR within one).
func (s *facetSelector) matchesArena(a *facetRuns, base uint32, count uint16) bool {
	if s == nil || len(s.names) == 0 {
		return true
	}
	if count == 0 {
		return false
	}

	start := int(base)
	end := start + int(count)
	if end > len(a.slab) {
		end = len(a.slab)
	}

	if len(s.names) == 1 {
		n := &s.names[0]
		if !n.known {
			return false
		}
		for i := start; i < end; i++ {
			rec := a.slab[i]
			if rec.NameID == n.id && n.values[rec.Value] {
				return true
			}
		}
		return false
	}

	if len(s.names) <= 64 {
		var hit uint64
		for i := start; i < end; i++ {
			rec := a.slab[i]
			for j := range s.names {
				n := &s.names[j]
				if n.known && n.id == rec.NameID && n.values[rec.Value] {
					hit |= 1 << uint(j)
				}
			}
		}
		want := uint64(1)<<uint(len(s.names)) - 1
		return hit == want
	}

	// more than 64 selected names: the general path
	hit := make([]bool, len(s.names))
	for i := start; i < end; i++ {
		rec := a.slab[i]
		for j := range s.names {
			n := &s.names[j]
			if n.known && n.id == rec.NameID && n.values[rec.Value] {
				hit[j] = true
			}
		}
	}
	for _, h := range hit {
		if !h {
			return false
		}
	}
	return true
}

// matchesMessage is the message path: the facets already carry their names.
func (s *facetSelector) matchesMessage(facets []models.Facet) bool {
	if s == nil {
		return true
	}
	return messageMatchesFacets(facets, s.byName)
}

// rowMatchesFacets reports whether a buffered row carries the selected facet
// values, reading the indexed facets: the arena for rows the current layout
// indexed, the memo for rows a layout change left stale — so a facet-only
// filter never materialises a message.
func (c *ClientsStruct) rowMatchesFacets(row models.Row, sel *facetSelector, epoch uint64) bool {
	if sel == nil {
		return true
	}

	if c.facetEpochOf(row.Seq) == epoch && row.FacetCount > 0 {
		return sel.matchesArena(&c.facets, row.FacetBase, row.FacetCount)
	}

	if facets, ok := c.cachedRowFacets(row.Seq, epoch); ok {
		return sel.matchesMessage(facets)
	}

	return sel.matchesMessage(c.FacetsFor(c.rowMessage(row)))
}

// messageMatchesFacets reports whether a record carries at least one selected
// value for every selected facet.
func messageMatchesFacets(facets []models.Facet, selection map[string]map[string]bool) bool {
	for name, values := range selection {
		matched := false

		for _, facet := range facets {
			if facet.Name != name {
				continue
			}
			if values[facet.Value] {
				matched = true
				break
			}
		}

		if !matched {
			return false
		}
	}

	return true
}
