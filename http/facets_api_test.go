package http

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/logdyhq/logdy-core/columns"
	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// facetFixture is a read API fixture whose layout declares two faceted columns,
// so messages are indexed with facets as they enter the buffer.
func facetFixture(t testing.TB, records int) *readApiFixture {
	t.Helper()

	return facetFixtureCapped(t, records, 1000)
}

// facetFixtureCapped is facetFixture with an explicit buffer cap: a benchmark
// that wants the whole fixture retained needs a ring larger than the records.
func facetFixtureCapped(t testing.TB, records int, maxCount int64) *readApiFixture {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, columns.DEFAULT_CONFIG_FILE)

	layout := map[string]any{
		"name": "facet test",
		"columns": []map[string]any{
			{
				"id": "level", "name": "Level", "faceted": true,
				"handlerTsCode": `(line: Message): CellHandler => ({ text: line.json_content.level })`,
			},
			{
				"id": "service", "name": "Service", "faceted": true,
				"handlerTsCode": `(line: Message): CellHandler => ({ text: line.json_content.service })`,
			},
		},
	}

	body, err := json.Marshal(layout)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, body, 0o644))

	f := newReadApiFixture(t, maxCount, 0)
	f.cols = columns.NewLoader(path)
	f.clients.SetColumnsLoader(f.cols)

	for i := 0; i < records; i++ {
		level := "info"
		if i%2 == 0 {
			level = "error"
		}
		// service is independent of level, so filtered facet counts are not a
		// slice of the unfiltered ones
		service := "api"
		if i%4 >= 2 {
			service = "web"
		}
		line := fmt.Sprintf(`{"level":%q,"service":%q,"n":%d}`, level, service, i)
		f.ch <- Message{
			Id:          fmt.Sprint(i),
			Content:     line,
			JsonContent: []byte(line),
			IsJson:      true,
			Mtype:       MessageTypeStdout,
			Ts:          1700000000000 + int64(i),
		}
	}

	waitForTotal(t, f.clients, uint64(records))

	return f
}

// facetCount flattens one facet into value -> count for easy assertions.
func facetCount(body recordsResponse, name string) map[string]int {
	counts := map[string]int{}
	for _, value := range body.Facets[name] {
		counts[value.Value] = value.Count
	}

	return counts
}

func TestFacetsCoverTheWholeBufferNotJustThePage(t *testing.T) {
	f := facetFixture(t, 20)

	recorder, body := f.records(t, "limit=2&facets=1")
	require.Equal(t, 200, recorder.Code)

	require.Len(t, body.Items, 2, "the page stays small")

	assert.Equal(t, map[string]int{"error": 10, "info": 10}, facetCount(body, "Level"))
	assert.Equal(t, map[string]int{"api": 10, "web": 10}, facetCount(body, "Service"))
}

func TestFacetsFollowTheQueryFilter(t *testing.T) {
	f := facetFixture(t, 20)

	recorder, body := f.records(t, `limit=2&facets=1&q=level == "error"`)
	require.Equal(t, 200, recorder.Code)

	assert.Equal(t, map[string]int{"error": 10}, facetCount(body, "Level"))
	assert.Equal(t, map[string]int{"api": 5, "web": 5}, facetCount(body, "Service"),
		"facets describe the filtered records")
}

func TestFacetsAreSortedByCount(t *testing.T) {
	f := facetFixture(t, 20)

	_, body := f.records(t, "limit=1&facets=1")

	levels := body.Facets["Level"]
	require.Len(t, levels, 2)
	assert.GreaterOrEqual(t, levels[0].Count, levels[1].Count)
}

func TestRecordsDescendingOrder(t *testing.T) {
	f := facetFixture(t, 20)

	_, body := f.records(t, "limit=3&order=desc")

	require.Len(t, body.Items, 3)
	assert.Greater(t, body.Items[0].Seq, body.Items[1].Seq)
	assert.Greater(t, body.Items[1].Seq, body.Items[2].Seq)
}

func TestRecordsBeforeSeqPagesBackwards(t *testing.T) {
	f := facetFixture(t, 20)

	_, body := f.records(t, "limit=3&before_seq=11&order=desc")

	require.Len(t, body.Items, 3)
	assert.Equal(t, uint64(10), body.Items[0].Seq)
	assert.Equal(t, uint64(8), body.Items[2].Seq)
	assert.True(t, body.HasMoreBefore, "records exist before this page")
}

