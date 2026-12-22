package http

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWeighRow(t *testing.T) {
	plain := weighRow(Message{Content: "abc", JsonContent: []byte(`"abc"`)}.Row())
	withOriginRow := Message{Content: "abc", JsonContent: []byte(`"abc"`)}.Row()
	withOriginRow.OriginID = 1 // origins ride an id; the overhead is billed on it
	withOrigin := weighRow(withOriginRow)

	assert.Equal(t, plain+ORIGIN_OVERHEAD_BYTES, withOrigin)
	assert.Equal(t, int64(3+5)+RECORD_OVERHEAD_BYTES, plain)
}

func TestClientRegistryEdgeCases(t *testing.T) {
	clients := NewClientsWithBuffer(make(chan Message, 1), 10, 0)

	assert.Empty(t, clients.deliveryTargets())

	// unknown ids are ignored rather than panicking
	clients.Close("nope")
	clients.PauseFollowing("nope")
	clients.ResumeFollowing("nope", true)
	clients.Load("nope", 1, 1, true)

	assert.Equal(t, ClientStats{}, clients.ClientStats("nope"))

	client := clients.Join(0, false)
	clients.Close(client.id)
	clients.Close(client.id) // closing twice must be safe

	clients.mu.Lock()
	connected := clients.currentlyConnected
	clients.mu.Unlock()
	assert.Equal(t, 0, connected)
}

func TestStatusWithAnAvailableUpdate(t *testing.T) {
	config := &Config{HttpPathPrefix: "/", MaxMessageCount: 0, BufferBytes: 0}
	recorder := httptest.NewRecorder()
	handleStatus(config, newHandlersFixture(t).clients)(recorder, httptest.NewRequest(http.MethodGet, "/api/status", nil))

	require.Equal(t, http.StatusOK, recorder.Code)

	var init InitMessage
	require.NoError(t, jsonUnmarshal(recorder.Body.Bytes(), &init))
	assert.False(t, init.AuthRequired)
}

func TestSettingsSaveReportsWriteFailures(t *testing.T) {
	dir := t.TempDir()
	previous, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() {
		_ = os.Chmod(dir, 0o755)
		_ = os.Chdir(previous)
	})

	require.NoError(t, os.Chmod(dir, 0o500))

	recorder := httptest.NewRecorder()
	handleClientSettingsSave("")(recorder, httptest.NewRequest(http.MethodPost, "/api/config/save",
		stringsReader(`{"layout":"{}"}`)))

	assert.Equal(t, http.StatusInternalServerError, recorder.Code)
}

func TestClientLoadWithoutAClient(t *testing.T) {
	f := newHandlersFixture(t)

	recorder := f.get(handleClientLoad(f.clients), "/api/client/load?start=1&count=2", nil)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestClientPeekWithoutAClient(t *testing.T) {
	f := newHandlersFixture(t)

	recorder := f.post(handleClientPeek(f.clients), "/api/client/peek-log", `{"idxs":[0]}`, nil)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestClientStatusWithoutAClient(t *testing.T) {
	f := newHandlersFixture(t)

	recorder := f.get(handleClientStatus(f.clients), "/api/client/set-status?status=following", nil)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

// A client that joins without following gets status frames from the dedicated
// goroutine, which is a different path than the bulk delivery one.
func TestWsSendsStatusToAStoppedClient(t *testing.T) {
	f := newHandlersFixture(t)
	server := httptest.NewServer(http.HandlerFunc(handleWs("", f.clients)))
	defer server.Close()

	wsURL := "ws" + stringsTrimPrefix(server.URL, "http")
	conn, _, err := websocketDial(wsURL)
	require.NoError(t, err)
	defer conn.Close()

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))

	_, payload, err := readWsMessage(conn)
	require.NoError(t, err)
	assert.Contains(t, string(payload), MessageTypeClientJoined)

	_, payload, err = readWsMessage(conn)
	require.NoError(t, err)
	assert.Contains(t, string(payload), MessageTypeClientMsgStatus)
}

func TestMetaWithDefaultLimits(t *testing.T) {
	f := newReadApiFixture(t, 0, 0)
	f.config.MaxMessageCount = 0
	f.config.BufferBytes = 0

	recorder, body := f.meta(t)
	require.Equal(t, http.StatusOK, recorder.Code)

	assert.Equal(t, int64(1_000_000), body.RecordsLimit)
	assert.Equal(t, int64(DEFAULT_BUFFER_BYTES), body.BytesLimit)
}
