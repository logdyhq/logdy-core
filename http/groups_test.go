package http

import (
	"fmt"
	"net/http"
	"net/url"
	"testing"

	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// covCHistMatchOf packs a buffered row the way the histogram state remembers a
// match: sequence, facet range and origin.
func covCHistMatchOf(row Row) *histMatch {
	return &histMatch{
		seq:  row.Seq,
		ts:   row.Ts,
		base: row.FacetBase,
		pack: row.OriginID<<12 | uint32(row.FacetCount),
	}
}

func TestGroupValueOfRowReadsTheArenaValues(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)
	base := int64(1700000000000)
	f.ch <- messageWithFacets(1, base,
		Facet{Name: "Tag", Value: "api"},
		Facet{Name: "Tag", Value: "slow"},
		Facet{Name: "Tag", Value: "http"},
	)
	f.ch <- messageWithFacets(2, base+1000, Facet{Name: "Level", Value: "error"})
	waitForTotal(t, f.clients, 2)

	f.clients.ringMu.RLock()
	tagged, _ := f.clients.ring.At(0)
	untagged, _ := f.clients.ring.At(1)
	f.clients.ringMu.RUnlock()

	// every value of the group is returned: the first and the rest
	value, extra, ok := f.clients.groupValueOfRow(tagged, "Tag", 0)
	require.True(t, ok)
	assert.Equal(t, "api", value)
	require.NotNil(t, extra)
	assert.Equal(t, []string{"slow", "http"}, *extra)

	// the group exists in the arena but this row carries no value for it
	value, extra, ok = f.clients.groupValueOfRow(untagged, "Tag", 0)
	require.True(t, ok)
	assert.Equal(t, NONE_GROUP_VALUE, value)
	assert.Nil(t, extra)

	// a range outside the arena is answered as (none), not read out of bounds
	value, extra, ok = f.clients.groupValueOfRow(Row{Seq: 1, FacetBase: 1 << 20, FacetCount: 1}, "Tag", 0)
	require.True(t, ok)
	assert.Equal(t, NONE_GROUP_VALUE, value)
	assert.Nil(t, extra)

	// the origins group is the row's origin label
	value, extra, ok = f.clients.groupValueOfRow(tagged, ORIGIN_GROUP, 0)
	require.True(t, ok)
	assert.Equal(t, "origin_na", value)
	assert.Nil(t, extra)
}

func TestGroupValuesOfMessageReadsEveryFacetValue(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)
	base := int64(1700000000000)
	f.ch <- messageWithFacets(1, base, Facet{Name: "Tag", Value: "api"}, Facet{Name: "Tag", Value: "slow"})
	f.ch <- messageWithFacets(2, base+1000, Facet{Name: "Tag", Value: "api"})
	waitForTotal(t, f.clients, 2)

	f.clients.ringMu.RLock()
	twoValues, _ := f.clients.ring.At(0)
	oneValue, _ := f.clients.ring.At(1)
	f.clients.ringMu.RUnlock()

	value, extra := f.clients.groupValuesOfMessage(twoValues, "Tag")
	assert.Equal(t, "api", value)
	require.NotNil(t, extra)
	assert.Equal(t, []string{"slow"}, *extra)

	value, extra = f.clients.groupValuesOfMessage(oneValue, "Tag")
	assert.Equal(t, "api", value)
	assert.Nil(t, extra)
}

func TestAddGroupCountsFoldsPastTheCap(t *testing.T) {
	series := map[string]*HistogramGroup{}
	for i := 0; i < MAX_GROUP_VALUES; i++ {
		addGroupCounts(series, 2, i%2, fmt.Sprintf("v%03d", i))
	}
	require.Len(t, series, MAX_GROUP_VALUES)
	assert.NotContains(t, series, OTHER_GROUP_VALUE)

	addGroupCounts(series, 2, 1, "overflow-a")

	require.Len(t, series, MAX_GROUP_VALUES+1)
	other, ok := series[OTHER_GROUP_VALUE]
	require.True(t, ok, "a value past the cap folds into (other)")
	assert.Equal(t, 1, other.Total)
	assert.Equal(t, []int{0, 1}, other.Counts)

	addGroupCounts(series, 2, 0, "overflow-b")

	assert.Equal(t, 2, other.Total, "the existing (other) series is reused")
	assert.Equal(t, []int{1, 1}, other.Counts)
	assert.Len(t, series, MAX_GROUP_VALUES+1)
}

func TestRowBySeqLockedFindsBufferedRows(t *testing.T) {
	clients := readWindowFixture(t, 20)

	clients.ringMu.RLock()
	for _, seq := range []uint64{1, 7, 10, 20} {
		row, ok := clients.rowBySeqLocked(seq)
		require.True(t, ok, "seq %d is buffered", seq)
		assert.Equal(t, seq, row.Seq)
	}
	_, ok := clients.rowBySeqLocked(0)
	assert.False(t, ok, "no row has seq 0")
	_, ok = clients.rowBySeqLocked(21)
	assert.False(t, ok, "past the last row")
	clients.ringMu.RUnlock()

	empty := NewClientsWithBuffer(make(chan Message, 1), 10, 0)
	empty.ringMu.RLock()
	_, ok = empty.rowBySeqLocked(1)
	empty.ringMu.RUnlock()
	assert.False(t, ok, "an empty ring has no rows")
}