func TestRecordsBeforeSeqStopsAtTheBufferStart(t *testing.T) {
	f := facetFixture(t, 5)

	_, body := f.records(t, "limit=10&before_seq=4&order=desc")

	require.Len(t, body.Items, 3)
	assert.False(t, body.HasMoreBefore)
}

func TestFacetsAreRecomputedWhenTheLayoutChanges(t *testing.T) {
	f := facetFixture(t, 10)

	dir := t.TempDir()
	path := filepath.Join(dir, columns.DEFAULT_CONFIG_FILE)
	layout := map[string]any{
		"name": "changed",
		"columns": []map[string]any{
			{
				"id": "level", "name": "Level", "faceted": true,
				"handlerTsCode": `(line: Message): CellHandler => ({ text: line.json_content.level.toUpperCase() })`,
			},
		},
	}
	body, err := json.Marshal(layout)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, body, 0o644))

	// a different file, so the loader reloads and recompiles
	reloaded := columns.NewLoader(path)
	require.NotNil(t, reloaded.Current())
	f.clients.SetColumnsLoader(reloaded)

	_, response := f.records(t, "limit=1&facets=1")

	assert.Equal(t, map[string]int{"ERROR": 5, "INFO": 5}, facetCount(response, "Level"),
		"stale facets from the previous layout must not leak through")
}

func TestFacetsForWithoutALayoutReturnsNothing(t *testing.T) {
	clients := NewClientsWithBuffer(make(chan Message, 4), 10, 0)

	assert.Empty(t, clients.FacetsFor(Message{Content: `{"level":"error"}`}))
}

func TestFacetsForSwallowsHandlerErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, columns.DEFAULT_CONFIG_FILE)
	body, err := json.Marshal(map[string]any{
		"name": "broken",
		"columns": []map[string]any{
			{
				"id": "level", "name": "Level", "faceted": true,
				"handlerTsCode": `(line: Message): CellHandler => { throw new Error('broken handler') }`,
			},
		},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, body, 0o644))

	clients := NewClientsWithBuffer(make(chan Message, 4), 10, 0)
	clients.SetColumnsLoader(columns.NewLoader(path))

	assert.Empty(t, clients.FacetsFor(Message{Content: `{"level":"error"}`, JsonContent: []byte(`{"level":"error"}`)}))
}

func TestRecordsBeforeSeqHonoursTheScanCap(t *testing.T) {
	f := facetFixture(t, 20)

	_, body := f.records(t, "limit=2&before_seq=18&scan=3&order=desc")

	require.Len(t, body.Items, 2)
	assert.Equal(t, 3, body.Scanned, "the scan cap bounds how far back the read looks")
	assert.True(t, body.HasMoreBefore)
}

func TestFacetSelectionFiltersRecords(t *testing.T) {
	f := facetFixture(t, 20)

	_, body := f.records(t, "limit=100&facets=1&facet=Level:error&order=desc")

	require.Len(t, body.Items, 10)
	for _, item := range body.Items {
		assert.Contains(t, string(item.JSON), `"level":"error"`)
	}

	// the counts describe the selection, so the unselected level disappears
	assert.Equal(t, map[string]int{"error": 10}, facetCount(body, "Level"))
}

func TestFacetSelectionAcceptsSeveralValuesOfOneFacet(t *testing.T) {
	f := facetFixture(t, 20)

	// two values of the same facet mean "either"
	_, body := f.records(t, "limit=100&facets=1&facet=Level:error&facet=Level:info&order=desc")

	assert.Len(t, body.Items, 20)
}

func TestFacetSelectionIntersectsDifferentFacets(t *testing.T) {
	f := facetFixture(t, 20)

	// error = even i; web = i%4 >= 2, so i = 2, 6, 10, 14, 18 match
	_, body := f.records(t, "limit=100&facets=1&facet=Level:error&facet=Service:web&order=desc")

	require.Len(t, body.Items, 5)
	for _, item := range body.Items {
		assert.Contains(t, string(item.JSON), `"level":"error"`)
		assert.Contains(t, string(item.JSON), `"service":"web"`)
	}
}

