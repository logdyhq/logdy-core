package http

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/logdyhq/logdy-core/columns"
	. "github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fullFacetScan reads the facets through the same request the handler builds
// but without the cache key: the recomputed answer the incremental counts
// must equal exactly.
func fullFacetScan(t *testing.T, f *readApiFixture, params url.Values) facetsResponse {
	t.Helper()

	req := ReadWindowRequest{}
	if raw := params.Get("from"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		require.NoError(t, err)
		req.FromTs = v
	}
	if raw := params.Get("to"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		require.NoError(t, err)
		req.ToTs = v
	}
	req.FacetMatch = f.clients.compileFacetMatch(parseFacetSelection(params["facet"]))
	filter, err := f.clients.queryFilter(params.Get("q"))
	require.NoError(t, err)
	req.Filter = filter
	req.Facets = f.clients.FacetsFor
	req.LayoutFacets = true
	req.SelfExclude = true

	res, err := f.clients.FacetCounts(req)
	require.NoError(t, err)
	return facetsResponse{Facets: sortFacetCounts(res.Facets), FacetRecords: res.FacetRecords, Scanned: res.Scanned}
}

// pushFacetRows appends n facet-fixture rows starting at index from.
func pushFacetRows(t *testing.T, f *readApiFixture, from, n int) {
	t.Helper()
	for i := from; i < from+n; i++ {
		level := "info"
		if i%2 == 0 {
			level = "error"
		}
		service := "api"
		if i%4 >= 2 {
			service = "web"
		}
		line := fmt.Sprintf(`{"level":%q,"service":%q,"n":%d}`, level, service, i)
		f.ch <- Message{
			Id: fmt.Sprint(i), Content: line, JsonContent: []byte(line), IsJson: true,
			Mtype: MessageTypeStdout, Ts: 1700000000000 + int64(i),
		}
	}
	waitForTotal(t, f.clients, uint64(from+n))
}

// The incremental answer equals a fresh full scan: more rows, the same
// question, no recompute of the rows already counted.
func TestIncrementalFacetCountsMatchTheFullScan(t *testing.T) {
	for name, params := range map[string]url.Values{
		"whole buffer": {},
		"a selection":  {"facet": {"Level:error"}},
		"a window":     {"from": {"1700000000010"}, "to": {"1700000000025"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := facetFixture(t, 40)

			_, first := f.facetsOf(t, params)
			require.NotNil(t, first.Facets)
			fullFirst := fullFacetScan(t, f, params)
			assert.Equal(t, fullFirst.Facets, first.Facets, "the first read is the full scan")
			assert.Equal(t, fullFirst.FacetRecords, first.FacetRecords)
			assert.Equal(t, fullFirst.Scanned, first.Scanned)

			// the state is counted; add rows and read again: the incremental
			// answer must equal the fresh full scan of the grown buffer
			pushFacetRows(t, f, 40, 20)
			_, inc := f.facetsOf(t, params)
			full := fullFacetScan(t, f, params)
			assert.Equal(t, full.Facets, inc.Facets)
			assert.Equal(t, full.FacetRecords, inc.FacetRecords)
			assert.Equal(t, full.Scanned, inc.Scanned)

			// nothing new: the same answer from the state
			_, idle := f.facetsOf(t, params)
			assert.Equal(t, inc.Facets, idle.Facets)
			assert.Equal(t, inc.FacetRecords, idle.FacetRecords)
		})
	}
}

// The origins facet counts incrementally too.
func TestIncrementalOriginsFacet(t *testing.T) {
	f := originFacetFixture(t, 10)
	params := url.Values{"facet": {"origins:origin_source_pm2|err.log"}}

	_, first := f.facetsOf(t, params)
	require.NotEmpty(t, countsOf(first, "origins"))

	f.ch <- Message{
		Id: "more", Content: `{"level":"error"}`, JsonContent: []byte(`{"level":"error"}`), IsJson: true,
		Mtype: MessageTypeStdout, Ts: 1700000001000,
		Origin: &MessageOrigin{Source: "pm2", File: "/logs/err.log"},
	}
	waitForTotal(t, f.clients, 11)

	_, inc := f.facetsOf(t, params)
	full := fullFacetScan(t, f, params)
	assert.Equal(t, full.Facets, inc.Facets)
	assert.Equal(t, full.FacetRecords, inc.FacetRecords)
}

// An eviction (the buffer's first sequence moves) recomputes instead of
// keeping the counts of rows that are gone.
func TestIncrementalFacetCountsRecomputeAfterEviction(t *testing.T) {
	f := facetFixture(t, 40)
	_, _ = f.facetsOf(t, url.Values{})

	// shrink the buffer: the oldest rows are evicted
	f.clients.SetBufferLimits(20, 0)

	_, inc := f.facetsOf(t, url.Values{})
	full := fullFacetScan(t, f, url.Values{})
	assert.Equal(t, full.Facets, inc.Facets)
	assert.Equal(t, full.FacetRecords, inc.FacetRecords)
}

// A layout change (a new epoch) and a reset both invalidate the state.
func TestIncrementalFacetCountsRecomputeOnLayoutChangeAndReset(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, columns.DEFAULT_CONFIG_FILE)
	writeLayout := func(serviceName string) {
		body := `{"name":"t","columns":[
			{"id":"level","name":"Level","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.level })"},
			{"id":"service","name":"` + serviceName + `","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.service })"}]}`
		require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	}
	writeLayout("Service")

	f := newReadApiFixture(t, 1000, 0)
	f.cols = columns.NewLoader(path)
	f.clients.SetColumnsLoader(f.cols)
	pushFacetRows(t, f, 0, 30)

	_, first := f.facetsOf(t, url.Values{})
	require.NotEmpty(t, countsOf(first, "Service"))

	// the layout changed: the same question recomputes under the new epoch
	writeLayout("Renamed")
	f.cols.Refresh()
	pushFacetRows(t, f, 30, 10)
	_, inc := f.facetsOf(t, url.Values{})
	full := fullFacetScan(t, f, url.Values{})
	assert.Equal(t, full.Facets, inc.Facets)
	assert.Equal(t, full.FacetRecords, inc.FacetRecords)

	// a reset forgets the buffer and the counts
	f.clients.Reset()
	_, after := f.facetsOf(t, url.Values{})
	assert.Empty(t, after.Facets)
	assert.Equal(t, 0, after.FacetRecords)
}

// A purge takes a source's rows out of the middle of the buffer: the counts
// recompute for every question.
func TestIncrementalFacetCountsRecomputeAfterPurge(t *testing.T) {
	f := originFacetFixture(t, 10)
	_, before := f.facetsOf(t, url.Values{})
	require.Equal(t, 10, before.FacetRecords)

	f.clients.PurgeSource("pm2")
	_, inc := f.facetsOf(t, url.Values{})
	full := fullFacetScan(t, f, url.Values{})
	assert.Equal(t, full.Facets, inc.Facets)
	assert.Equal(t, full.FacetRecords, inc.FacetRecords)
	assert.Equal(t, 0, inc.FacetRecords)
}
