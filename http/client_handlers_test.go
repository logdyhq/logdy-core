package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	. "github.com/logdyhq/logdy-core/models"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// handlersFixture is a clients registry plus the channel that feeds it.
type handlersFixture struct {
	t       *testing.T
	clients *ClientsStruct
	ch      chan Message
}

func newHandlersFixture(t *testing.T) *handlersFixture {
	t.Helper()

	ch := make(chan Message, 64)
	clients := NewClientsWithBuffer(ch, 1000, 0)

	return &handlersFixture{t: t, clients: clients, ch: ch}
}

func (f *handlersFixture) ingest(lines ...string) {
	for _, line := range lines {
		f.ch <- Message{Id: line, Content: line, Mtype: MessageTypeStdout, Ts: 1700000000000}
	}
	waitForTotal(f.t, f.clients, uint64(len(lines)))
}

func (f *handlersFixture) get(handler http.HandlerFunc, target string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	handler(recorder, req)

	return recorder
}

func (f *handlersFixture) post(handler http.HandlerFunc, target string, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	handler(recorder, req)

	return recorder
}

func TestHandleCheckPass(t *testing.T) {
	t.Run("no password configured", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleCheckPass("")(recorder, httptest.NewRequest(http.MethodGet, "/api/check-pass", nil))
		assert.Equal(t, http.StatusOK, recorder.Code)
	})

	t.Run("password required and missing", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleCheckPass("s3cret")(recorder, httptest.NewRequest(http.MethodGet, "/api/check-pass", nil))
		assert.Equal(t, http.StatusForbidden, recorder.Code)
	})

	t.Run("wrong password", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleCheckPass("s3cret")(recorder, httptest.NewRequest(http.MethodGet, "/api/check-pass?password=nope", nil))
		assert.Equal(t, http.StatusForbidden, recorder.Code)
	})

	t.Run("correct password", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleCheckPass("s3cret")(recorder, httptest.NewRequest(http.MethodGet, "/api/check-pass?password=s3cret", nil))
		assert.Equal(t, http.StatusOK, recorder.Code)
	})
}

func TestGetClientId(t *testing.T) {
	t.Run("from header", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("logdy-client-id", "abc123")

		id, err := getClientId(req)
		require.NoError(t, err)
		assert.Equal(t, "abc123", id)
	})

	t.Run("from query", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/?logdy-client-id=xyz", nil)

		id, err := getClientId(req)
		require.NoError(t, err)
		assert.Equal(t, "xyz", id)
	})

	t.Run("missing", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)

		_, err := getClientId(req)
		assert.Error(t, err)
	})
}

func TestGetClientOrErr(t *testing.T) {
	f := newHandlersFixture(t)

	t.Run("missing client id", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		cl := getClientOrErr(httptest.NewRequest(http.MethodGet, "/", nil), recorder, f.clients)

		assert.Nil(t, cl)
		assert.Equal(t, http.StatusBadRequest, recorder.Code)
	})

	t.Run("unknown client id", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("logdy-client-id", "nope")
		recorder := httptest.NewRecorder()

		cl := getClientOrErr(req, recorder, f.clients)
		assert.Nil(t, cl)
		assert.Equal(t, http.StatusBadRequest, recorder.Code)
	})

	t.Run("known client id", func(t *testing.T) {
		joined := f.clients.Join(0, true)
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("logdy-client-id", joined.id)

		cl := getClientOrErr(req, httptest.NewRecorder(), f.clients)
		require.NotNil(t, cl)
		assert.Equal(t, joined.id, cl.id)
	})
}

func TestHandleClientPeek(t *testing.T) {
	f := newHandlersFixture(t)
	client := f.clients.Join(0, true)
	f.ingest("first", "second")
	headers := map[string]string{"logdy-client-id": client.id}

	t.Run("returns the requested indexes", func(t *testing.T) {
		recorder := f.post(handleClientPeek(f.clients), "/api/client/peek-log", `{"idxs":[0,1,99]}`, headers)
		require.Equal(t, http.StatusOK, recorder.Code)

		var messages []Message
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &messages))
		require.Len(t, messages, 2)
		assert.Equal(t, "first", messages[0].Content)
		assert.Equal(t, "second", messages[1].Content)
	})

	t.Run("invalid body", func(t *testing.T) {
		recorder := f.post(handleClientPeek(f.clients), "/api/client/peek-log", `not json`, headers)
		assert.Equal(t, http.StatusBadRequest, recorder.Code)
	})
}