func TestFacetSelectionCombinesNamesWithAnd(t *testing.T) {
	f := facetFixture(t, 20)

	// service is api for i%4 < 2 and error for even i, so i=0,4,8,12,16 match
	_, body := f.records(t, "limit=100&facet=Level:error&facet=Service:api&order=desc")

	require.Len(t, body.Items, 5)
	for _, item := range body.Items {
		assert.Contains(t, string(item.JSON), `"level":"error"`)
		assert.Contains(t, string(item.JSON), `"service":"api"`)
	}
}

func TestFacetSelectionCombinesWithTheQuery(t *testing.T) {
	f := facetFixture(t, 20)

	_, body := f.records(t, `limit=100&facets=1&facet=Service:web&order=desc&q=n >= 10`)

	require.NotEmpty(t, body.Items)
	for _, item := range body.Items {
		assert.Contains(t, string(item.JSON), `"service":"web"`)
	}
}

func TestFacetSelectionIsIgnoredWhenMalformed(t *testing.T) {
	f := facetFixture(t, 20)

	_, body := f.records(t, "limit=100&facet=nonsense&facet=:value&order=desc")

	assert.Len(t, body.Items, 20, "a malformed selection must not filter everything out")
}

// A facet selection is checked against the indexed facets: a record whose body
// is gone still matches its facets — the expression query is the only filter
// that reads a body.
func TestFacetSelectionNeedsNoBody(t *testing.T) {
	f := facetFixture(t, 20)

	// a lost body store: the inline table the rows point at is gone, so every
	// record's content and JSON payload can no longer be read
	f.clients.ringMu.Lock()
	f.clients.inline = nil
	f.clients.ringMu.Unlock()

	_, body := f.records(t, "limit=100&facets=1&facet=Level:error")

	require.Len(t, body.Items, 10, "the selection filters record by record")
	for _, item := range body.Items {
		assert.Empty(t, item.Content, "the body is not there to read")
	}
	assert.Equal(t, map[string]int{"error": 10}, facetCount(body, "Level"))

	_, facets := f.facetsOf(t, url.Values{"facet": {"Level:error"}})
	assert.Equal(t, 10, facets.FacetRecords)
	// the selected group keeps its siblings; the other group narrows
	assert.Equal(t, map[string]int{"error": 10, "info": 10}, countsOf(facets, "Level"))
	assert.Equal(t, map[string]int{"api": 5, "web": 5}, countsOf(facets, "Service"))
}

// originFacetFixture builds a buffer whose records carry origins (two files
// of one source) and a level facet, with the origins alternating.
func originFacetFixture(t testing.TB, n int) *readApiFixture {
	t.Helper()

	f := facetFixture(t, 0)
	for i := 0; i < n; i++ {
		level := "info"
		origin := &MessageOrigin{Source: "pm2", File: "/logs/out.log"}
		if i%2 == 0 {
			level = "error"
			origin = &MessageOrigin{Source: "pm2", File: "/logs/err.log"}
		}
		line := fmt.Sprintf(`{"level":%q}`, level)
		f.ch <- Message{
			Id: fmt.Sprint(i), Content: line, JsonContent: []byte(line), IsJson: true,
			Mtype: MessageTypeStdout, Ts: 1700000000000 + int64(i), Origin: origin,
		}
	}
	waitForTotal(t, f.clients, uint64(n))
	return f
}

// The origins are a facet: counted over the buffer, selectable, and
// self-excluding like the layout facets.
func TestOriginsAreAFacet(t *testing.T) {
	f := originFacetFixture(t, 10)

	_, whole := f.facetsOf(t, url.Values{})
	assert.Equal(t, map[string]int{
		"origin_source_pm2|out.log": 5,
		"origin_source_pm2|err.log": 5,
	}, countsOf(whole, "origins"), "the count is per file")

	_, sel := f.facetsOf(t, url.Values{"facet": {"origins:origin_source_pm2|err.log"}})
	assert.Equal(t, 5, sel.FacetRecords)

	// the other groups narrow with the origin selection
	assert.Equal(t, map[string]int{"error": 5}, countsOf(sel, "Level"))
	// the origins group keeps its siblings
	assert.Equal(t, map[string]int{
		"origin_source_pm2|out.log": 5,
		"origin_source_pm2|err.log": 5,
	}, countsOf(sel, "origins"))

	// the record reads and the histogram filter by it too
	_, rec := f.records(t, "limit=100&facet=origins:origin_source_pm2|err.log")
	require.Len(t, rec.Items, 5)

	_, hist := f.histogram(t, "buckets=2&facet=origins:origin_source_pm2|err.log")
	assert.Equal(t, 5, hist.Matched)
}

