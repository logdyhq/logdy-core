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

// rowMatchesFacets reports whether a buffered row carries the selected facet
// values, reading the indexed facets: the arena for rows the current layout
// indexed, the memo for rows a layout change left stale — so a facet-only
// filter never materialises a message.
func (c *ClientsStruct) rowMatchesFacets(row models.Row, selection map[string]map[string]bool) bool {
	if len(selection) == 0 {
		return true
	}

	epoch := uint64(0)
	if set := c.currentSet(); set != nil {
		epoch = set.Epoch()
	}

	if c.facetEpochOf(row.Seq) == epoch && row.FacetCount > 0 {
		matched := true
		for name, values := range selection {
			hit := false
			c.facets.each(row.FacetBase, row.FacetCount, func(facetName, value string) {
				if facetName == name && values[value] {
					hit = true
				}
			})
			if !hit {
				matched = false
				break
			}
		}
		return matched
	}

	if facets, ok := c.cachedRowFacets(row.Seq, epoch); ok {
		return messageMatchesFacets(facets, selection)
	}

	return messageMatchesFacets(c.FacetsFor(c.rowMessage(row)), selection)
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