func TestHandleClientLoad(t *testing.T) {
	f := newHandlersFixture(t)
	client := f.clients.Join(0, true)
	f.ingest("a", "b", "c", "d")
	headers := map[string]string{"logdy-client-id": client.id}

	t.Run("loads a window", func(t *testing.T) {
		recorder := f.get(handleClientLoad(f.clients), "/api/client/load?start=2&count=2", headers)
		assert.Equal(t, http.StatusOK, recorder.Code)
	})

	for _, target := range []string{
		"/api/client/load?start=abc&count=2",
		"/api/client/load?start=1&count=abc",
	} {
		t.Run("rejects "+target, func(t *testing.T) {
			recorder := f.get(handleClientLoad(f.clients), target, headers)
			assert.Equal(t, http.StatusBadRequest, recorder.Code)
		})
	}
}

func TestHandleClientStatus(t *testing.T) {
	f := newHandlersFixture(t)
	client := f.clients.Join(0, false)
	headers := map[string]string{"logdy-client-id": client.id}

	t.Run("following", func(t *testing.T) {
		recorder := f.get(handleClientStatus(f.clients), "/api/client/set-status?status=following", headers)
		assert.Equal(t, http.StatusOK, recorder.Code)
	})

	t.Run("stopped", func(t *testing.T) {
		recorder := f.get(handleClientStatus(f.clients), "/api/client/set-status?status=stopped", headers)
		assert.Equal(t, http.StatusOK, recorder.Code)
	})

	t.Run("unknown status", func(t *testing.T) {
		recorder := f.get(handleClientStatus(f.clients), "/api/client/set-status?status=sideways", headers)
		assert.Equal(t, http.StatusBadRequest, recorder.Code)
	})
}

func TestHandleClientSettingsSave(t *testing.T) {
	dir := t.TempDir()
	previous, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(previous) })

	layout := `{"name":"saved","columns":[]}`

	recorder := httptest.NewRecorder()
	handleClientSettingsSave("")(recorder, httptest.NewRequest(http.MethodPost, "/api/config/save",
		strings.NewReader(fmt.Sprintf(`{"layout":%q}`, layout))))
	require.Equal(t, http.StatusOK, recorder.Code)

	written, err := os.ReadFile(filepath.Join(dir, LOGDY_CONFIG_ENV_FILE))
	require.NoError(t, err)
	assert.Equal(t, layout, string(written))

	var body map[string]string
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	assert.Contains(t, body["location"], LOGDY_CONFIG_ENV_FILE)

	t.Run("invalid body", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleClientSettingsSave("")(recorder, httptest.NewRequest(http.MethodPost, "/api/config/save", strings.NewReader("{")))
		assert.Equal(t, http.StatusBadRequest, recorder.Code)
	})
}

func TestHandleStatusReadsTheConfiguredFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "custom.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"name":"from-flag"}`), 0o644))

	config := &Config{UiTitle: "title", HttpPathPrefix: "/", ConfigFilePath: path}
	recorder := httptest.NewRecorder()
	handleStatus(config, newHandlersFixture(t).clients)(recorder, httptest.NewRequest(http.MethodGet, "/api/status", nil))

	require.Equal(t, http.StatusOK, recorder.Code)

	var init InitMessage
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &init))
	assert.JSONEq(t, `{"name":"from-flag"}`, init.ConfigStr)
	assert.Equal(t, "title", init.UiTitle)
	assert.Equal(t, "/", init.ApiPrefix)
}

func TestHandleStatusFallsBackToTheLocalFile(t *testing.T) {
	dir := t.TempDir()
	previous, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(previous) })

	require.NoError(t, os.WriteFile(LOGDY_CONFIG_ENV_FILE, []byte(`{"name":"local"}`), 0o644))

	recorder := httptest.NewRecorder()
	handleStatus(&Config{}, newHandlersFixture(t).clients)(recorder, httptest.NewRequest(http.MethodGet, "/api/status", nil))

	var init InitMessage
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &init))
	assert.JSONEq(t, `{"name":"local"}`, init.ConfigStr)
}

func TestHandleWsRejectsAWrongPassword(t *testing.T) {
	f := newHandlersFixture(t)
	server := httptest.NewServer(http.HandlerFunc(handleWs("s3cret", f.clients)))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	_, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)

	require.Error(t, err)
	if resp != nil {
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	}
}