// A facet selection on the record read scans the window for the newest
// matches — it is not a filter over the newest Limit rows only.
func TestFacetSelectionTailReadsTheWholeWindow(t *testing.T) {
	f := originFacetFixture(t, 10)

	// the newest two rows matching the selection: both err.log records
	// (the shortcut used to filter only the newest Limit rows: one match)
	_, body := f.records(t, "limit=2&facet=origins:origin_source_pm2|err.log")

	require.Len(t, body.Items, 2, "the newest matching rows, not the newest rows that happen to match")
	for _, item := range body.Items {
		require.NotNil(t, item.Origin)
		assert.Equal(t, "/logs/err.log", item.Origin.File)
	}
}

// The UI sends scan=all with a facet selection so a rare value's records are
// not hidden by the scan budget. When the selection matches almost every
// record, the read must still stop at the page: the walk used to copy and scan
// the whole window (358k rows, ~1.8s on the box) before taking the newest 500.
func TestFacetSelectionTailReadStopsAtThePage(t *testing.T) {
	f := facetFixture(t, 500)
	for i := 0; i < 500; i++ {
		line := fmt.Sprintf(`{"level":"error","service":"api","n":%d}`, i)
		f.ch <- Message{
			Id: fmt.Sprint(1000 + i), Content: line, JsonContent: []byte(line), IsJson: true,
			Mtype: MessageTypeStdout, Ts: 1700001000000 + int64(i),
		}
	}
	waitForTotal(t, f.clients, 1000)

	_, body := f.records(t, "limit=50&scan=all&facet=Level:error")
	require.Len(t, body.Items, 50)
	assert.Equal(t, 50, body.Returned)
	assert.LessOrEqual(t, body.Scanned, 51, "the read stops once the page is full, not at the end of the buffer")
}

// reloadUppercaseLevelLayout attaches a new layout generation whose Level
// facet is upper-cased: every buffered row is stale and has to be recomputed
// through the new handlers.
func reloadUppercaseLevelLayout(t *testing.T, f *readApiFixture) {
	t.Helper()

	loader := writeLayoutLoader(t, map[string]any{
		"name": "changed",
		"columns": []map[string]any{
			{
				"id": "level", "name": "Level", "faceted": true,
				"handlerTsCode": `(line: Message): CellHandler => ({ text: line.json_content.level.toUpperCase() })`,
			},
		},
	})
	require.NotNil(t, loader.Current())
	f.clients.SetColumnsLoader(loader)
}

// messageHitMaskLabel is the wire path of a self-excluding facet count: which
// selected names a record matches, by facet value and origin label.
func TestFacetSelectorHitMasks(t *testing.T) {
	sel := &facetSelector{
		names: []facetSelectorName{
			{name: "Level", id: 1, known: true, values: map[string]bool{"error": true}},
			{name: "Missing", id: 2, known: false, values: map[string]bool{"x": true}},
			{name: ORIGIN_GROUP, origin: true, values: map[string]bool{"origin_source_pm2|err.log": true}},
		},
		byName: map[string]map[string]bool{
			"Level":      {"error": true},
			"Missing":    {"x": true},
			ORIGIN_GROUP: {"origin_source_pm2|err.log": true},
		},
		idBits:        map[uint16]uint64{1: 1},
		nameBits:      map[string]uint64{"Level": 1, "Missing": 2, ORIGIN_GROUP: 4},
		originBitMask: 4,
	}
	facets := []Facet{{Name: "Level", Value: "error"}, {Name: "Service", Value: "web"}}

	assert.Equal(t, uint64(5), sel.messageHitMaskLabel(facets, "origin_source_pm2|err.log"),
		"the matching level and origin label set their bits")
	assert.Equal(t, uint64(1), sel.messageHitMaskLabel(facets, "origin_source_pm2|out.log"),
		"another origin label does not set the origin bit")
	assert.Equal(t, uint64(4), sel.messageHitMaskLabel([]Facet{{Name: "Level", Value: "info"}}, "origin_source_pm2|err.log"),
		"a non-selected facet value does not match, the origin still does")

	assert.Equal(t, uint64(5), sel.messageHitMask(facets, &MessageOrigin{Source: "pm2", File: "/logs/err.log"}))
	assert.Equal(t, uint64(1), sel.messageHitMask(facets, &MessageOrigin{Source: "pm2", File: "/logs/out.log"}))

	// the selection itself (any origin selected) is checked through the origin
	// label, and a nil selector matches nothing and rejects nothing
	match := &facetSelector{
		names: []facetSelectorName{
			{name: "Level", id: 1, known: true, values: map[string]bool{"error": true}},
			{name: ORIGIN_GROUP, origin: true, values: map[string]bool{"origin_source_pm2|err.log": true}},
		},
		byName: map[string]map[string]bool{
			"Level":      {"error": true},
			ORIGIN_GROUP: {"origin_source_pm2|err.log": true},
		},
		originBitMask: 4,
	}
	assert.True(t, match.matchesMessage(facets, &MessageOrigin{Source: "pm2", File: "/logs/err.log"}))
	assert.False(t, match.matchesMessage(facets, &MessageOrigin{Source: "pm2", File: "/logs/out.log"}))
	assert.True(t, match.matchesMessageLabel(facets, "origin_source_pm2|err.log"))
	assert.False(t, match.matchesMessageLabel(facets, "origin_source_pm2|out.log"))
	assert.False(t, match.matchesMessageLabel([]Facet{{Name: "Level", Value: "info"}}, "origin_source_pm2|err.log"))

	var nilSel *facetSelector
	assert.Equal(t, uint64(0), nilSel.messageHitMask(facets, nil))
	assert.Equal(t, uint64(0), nilSel.messageHitMaskLabel(facets, ""))
	assert.True(t, nilSel.matchesMessage(facets, nil))
	assert.True(t, nilSel.matchesMessageLabel(facets, ""))
}

