package http

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSameOriginRequest(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "http://localhost:8080/api/config/save", nil)
	r.Host = "localhost:8080"

	assert.True(t, sameOriginRequest(r), "no Origin: not a browser")

	r.Header.Set("Origin", "http://localhost:8080")
	assert.True(t, sameOriginRequest(r), "the page's own origin")

	r.Header.Set("Origin", "http://evil.example")
	assert.False(t, sameOriginRequest(r), "cross-site")

	r.Header.Set("Origin", "not a url")
	assert.False(t, sameOriginRequest(r), "a malformed origin is refused, not ignored")
}

// The saved layout carries the column TypeScript handlers that run in this
// process: it must not be writable without the UI password, nor from a page on
// another origin.
func TestConfigSaveRequiresTheUiPasswordAndSameOrigin(t *testing.T) {
	dir := t.TempDir()
	previous, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(previous) })

	save := func(target, origin string) int {
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{"layout":"{}"}`))
		req.Host = "localhost:8080"
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		handleClientSettingsSave("secret")(recorder, req)
		return recorder.Code
	}

	assert.Equal(t, http.StatusForbidden, save("/api/config/save", ""), "no password")
	assert.Equal(t, http.StatusForbidden, save("/api/config/save?password=wrong", ""), "wrong password")
	assert.Equal(t, http.StatusForbidden, save("/api/config/save?password=secret", "http://evil.example"), "cross-origin")
	assert.Equal(t, http.StatusOK, save("/api/config/save?password=secret", "http://localhost:8080"), "the page itself")
	assert.Equal(t, http.StatusOK, save("/api/config/save?password=secret", ""), "a non-browser client")
}

// A page on another origin must not be able to open the websocket (the rows
// of every log). The gorilla upgrader's default origin check refuses it; a
// non-browser client sends no Origin and still connects.
func TestWsRefusesAForeignOrigin(t *testing.T) {
	f := newHandlersFixture(t)
	server := httptest.NewServer(http.HandlerFunc(handleWs("", f.clients)))
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/"

	_, resp, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Origin": {"http://evil.example"}})
	require.Error(t, err, "a foreign origin must not be upgraded")
	if resp != nil {
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	}

	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	defer conn.Close()
	_, _, err = conn.ReadMessage()
	require.NoError(t, err)
}

func TestHostAllowed(t *testing.T) {
	cases := []struct {
		host string
		want bool
	}{
		{"localhost:8080", true},
		{"localhost", true},
		{"127.0.0.1:8080", true},
		{"[::1]:8080", true},
		{"10.0.0.5:8080", true},
		{"", true},
		{"evil.example:8080", false},
		{"evil.example", false},
		{"localHOST:1", true},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, hostAllowed(c.host), c.host)
	}

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://evil.example:8080/api/v1/meta", nil)
	hostCheck(next).ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code, "a DNS-rebinding Host is refused")

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "http://localhost:8080/api/v1/meta", nil)
	hostCheck(next).ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNoContent, rec.Code)
}

// A Logdy that is opened by name (http://logs.lan:8080) works once --cors-origin
// names it, whatever the port; every other name stays refused.
func TestHostAllowedByCORSOrigin(t *testing.T) {
	t.Cleanup(func() { setCORSOrigins(nil) })
	assert.False(t, hostAllowed("logs.lan:8080"), "a name is refused by default")

	setCORSOrigins([]string{"http://Logs.lan", "https://logdy.example:8443/"})
	for host, want := range map[string]bool{
		"logs.lan:8080":           true,
		"LOGS.lan":                true,
		"logdy.example":           true,
		"localhost:8080":          true,
		"evil.example:8080":       false,
		"logs.lan.evil.example":   false,
		"sub.logs.lan":            false,
		"logs.lan@evil.example:1": false,
	} {
		assert.Equal(t, want, hostAllowed(host), host)
	}

	// what is not an origin opens nothing — including an origin with no host
	// name, which would otherwise admit the empty Host
	setCORSOrigins([]string{"*", "logs.lan", "logs.lan:8080", "http://", "http://:8080"})
	for _, host := range []string{"logs.lan:8080", "logs.lan", "*", "evil.example", ":8080"} {
		assert.False(t, hostAllowed(host), host)
	}
	assert.False(t, corsHostNamed(""), "no host name was admitted")
}

func TestNormalizeOrigin(t *testing.T) {
	normalized, host, ok := normalizeOrigin("https://App.Example:8443/path")
	assert.True(t, ok)
	assert.Equal(t, "https://app.example:8443", normalized)
	assert.Equal(t, "app.example", host)

	normalized, host, ok = normalizeOrigin(" http://[::1]:8080/ ")
	assert.True(t, ok)
	assert.Equal(t, "http://[::1]:8080", normalized)
	assert.Equal(t, "::1", host)

	for _, bad := range []string{"", "*", "logs.lan", "logs.lan:8080", "http://", "http://:8080", "ftp://logs.lan"} {
		normalized, host, ok := normalizeOrigin(bad)
		assert.False(t, ok, bad)
		assert.Empty(t, normalized)
		assert.Empty(t, host)
	}
}

// A huge Breser expression is refused before it reaches the parser.
func TestReadApiRejectsAnOversizedQuery(t *testing.T) {
	reached := false
	h := readApiMiddleware(&Config{ServerIp: "127.0.0.1"}, func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})
	long := strings.Repeat("a", maxQueryLength+1)
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/api/v1/records?q="+long, nil))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.False(t, reached, "the handler must not run for an oversized query")

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/api/v1/records?q=a", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, reached)
}

// With --ui-pass set the read API requires the password even on loopback: a
// reverse proxy on the same host reaches Logdy over loopback, and the read API
// is the data. The loopback exception is for an instance with no secret at all.
func TestReadApiRequiresTheUiPasswordOnLoopback(t *testing.T) {
	reached := false
	h := readApiMiddleware(&Config{ServerIp: "127.0.0.1", UiPass: "secret"}, func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})

	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/api/v1/records", nil))
	assert.Equal(t, http.StatusForbidden, rec.Code, "no password on loopback")
	assert.False(t, reached)

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/api/v1/records?password=wrong", nil))
	assert.Equal(t, http.StatusForbidden, rec.Code, "a wrong password is refused, not ignored")

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/api/v1/records?password=secret", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, reached)

	reached = false
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/records", nil)
	req.Header.Set("Authorization", "Bearer secret")
	h(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code, "the bearer form needs no password in the URL")
	assert.True(t, reached)

	// no secret configured: loopback stays the trust boundary
	reached = false
	open := readApiMiddleware(&Config{ServerIp: "127.0.0.1"}, func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	})
	rec = httptest.NewRecorder()
	open(rec, httptest.NewRequest(http.MethodGet, "/api/v1/records", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, reached)
}