// The whole browser protocol in one test: join, receive client_joined, get a
// bulk of messages and the status frame that follows it.
func TestHandleWsDeliversMessagesAndStatus(t *testing.T) {
	setBulkWindow(t, 5)

	f := newHandlersFixture(t)
	server := httptest.NewServer(http.HandlerFunc(handleWs("", f.clients)))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "?should_follow=true"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)
	defer conn.Close()

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))

	_, payload, err := conn.ReadMessage()
	require.NoError(t, err)

	var joined ClientJoined
	require.NoError(t, json.Unmarshal(payload, &joined))
	assert.Equal(t, MessageTypeClientJoined, joined.MessageType)
	assert.NotEmpty(t, joined.ClientId)

	f.ingest("hello from the ws test")

	_, payload, err = conn.ReadMessage()
	require.NoError(t, err)

	var bulk MessageBulk
	require.NoError(t, json.Unmarshal(payload, &bulk))
	assert.Equal(t, MessageTypeLogBulk, bulk.MessageType)
	require.NotEmpty(t, bulk.Messages)
	assert.Equal(t, "hello from the ws test", bulk.Messages[0].Content)
	assert.Equal(t, 1, bulk.Status.Count)

	_, payload, err = conn.ReadMessage()
	require.NoError(t, err)

	var status ClientMsgStatus
	require.NoError(t, json.Unmarshal(payload, &status))
	assert.Equal(t, MessageTypeClientMsgStatus, status.MessageType)
	assert.GreaterOrEqual(t, status.Client.LastDeliveredIdIdx, 0)
}

func TestHandleWsClosesTheClientOnDisconnect(t *testing.T) {
	setBulkWindow(t, 5)

	f := newHandlersFixture(t)
	server := httptest.NewServer(http.HandlerFunc(handleWs("", f.clients)))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err)

	_, _, err = conn.ReadMessage()
	require.NoError(t, err)

	require.NoError(t, conn.Close())

	// the handler notices on its next read tick
	require.Eventually(t, func() bool {
		f.clients.mu.Lock()
		defer f.clients.mu.Unlock()
		return len(f.clients.clients) == 0
	}, 5*time.Second, 20*time.Millisecond, "client was not removed after disconnect")
}

func TestPasswordProtectedEndpoints(t *testing.T) {
	f := newHandlersFixture(t)
	client := f.clients.Join(0, true)

	// handleWs is exercised above; check that the password gate is wired to the
	// same value the UI gets from /api/status
	config := &Config{UiPass: "pw", HttpPathPrefix: "/"}

	recorder := httptest.NewRecorder()
	handleStatus(config, f.clients)(recorder, httptest.NewRequest(http.MethodGet, "/api/status", nil))

	var init InitMessage
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &init))
	assert.True(t, init.AuthRequired)
	assert.NotEmpty(t, client.id)
}

func TestHandleStatusSendsTheModesDefaultLayout(t *testing.T) {
	dir := t.TempDir()
	previous, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(previous) })

	config := &Config{DefaultLayout: []byte(`{"name":"docker"}`)}

	recorder := httptest.NewRecorder()
	handleStatus(config, newHandlersFixture(t).clients)(recorder, httptest.NewRequest(http.MethodGet, "/api/status", nil))

	var init InitMessage
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &init))
	assert.JSONEq(t, `{"name":"docker"}`, init.ConfigStr,
		"a mode's layout is what the UI shows before the user saves one")
}

func TestHandleStatusPrefersTheUsersFileOverTheDefaultLayout(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "logdy.config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"name":"mine"}`), 0o644))

	config := &Config{ConfigFilePath: path, DefaultLayout: []byte(`{"name":"docker"}`)}

	recorder := httptest.NewRecorder()
	handleStatus(config, newHandlersFixture(t).clients)(recorder, httptest.NewRequest(http.MethodGet, "/api/status", nil))

	var init InitMessage
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &init))
	assert.JSONEq(t, `{"name":"mine"}`, init.ConfigStr)
}

// The layout carries column JavaScript and data-derived names, and the UI asks
// for the status before it knows whether a password is needed: the layout only
// goes to an authenticated caller (the UI refetches after login).
func TestHandleStatusHidesTheLayoutWithoutThePassword(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "custom.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"name":"from-flag"}`), 0o644))

	config := &Config{UiTitle: "title", HttpPathPrefix: "/", ConfigFilePath: path, UiPass: "secret"}
	f := newHandlersFixture(t)

	get := func(target string, header http.Header) InitMessage {
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		for k, v := range header {
			req.Header[k] = v
		}
		handleStatus(config, f.clients)(recorder, req)
		require.Equal(t, http.StatusOK, recorder.Code)
		var init InitMessage
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &init))
		return init
	}

	assert.Empty(t, get("/api/status", nil).ConfigStr, "no password")
	assert.Empty(t, get("/api/status?password=wrong", nil).ConfigStr, "wrong password")
	assert.JSONEq(t, `{"name":"from-flag"}`, get("/api/status?password=secret", nil).ConfigStr, "the password")
	assert.JSONEq(t, `{"name":"from-flag"}`, get("/api/status", http.Header{"Authorization": {"Bearer secret"}}).ConfigStr, "the bearer password")
	// the rest of the status is what the pre-login UI needs
	assert.Equal(t, "title", get("/api/status", nil).UiTitle)
}