func TestFacetSelectorExclusiveMaskBounds(t *testing.T) {
	var nilSel *facetSelector
	want, ok := nilSel.exclusiveMask()
	assert.False(t, ok)
	assert.Equal(t, uint64(0), want)

	empty := &facetSelector{}
	_, ok = empty.exclusiveMask()
	assert.False(t, ok, "no selected names cannot be excluded from themselves")

	tooMany := &facetSelector{names: make([]facetSelectorName, 64)}
	_, ok = tooMany.exclusiveMask()
	assert.False(t, ok, "more than 63 names do not fit a uint64 mask")

	small := &facetSelector{names: make([]facetSelectorName, 2)}
	want, ok = small.exclusiveMask()
	require.True(t, ok)
	assert.Equal(t, uint64(0b11), want)
}

// The arena paths read the row's facet range in place. A range that reaches
// past the slab, an unknown name and a zero count are the boundary cases.
func TestFacetSelectorArenaMatching(t *testing.T) {
	arena := &facetRuns{slab: []facetRec{
		{NameID: 1, Value: "error"},
		{NameID: 2, Value: "web"},
	}}
	sel := &facetSelector{
		names: []facetSelectorName{
			{name: "Level", id: 1, known: true, values: map[string]bool{"error": true}},
			{name: ORIGIN_GROUP, origin: true, values: map[string]bool{"origin_na": true}},
		},
		idBits:        map[uint16]uint64{1: 1},
		nameBits:      map[string]uint64{"Level": 1, ORIGIN_GROUP: 2},
		originBitMask: 2,
	}

	assert.Equal(t, uint64(0b11), sel.arenaHitMask(arena, 0, 2, "origin_na"))
	assert.True(t, sel.matchesArena(arena, 0, 2, "origin_na"))
	assert.False(t, sel.matchesArena(arena, 0, 2, "origin_other"))
	assert.Equal(t, uint64(0b10), sel.arenaHitMask(arena, 1, 10, "origin_na"),
		"the row range is clamped to the slab and only the origin matches")
	assert.Equal(t, uint64(0), sel.arenaHitMask(arena, 0, 0, "origin_other"),
		"a zero facet count never matches a known name")

	unknown := &facetSelector{names: []facetSelectorName{
		{name: "Missing", id: 9, known: false, values: map[string]bool{"x": true}},
	}}
	assert.Equal(t, uint64(0), unknown.arenaHitMask(arena, 0, 2, ""))
	assert.False(t, unknown.matchesArena(arena, 0, 2, ""))

	// more than 63 names take the wide-mask path instead of shifting a bit
	many := &facetSelector{}
	for i := 0; i < 64; i++ {
		many.names = append(many.names, facetSelectorName{
			name: ORIGIN_GROUP, origin: true, values: map[string]bool{},
		})
	}
	assert.False(t, many.matchesArena(arena, 0, 1, ""))

	// a range that reaches past the slab is clamped for the match check too
	assert.False(t, sel.matchesArena(arena, 1, 10, "origin_na"))

	// the nil and empty selectors match every row and hit nothing
	var nilSel *facetSelector
	assert.Equal(t, uint64(0), nilSel.arenaHitMask(arena, 0, 2, "origin_na"))
	assert.True(t, nilSel.matchesArena(arena, 0, 2, "origin_na"))
	assert.True(t, (&facetSelector{}).matchesArena(arena, 0, 2, ""))
}

