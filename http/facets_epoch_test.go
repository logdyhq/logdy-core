package http

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/columns"
	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func facetedTeamLoader(t *testing.T) *columns.Loader {
	t.Helper()
	path := filepath.Join(t.TempDir(), "logdy.config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"name": "test",
		"columns": [
			{"id": "team", "name": "Team", "faceted": true, "handlerTsCode": "(line: Message): CellHandler => ({ text: line.json_content.team })"}
		]
	}`), 0644))
	return columns.NewLoader(path)
}

// A column made faceted after records were ingested must group the whole
// buffer in the chart, not just the rows appended after the change: the
// grouping goes through FacetsFor, which recomputes stale records.
func TestHistogramGroupsTheWholeBufferAfterAFacetedColumnIsAdded(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	// records arrive while the layout has no such column — stale from birth
	base := time.Now().Add(-time.Hour).UnixMilli()
	for i, team := range []string{"red", "blue"} {
		f.ch <- Message{
			Id:          fmt.Sprint(i),
			Content:     `{"team":"` + team + `"}`,
			JsonContent: json.RawMessage(`{"team":"` + team + `"}`),
			Mtype:       MessageTypeStdout,
			Ts:          base + int64(i)*1000,
		}
	}
	waitForTotal(t, f.clients, 2)

	// now the column exists and is faceted (a new epoch)
	f.clients.SetColumnsLoader(facetedTeamLoader(t))

	_, body := f.histogram(t, "buckets=2&group=Team")

	totals := map[string]int{}
	for _, group := range body.Groups {
		totals[group.Value] = group.Total
	}
	assert.Equal(t, 1, totals["red"], "the record ingested before the change is grouped too")
	assert.Equal(t, 1, totals["blue"], "not only the newly appended rows")
}

// The recomputation is memoised: layout handlers run once per record per
// layout, not once per query (the 5.5s facets call).
func TestFacetsForMemoisesRecomputedFacets(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	msg := Message{
		Seq:         42,
		Content:     `{"team":"red"}`,
		JsonContent: json.RawMessage(`{"team":"red"}`),
		Mtype:       MessageTypeStdout,
		Ts:          time.Now().UnixMilli(),
	}

	f.clients.SetColumnsLoader(facetedTeamLoader(t))

	first := f.clients.FacetsFor(msg)
	require.NotEmpty(t, first, "the stale record is recomputed")
	assert.Equal(t, "Team", first[0].Name)
	assert.Equal(t, "red", first[0].Value)

	f.clients.facetCacheMu.Lock()
	cached := f.clients.facetCache[msg.Seq]
	f.clients.facetCacheMu.Unlock()
	assert.Equal(t, first, cached.facets, "the recompute is memoised for the next query")

	second := f.clients.FacetsFor(msg)
	assert.Equal(t, first, second)
}
