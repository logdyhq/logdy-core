package http

import "github.com/logdyhq/logdy-core/models"

// facetRuns is the facet arena: one contiguous slab of facet records with
// per-row ranges, instead of one small array per buffered record. Ranges
// return to a free list when the ring drops their row, so a churning buffer
// recycles the space instead of leaking it. Guarded by the clients' ringMu.
type facetRuns struct {
	slab []facetRec
	free []facetRun
	// names maps facet names (column names) to small ids: every row's
	// records repeat a handful of names, and a string header per record
	// cost megabytes at a million rows.
	names   []string
	nameIds map[string]uint16
}

// facetRec is the arena's compact record: the name is an id into the
// owner's name table, the value its (interned) string.
type facetRec struct {
	NameID uint16
	Value  string
}

type facetRun struct {
	base  int
	count int
}

// put copies facets into the arena and returns the row's range. First-fit
// reuse keeps fragmentation in check for the near-uniform run lengths a
// layout produces (one entry per faceted column).
func (a *facetRuns) put(facets []models.Facet) (uint32, uint16) {
	n := len(facets)
	if n == 0 {
		return 0, 0
	}

	if a.nameIds == nil {
		a.nameIds = map[string]uint16{}
	}

	for i := range a.free {
		run := a.free[i]
		if run.count < n {
			continue
		}
		for j, f := range facets {
			a.slab[run.base+j] = facetRec{NameID: a.nameId(f.Name), Value: f.Value}
		}
		if run.count > n {
			a.free[i] = facetRun{base: run.base + n, count: run.count - n}
		} else {
			a.free[i] = a.free[len(a.free)-1]
			a.free = a.free[:len(a.free)-1]
		}
		return uint32(run.base), uint16(n)
	}

	base := len(a.slab)
	for _, f := range facets {
		a.slab = append(a.slab, facetRec{NameID: a.nameId(f.Name), Value: f.Value})
	}
	return uint32(base), uint16(n)
}

// release returns a row's range to the free list, clearing the records so
// their strings (unique facet values) are not pinned by the arena.
func (a *facetRuns) release(base uint32, count uint16) {
	if count == 0 {
		return
	}
	for i := int(base); i < int(base)+int(count) && i < len(a.slab); i++ {
		a.slab[i] = facetRec{}
	}
	a.free = append(a.free, facetRun{base: int(base), count: int(count)})
}

// slice copies a row's range out of the arena. The copy is deliberate: a
// snapshot that outlives its row must never see the slot reused.
func (a *facetRuns) slice(base uint32, count uint16) []models.Facet {
	if count == 0 {
		return nil
	}
	out := make([]models.Facet, count)
	for j, rec := range a.slab[int(base) : int(base)+int(count)] {
		out[j] = models.Facet{Name: a.nameOf(rec.NameID), Value: rec.Value}
	}
	return out
}

// each walks a row's range in place — no slice, no allocation — handing
// raw (name, value) pairs to fn. Callers hold ringMu.
func (a *facetRuns) each(base uint32, count uint16, fn func(name, value string)) {
	for i := int(base); i < int(base)+int(count) && i < len(a.slab); i++ {
		rec := a.slab[i]
		fn(a.nameOf(rec.NameID), rec.Value)
	}
}

// matches reports whether a row's facet run carries the selected values
// (AND across names, OR within one). It walks the slab directly: the hot
// counting paths call it per row and a closure per row showed up in the
// profiles.
func (a *facetRuns) matches(base uint32, count uint16, selection map[string]map[string]bool) bool {
	if len(selection) == 0 {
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

	if len(selection) == 1 {
		for name, values := range selection {
			for i := start; i < end; i++ {
				rec := a.slab[i]
				if a.nameOf(rec.NameID) == name && values[rec.Value] {
					return true
				}
			}
			return false
		}
	}

	matched := make(map[string]bool, len(selection))
	for i := start; i < end; i++ {
		rec := a.slab[i]
		name := a.nameOf(rec.NameID)
		values := selection[name]
		if values != nil && values[rec.Value] {
			matched[name] = true
		}
	}
	return len(matched) == len(selection)
}

// tally adds a row's facet run to the counts in place — no slice, no
// closure, the shape the in-place counting path wants.
func (a *facetRuns) tally(base uint32, count uint16, counts *map[string]map[string]int) {
	start := int(base)
	end := start + int(count)
	if end > len(a.slab) {
		end = len(a.slab)
	}

	for i := start; i < end; i++ {
		rec := a.slab[i]
		name := a.nameOf(rec.NameID)
		entry := *counts
		if entry == nil {
			entry = map[string]map[string]int{}
			*counts = entry
		}
		values := entry[name]
		if values == nil {
			values = map[string]int{}
			entry[name] = values
		}
		values[rec.Value]++
	}
}

// nameId interns a facet name into the table.
func (a *facetRuns) nameId(name string) uint16 {
	if id, ok := a.nameIds[name]; ok {
		return id
	}
	id := uint16(len(a.names))
	a.names = append(a.names, name)
	a.nameIds[name] = id
	return id
}

func (a *facetRuns) nameOf(id uint16) string {
	if int(id) < len(a.names) {
		return a.names[id]
	}
	return ""
}