// The facet endpoint's layout fast path is an optimisation of the same count:
// walking the messages has to produce exactly the same numbers, including the
// self-excluding sibling counts and the origins group.
func TestFacetCountsWalkPathMatchesTheLayoutFastPath(t *testing.T) {
	f := facetFixture(t, 20)
	sel := f.clients.compileFacetMatch(map[string]map[string]bool{
		"Level":   {"error": true},
		"Service": {"web": true},
	})

	layout, err := f.clients.FacetCounts(ReadWindowRequest{
		FacetMatch: sel, Facets: f.clients.FacetsFor,
		LayoutFacets: true, SelfExclude: true,
	})
	require.NoError(t, err)

	walked, err := f.clients.FacetCounts(ReadWindowRequest{
		FacetMatch: sel, Facets: f.clients.FacetsFor,
		SelfExclude: true,
	})
	require.NoError(t, err)

	assert.Equal(t, 5, layout.FacetRecords)
	assert.Equal(t, layout.FacetRecords, walked.FacetRecords)
	assert.Equal(t, layout.Scanned, walked.Scanned)
	assert.Equal(t, layout.Facets, walked.Facets)

	// error and web intersect in 5 records; each group keeps its siblings
	assert.Equal(t, map[string]int{"error": 5, "info": 5}, walked.Facets["Level"])
	assert.Equal(t, map[string]int{"api": 5, "web": 5}, walked.Facets["Service"])
	assert.Equal(t, map[string]int{"origin_na": 5}, walked.Facets[ORIGIN_GROUP])
}

// Without SelfExclude the walk path filters the record's own facets and no
// facet contributes a sibling value.
func TestFacetCountsWalkPathWithoutSelfExclusion(t *testing.T) {
	f := facetFixture(t, 20)
	sel := f.clients.compileFacetMatch(map[string]map[string]bool{
		"Level":   {"error": true},
		"Service": {"web": true},
	})

	result, err := f.clients.FacetCounts(ReadWindowRequest{
		FacetMatch: sel, Facets: f.clients.FacetsFor,
	})
	require.NoError(t, err)

	assert.Equal(t, 5, result.FacetRecords)
	assert.Equal(t, map[string]int{"error": 5}, result.Facets["Level"])
	assert.Equal(t, map[string]int{"web": 5}, result.Facets["Service"])
}

// The origins group is added even when the counted facets are empty.
func TestFacetCountsWalkPathKeepsOriginsOnly(t *testing.T) {
	f := facetFixture(t, 4)

	result, err := f.clients.FacetCounts(ReadWindowRequest{
		Facets: func(Message) []Facet { return nil },
	})
	require.NoError(t, err)

	assert.Nil(t, result.Facets["Level"])
	assert.Equal(t, map[string]int{"origin_na": 4}, result.Facets[ORIGIN_GROUP])
}

func TestRowMatchesFacetsWithStaleRows(t *testing.T) {
	f := facetFixture(t, 4)

	f.clients.ringMu.RLock()
	row, found := f.clients.ring.At(0)
	f.clients.ringMu.RUnlock()
	require.True(t, found)

	assert.True(t, f.clients.rowMatchesFacets(row, nil, 0), "no selection matches every row")

	reloadUppercaseLevelLayout(t, f)
	sel := f.clients.compileFacetMatch(map[string]map[string]bool{"Level": {"ERROR": true}})
	epoch := f.clients.currentSet().Epoch()

	assert.True(t, f.clients.rowMatchesFacets(row, sel, epoch),
		"a stale row is recomputed from the body for the new layout")
	assert.True(t, f.clients.rowMatchesFacets(row, sel, epoch),
		"the second check reads the recomputed facets from the memo")
}
