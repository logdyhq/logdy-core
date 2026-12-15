package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The reaper's clear: the buffer, the facets and the caches go; an empty
// buffer has nothing to release and does not count as a pass.
func TestReaperClearsTheIdleBuffer(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.ingestJSON(t, 10)
	waitForTotal(t, f.clients, 10)
	require.Equal(t, 10, f.clients.Window().Count)

	assert.True(t, f.clients.reap())
	assert.Equal(t, 0, f.clients.Window().Count)
	assert.False(t, f.clients.reap(), "an empty buffer has nothing to release")

	// the facets the records indexed are gone with them
	rec := httptest.NewRecorder()
	handleV1Facets(f.config, f.clients)(rec, httptest.NewRequest(http.MethodGet, "/api/v1/facets", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), "level")
}

// A data read restarts the countdown; after a full idle window the loop
// clears the buffer.
func TestReaperWaitsForAQueryAndClearsAfterTheIdleWindow(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.clients.SetReaper(true, time.Second, nil)
	f.ingestJSON(t, 5)
	waitForTotal(t, f.clients, 5)

	time.Sleep(600 * time.Millisecond)
	f.clients.NoteQuery()
	time.Sleep(600 * time.Millisecond)
	assert.Equal(t, 5, f.clients.Window().Count, "a query restarts the countdown")

	require.Eventually(t, func() bool { return f.clients.Window().Count == 0 },
		3*time.Second, 50*time.Millisecond, "the reaper clears the idle buffer")
}

// A source backfill is activity: the reaper holds off while it runs and
// starts counting once it is done.
func TestReaperHoldsOffWhileASourceLoads(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	var loading atomic.Bool
	loading.Store(true)
	f.clients.SetReaper(true, time.Second, loading.Load)
	f.ingestJSON(t, 5)
	waitForTotal(t, f.clients, 5)

	time.Sleep(1200 * time.Millisecond)
	assert.Equal(t, 5, f.clients.Window().Count, "a backfill holds the reaper off")

	loading.Store(false)
	require.Eventually(t, func() bool { return f.clients.Window().Count == 0 },
		3*time.Second, 50*time.Millisecond)
}

func TestReaperDisabled(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.clients.SetReaper(false, time.Second, nil)
	assert.False(t, f.clients.reaperRunning())
	f.ingestJSON(t, 3)
	waitForTotal(t, f.clients, 3)

	time.Sleep(1200 * time.Millisecond)
	assert.Equal(t, 3, f.clients.Window().Count, "a disabled reaper never clears")
}

// The data reads are what "querying" means: each of them restarts the
// countdown.
func TestReaperCountsTheReadsAsQueries(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.clients.SetReaper(true, time.Minute, nil)
	f.ingestJSON(t, 3)
	waitForTotal(t, f.clients, 3)

	aged := time.Now().Add(-time.Hour).UnixNano()
	handlers := map[string]http.HandlerFunc{
		"records":    handleV1Records(f.config, f.clients, f.cols),
		"facets":     handleV1Facets(f.config, f.clients),
		"histogram":  handleV1Histogram(f.clients),
		"signatures": handleV1Signatures(f.config, f.clients),
	}
	for name, h := range handlers {
		t.Run(name, func(t *testing.T) {
			f.clients.lastQuery.Store(aged)
			rec := httptest.NewRecorder()
			h(rec, httptest.NewRequest(http.MethodGet, "/api/v1/"+name+"?limit=1", nil))
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Less(t, time.Since(time.Unix(0, f.clients.lastQuery.Load())), time.Second,
				"the read restarts the reaper's countdown")
		})
	}
}

// The meta poll (the UI's heartbeat) is not a data read: an open tab that
// only asks for the stats does not keep the buffer alive.
func TestReaperIgnoresTheMetaPoll(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.clients.SetReaper(true, time.Minute, nil)
	f.ingestJSON(t, 2)
	waitForTotal(t, f.clients, 2)
	aged := time.Now().Add(-time.Hour).UnixNano()
	f.clients.lastQuery.Store(aged)

	rec := httptest.NewRecorder()
	handleV1Meta(f.config, f.clients, f.cols)(rec, httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, aged, f.clients.lastQuery.Load(), "the stats poll is not a query")
}

// Attaching a source is deliberate use of the buffer: the reaper's countdown
// restarts.
func TestReaperCountsASourceAttach(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.clients.SetReaper(true, time.Minute, nil)
	aged := time.Now().Add(-time.Hour).UnixNano()
	f.clients.lastQuery.Store(aged)

	old := Clients
	Clients = f.clients
	defer func() { Clients = old }()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/sources/attach", strings.NewReader(`{"sources":["nginx"]}`))
	handleSourcesAttach(newFakeSources(), "")(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Less(t, time.Since(time.Unix(0, f.clients.lastQuery.Load())), time.Second)
}
