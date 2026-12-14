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
//
// The reserved origins facet (ORIGIN_GROUP) is synthetic: its values are the
// records' origin labels, which live in the interned origin table, not in the
// arena. A selected origin name is flagged and checked against that label.
type facetSelector struct {
	names  []facetSelectorName
	byName map[string]map[string]bool
	// idBits and nameBits map a selected name to its bit in the match mask
	// (the self-excluding facet count works per group)
	idBits   map[uint16]uint64
	nameBits map[string]uint64
	// originBitMask is the bit of the origins name, or 0 when it is not
	// selected.
	originBitMask uint64
}

type facetSelectorName struct {
	name   string
	id     uint16
	known  bool
	origin bool
	values map[string]bool
}

// wantsOrigin reports whether the selection includes the origins facet.
func (s *facetSelector) wantsOrigin() bool { return s != nil && s.originBitMask != 0 }

// compileFacetMatch resolves the selection's names to the arena's ids.
func (c *ClientsStruct) compileFacetMatch(selection map[string]map[string]bool) *facetSelector {
	if len(selection) == 0 {
		return nil
	}

	sel := &facetSelector{
		byName:   selection,
		names:    make([]facetSelectorName, 0, len(selection)),
		idBits:   make(map[uint16]uint64, len(selection)),
		nameBits: make(map[string]uint64, len(selection)),
	}

	c.ringMu.RLock()
	for name, values := range selection {
		bit := uint64(1) << uint(len(sel.names))
		if name == ORIGIN_GROUP {
			sel.names = append(sel.names, facetSelectorName{name: name, origin: true, values: values})
			sel.originBitMask = bit
			sel.nameBits[name] = bit
			continue
		}
		id, ok := c.facets.nameIds[name]
		sel.names = append(sel.names, facetSelectorName{name: name, id: id, known: ok, values: values})
		if ok {
			sel.idBits[id] = bit
		}
		sel.nameBits[name] = bit
	}
	c.ringMu.RUnlock()

	return sel
}

// exclusiveMask is the selection's bit mask, when a self-excluding count is
// possible: the selected names are few enough for the mask.
func (s *facetSelector) exclusiveMask() (uint64, bool) {
	if s == nil || len(s.names) == 0 || len(s.names) > 63 {
		return 0, false
	}
	return uint64(1)<<uint(len(s.names)) - 1, true
}

// arenaHitMask reports which selected names a row matches, by the arena's
// name ids and values — no message, no body. originLabel is the row's origin
// label, used for the synthetic origins name.
func (s *facetSelector) arenaHitMask(a *facetRuns, base uint32, count uint16, originLabel string) uint64 {
	if s == nil {
		return 0
	}

	start := int(base)
	end := start + int(count)
	if end > len(a.slab) {
		end = len(a.slab)
	}

	hit := uint64(0)
	for j := range s.names {
		n := &s.names[j]
		if n.origin {
			if n.values[originLabel] {
				hit |= 1 << uint(j)
			}
			continue
		}
		if !n.known || count == 0 {
			continue
		}
		for i := start; i < end; i++ {
			rec := a.slab[i]
			if rec.NameID == n.id && n.values[rec.Value] {
				hit |= 1 << uint(j)
				break
			}
		}
	}
	return hit
}

// messageHitMask reports which selected names a message's facets match.
func (s *facetSelector) messageHitMask(facets []models.Facet, origin *models.MessageOrigin) uint64 {
	if s == nil {
		return 0
	}
	label := ""
	if s.wantsOrigin() {
		label = originLabelOf(origin)
	}
	return s.messageHitMaskLabel(facets, label)
}

// messageHitMaskLabel is messageHitMask with the origin label resolved.
func (s *facetSelector) messageHitMaskLabel(facets []models.Facet, originLabel string) uint64 {
	if s == nil {
		return 0
	}

	hit := uint64(0)
	for j := range s.names {
		n := &s.names[j]
		if n.origin {
			if n.values[originLabel] {
				hit |= 1 << uint(j)
			}
			continue
		}
		for _, facet := range facets {
			if facet.Name == n.name && n.values[facet.Value] {
				hit |= 1 << uint(j)
				break
			}
		}
	}
	return hit
}

// matchesArena reports whether a row's facet run carries the selected values
// (AND across names, OR within one).
func (s *facetSelector) matchesArena(a *facetRuns, base uint32, count uint16, originLabel string) bool {
	if s == nil || len(s.names) == 0 {
		return true
	}

	start := int(base)
	end := start + int(count)
	if end > len(a.slab) {
		end = len(a.slab)
	}

	hit := uint64(0)
	for j := range s.names {
		n := &s.names[j]
		if n.origin {
			if n.values[originLabel] {
				hit |= 1 << uint(j)
			}
			continue
		}
		if !n.known {
			continue
		}
		for i := start; i < end; i++ {
			rec := a.slab[i]
			if rec.NameID == n.id && n.values[rec.Value] {
				hit |= 1 << uint(j)
				break
			}
		}
	}

	want := uint64(1)<<uint(len(s.names)) - 1
	if len(s.names) > 63 {
		return hit == want
	}
	return hit == want
}

// matchesMessage is the message path: the facets already carry their names,
// the origin label comes from the message's origin.
func (s *facetSelector) matchesMessage(facets []models.Facet, origin *models.MessageOrigin) bool {
	if s == nil {
		return true
	}
	label := ""
	if s.wantsOrigin() {
		label = originLabelOf(origin)
	}
	return s.matchesMessageLabel(facets, label)
}

// matchesMessageLabel is matchesMessage with the origin label resolved:
// row-held messages use it directly.
func (s *facetSelector) matchesMessageLabel(facets []models.Facet, originLabel string) bool {
	if s == nil {
		return true
	}
	for name, values := range s.byName {
		if name == ORIGIN_GROUP {
			if !values[originLabel] {
				return false
			}
			continue
		}
		matched := false
		for _, facet := range facets {
			if facet.Name == name && values[facet.Value] {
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

// rowMatchesFacets reports whether a buffered row carries the selected facet
// values, reading the indexed facets: the arena for rows the current layout
// indexed, the memo for rows a layout change left stale — so a facet-only
// filter never materialises a message.
func (c *ClientsStruct) rowMatchesFacets(row models.Row, sel *facetSelector, epoch uint64) bool {
	if sel == nil {
		return true
	}

	originLabel := ""
	if sel.wantsOrigin() {
		originLabel = c.originLabelOfRow(row)
	}

	if c.facetEpochOf(row.Seq) == epoch && row.FacetCount > 0 {
		return sel.matchesArena(&c.facets, row.FacetBase, row.FacetCount, originLabel)
	}

	if facets, ok := c.cachedRowFacets(row.Seq, epoch); ok {
		return sel.matchesMessageLabel(facets, originLabel)
	}

	return sel.matchesMessageLabel(c.FacetsFor(c.rowMessage(row)), originLabel)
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
