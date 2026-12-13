package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Searching outside the column data must see every record: scan=all walks the
// whole buffer instead of the 20k budget, and the status endpoint reports the
// walk while it runs.
func TestScanAllWalksPastTheBudgetAndReportsProgress(t *testing.T) {
	f := newReadApiFixture(t, 40_000, 0)

	base := time.Now().Add(-time.Hour).UnixMilli()
	total := DEFAULT_SCAN_LIMIT + 5_000
	for i := 0; i < total; i++ {
		content := "filler"
		if i < 3 {
			content = "needle"
		}
		f.ch <- Message{
			Id:      fmt.Sprint(i),
			Content: content,
			Mtype:   MessageTypeStdout,
			Ts:      base + int64(i)*1000,
		}
	}
	waitForTotal(t, f.clients, uint64(total))

	q := url.QueryEscape(`raw == "needle"`)

	// the budgeted read stops at the scan window and misses the needles
	// sitting past it (the problem a full scan fixes)
	_, budgeted := f.records(t, "q="+q)
	assert.LessOrEqual(t, budgeted.Scanned, DEFAULT_SCAN_LIMIT)
	assert.Zero(t, budgeted.Returned, "the budgeted read cannot see past its window")

	// scan=all walks everything and finds the needles anywhere in the buffer
	rec := httptest.NewRecorder()
	handler := readApiMiddleware(f.config, handleV1Records(f.config, f.clients, f.cols))
	handler(rec, httptest.NewRequest(http.MethodGet, "/api/v1/records?q="+q+"&scan=all&limit=10", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var full recordsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &full))
	assert.GreaterOrEqual(t, full.Scanned, total, "every record was examined")
	assert.GreaterOrEqual(t, full.Returned, 3, "the needles were found beyond the budget")

	// the status endpoint reports the scan state the UI polls
	rec2 := httptest.NewRecorder()
	handleV1ScanStatus(f.clients, nil)(rec2, httptest.NewRequest(http.MethodGet, "/api/v1/scan-status", nil))
	require.Equal(t, http.StatusOK, rec2.Code)

	var ops map[string]ScanStatus
	require.NoError(t, json.Unmarshal(rec2.Body.Bytes(), &ops))
	status := ops["records"]
	assert.False(t, status.Running, "the scan finished before the poll")
	assert.GreaterOrEqual(t, status.Scanned, int64(total))
	assert.GreaterOrEqual(t, status.Matched, int64(3))
}

// Every heavy walk reports its own progress slot: the facets count and the
// chart walk are the operations the UI shows a loader for.
func TestFacetsAndHistogramReportProgress(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	base := time.Now().Add(-time.Hour).UnixMilli()
	for i := 0; i < 20; i++ {
		f.ch <- Message{
			Id:      fmt.Sprint(i),
			Content: "x",
			Mtype:   MessageTypeStdout,
			Ts:      base + int64(i)*1000,
			Origin:  &MessageOrigin{Source: "pm2", Level: "info"},
		}
	}
	waitForTotal(t, f.clients, 20)

	_, err := f.clients.FacetCounts(ReadWindowRequest{})
	require.NoError(t, err)
	_, err = f.clients.Histogram(HistogramRequest{Buckets: 4})
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	handleV1ScanStatus(f.clients, nil)(rec, httptest.NewRequest(http.MethodGet, "/api/v1/scan-status", nil))

	var ops map[string]ScanStatus
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &ops))

	for _, op := range []string{"facets", "histogram"} {
		status, ok := ops[op]
		require.True(t, ok, "the %s walk reported progress", op)
		assert.False(t, status.Running, "%s finished", op)
		assert.Equal(t, int64(20), status.Scanned, "%s walked every record", op)
	}
}