// The remembered matches carry the facet range, not the facets: a question's
// facet selection is checked against the arena for the current layout and
// recomputed for rows an older layout left stale.
func TestHistMatchMatchesAcrossLayoutEpochs(t *testing.T) {
	f := facetFixture(t, 10)
	epoch := f.clients.currentSet().Epoch()
	sel := f.clients.compileFacetMatch(map[string]map[string]bool{"Level": {"error": true}})
	other := f.clients.compileFacetMatch(map[string]map[string]bool{"Level": {"info": true}})

	f.clients.ringMu.RLock()
	row, found := f.clients.ring.At(0)
	f.clients.ringMu.RUnlock()
	require.True(t, found)
	m := covCHistMatchOf(row)

	assert.True(t, f.clients.histMatchMatches(m, nil, epoch), "no selection matches every match")
	assert.True(t, f.clients.histMatchMatches(m, sel, epoch), "the current layout's arena answers")
	assert.False(t, f.clients.histMatchMatches(m, other, epoch))

	// a layout change makes every remembered match's row stale
	reloadUppercaseLevelLayout(t, f)
	staleEpoch := f.clients.currentSet().Epoch()
	upper := f.clients.compileFacetMatch(map[string]map[string]bool{"Level": {"ERROR": true}})
	lower := f.clients.compileFacetMatch(map[string]map[string]bool{"Level": {"error": true}})

	assert.True(t, f.clients.histMatchMatches(m, upper, staleEpoch),
		"the stale row is recomputed from the body")
	assert.True(t, f.clients.histMatchMatches(m, upper, staleEpoch),
		"the recomputed facets are memoised for the next check")
	assert.False(t, f.clients.histMatchMatches(m, lower, staleEpoch))

	// a remembered match whose row is no longer in the ring cannot match
	assert.False(t, f.clients.histMatchMatches(&histMatch{seq: 0}, upper, staleEpoch))
}

func TestHistMatchMatchesOriginSelection(t *testing.T) {
	f := originFacetFixture(t, 10)
	epoch := f.clients.currentSet().Epoch()
	sel := f.clients.compileFacetMatch(map[string]map[string]bool{
		ORIGIN_GROUP: {"origin_source_pm2|err.log": true},
	})
	require.True(t, sel.wantsOrigin())

	f.clients.ringMu.RLock()
	row, found := f.clients.ring.At(0)
	f.clients.ringMu.RUnlock()
	require.True(t, found)

	assert.True(t, f.clients.histMatchMatches(covCHistMatchOf(row), sel, epoch))
}

// A view over remembered matches is rebuilt when the front of the matches is
// pruned. After a layout change those matches are stale rows, so rebuilding
// the view recomputes their facets — through the body first, through the memo
// once it is warm.
func TestHistogramFacetViewRebuildsAfterLayoutChangeAndEviction(t *testing.T) {
	f := facetFixture(t, 20)
	oldSel := f.clients.compileFacetMatch(map[string]map[string]bool{"Level": {"error": true}})

	first, err := f.clients.Histogram(HistogramRequest{
		Buckets: 4, FacetMatch: oldSel, FacetKey: "level:error", CacheKey: "view-test",
	})
	require.NoError(t, err)
	require.Equal(t, 10, first.Matched)

	reloadUppercaseLevelLayout(t, f)
	newSel := f.clients.compileFacetMatch(map[string]map[string]bool{"Level": {"ERROR": true}})

	// evict the front: the state prunes its matches and rebuilds the views
	f.clients.SetBufferLimits(12, 0)

	second, err := f.clients.Histogram(HistogramRequest{
		Buckets: 4, FacetMatch: newSel, FacetKey: "level:ERROR", CacheKey: "view-test",
	})
	require.NoError(t, err)
	assert.Equal(t, 6, second.Matched, "the surviving stale rows are recomputed for the new layout")

	// memoise the recomputed facets, then evict again so the next view has to
	// re-examine the stale matches through the memo
	f.facetsOf(t, url.Values{})
	f.clients.SetBufferLimits(8, 0)

	third, err := f.clients.Histogram(HistogramRequest{
		Buckets: 4, FacetMatch: newSel, FacetKey: "level:ERROR-memo", CacheKey: "view-test",
	})
	require.NoError(t, err)
	assert.Equal(t, 4, third.Matched, "the memoised facets answer the rebuilt view")
}

// One state remembers a bounded number of facet selections; the oldest view
// is dropped once the cap is reached (a sidebar with many clicks must not
// grow the histogram cache without limit).
func TestHistogramBoundsTheRememberedFacetViews(t *testing.T) {
	f := facetFixture(t, 20)
	selections := [][]string{
		{"Level:error"},
		{"Level:info"},
		{"Service:api"},
		{"Service:web"},
		{"Level:error", "Service:api"},
		{"Level:info", "Service:api"},
		{"Level:error", "Service:web"},
		{"Level:info", "Service:web"},
		{"Level:missing"},
	}
	require.Greater(t, len(selections), histViewsCap)

	var last HistogramResult
	for _, selection := range selections {
		values := url.Values{"buckets": {"4"}}
		for _, facet := range selection {
			values.Add("facet", facet)
		}
		recorder, body := f.histogram(t, values.Encode())
		require.Equal(t, http.StatusOK, recorder.Code, "selection %v", selection)
		last = body
	}
	assert.Equal(t, 0, last.Matched, "the last selection matches nothing")

	f.clients.histMu.Lock()
	states := make([]*histState, 0, len(f.clients.histStates))
	for _, state := range f.clients.histStates {
		states = append(states, state)
	}
	f.clients.histMu.Unlock()
	require.Len(t, states, 1)

	states[0].mu.Lock()
	views := len(states[0].views)
	states[0].mu.Unlock()
	assert.Equal(t, histViewsCap, views)
}
