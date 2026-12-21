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
