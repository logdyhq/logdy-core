package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The default is same-origin only: a page on another origin gets no CORS
// headers at all. --cors-origin names the origins that do — and only those.
func TestCORSAllowlist(t *testing.T) {
	t.Cleanup(func() { setCORSOrigins(nil) })

	handler := corsMiddleware(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	page := func(origin string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil)
		req.Header.Set("Origin", origin)

		return req
	}

	// no --cors-origin: the API stays same-origin only
	setCORSOrigins(nil)
	recorder := httptest.NewRecorder()
	handler(recorder, page("https://app.example"))
	assert.Empty(t, recorder.Header().Get("Access-Control-Allow-Origin"))

	// an allowlisted origin (with a trailing slash, as people type it)
	setCORSOrigins([]string{"https://App.Example/"})
	recorder = httptest.NewRecorder()
	handler(recorder, page("https://app.example"))
	assert.Equal(t, "https://app.example", recorder.Header().Get("Access-Control-Allow-Origin"))
	assert.Contains(t, recorder.Header().Get("Vary"), "Origin")

	// the preflight is answered without reaching the handler
	preflight := httptest.NewRequest(http.MethodOptions, "/api/v1/records", nil)
	preflight.Header.Set("Origin", "https://app.example")
	preflight.Header.Set("Access-Control-Request-Method", "GET")
	recorder = httptest.NewRecorder()
	handler(recorder, preflight)
	assert.Equal(t, http.StatusNoContent, recorder.Code)
	assert.Contains(t, recorder.Header().Get("Access-Control-Allow-Methods"), "GET")
	assert.Contains(t, recorder.Header().Get("Access-Control-Allow-Headers"), "Authorization")

	// another origin gets nothing, and neither does the allowlisted one when
	// the list is cleared again
	recorder = httptest.NewRecorder()
	handler(recorder, page("https://evil.example"))
	assert.Empty(t, recorder.Header().Get("Access-Control-Allow-Origin"))

	setCORSOrigins(nil)
	recorder = httptest.NewRecorder()
	handler(recorder, page("https://app.example"))
	assert.Empty(t, recorder.Header().Get("Access-Control-Allow-Origin"))

	// a bad entry does not open anything
	setCORSOrigins([]string{"javascript:alert(1)", "not an origin", ""})
	recorder = httptest.NewRecorder()
	handler(recorder, page("javascript:alert(1)"))
	assert.Empty(t, recorder.Header().Get("Access-Control-Allow-Origin"))
}

// The same-origin gate (which guards the mutating endpoints and the websocket)
// admits an allowlisted origin and refuses every other one.
func TestCORSSameOriginGate(t *testing.T) {
	t.Cleanup(func() { setCORSOrigins(nil) })

	req := func(origin string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/sources/attach", nil)
		r.Host = "localhost:8080"
		r.Header.Set("Origin", origin)

		return r
	}

	assert.False(t, sameOriginRequest(req("https://app.example")), "the default is same-origin only")

	setCORSOrigins([]string{"https://app.example"})
	assert.True(t, sameOriginRequest(req("https://app.example")), "an allowlisted origin is admitted")
	assert.True(t, sameOriginRequest(req("http://localhost:8080")), "the page itself still works")
	assert.False(t, sameOriginRequest(req("https://evil.example")), "every other origin is refused")
}

// The websocket follows the same list: an allowlisted origin upgrades, a
// foreign one does not.
func TestWsAdmitsAnAllowlistedOrigin(t *testing.T) {
	t.Cleanup(func() { setCORSOrigins(nil) })
	setCORSOrigins([]string{"https://app.example"})

	f := newHandlersFixture(t)
	server := httptest.NewServer(http.HandlerFunc(handleWs("", f.clients)))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/"

	conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": {"https://app.example"}})
	require.NoError(t, err, "an allowlisted origin may open the socket")
	defer conn.Close()

	_, _, err = websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": {"https://evil.example"}})
	require.Error(t, err, "every other origin is still refused")
}
