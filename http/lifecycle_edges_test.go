package http

import (
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
	"time"

	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A plain HTTP request to the websocket handler must fail the upgrade without
// taking the process down.
func TestWsRejectsANonWebsocketRequest(t *testing.T) {
	f := newHandlersFixture(t)

	recorder := httptest.NewRecorder()
	handleWs("", f.clients)(recorder, httptest.NewRequest(http.MethodGet, "/ws", nil))

	assert.NotEqual(t, http.StatusSwitchingProtocols, recorder.Code)
}

func TestRenderColumnsSurvivesABrokenRecord(t *testing.T) {
	f := newReadApiFixture(t, 10, 0)
	f.writeLayout(t, `(line: Message): CellHandler => ({ text: "x" })`)

	f.ch <- Message{Id: "bad", Content: "{broken", JsonContent: []byte("{broken"), IsJson: true}
	waitForTotal(t, f.clients, 1)

	recorder, body := f.records(t, "")
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Len(t, body.Items, 1)
	assert.Nil(t, body.Items[0].Columns, "a record that cannot be rendered is returned without columns")
	assert.Equal(t, "{broken", body.Items[0].Content, "the raw line survives even if it is not valid json")
	assert.Nil(t, body.Items[0].JSON, "an invalid json document is not emitted")
}

func TestDeliveryOfAnUnrenderableRecordKeepsTheMessage(t *testing.T) {
	setBulkWindow(t, 5)

	ch := make(chan Message, 8)
	clients := NewClients(ch, 100)
	clients.SetColumnsLoader(layoutLoader(t, `(line: Message): CellHandler => ({ text: "x" })`))

	client := clients.Join(0, true)
	ch <- Message{Id: "bad", Content: "{broken", JsonContent: []byte("{broken"), IsJson: true, Mtype: MessageTypeStdout}

	select {
	case batch := <-client.ch:
		require.Len(t, batch, 1)
		assert.Nil(t, batch[0].Columns)
		assert.Equal(t, "{broken", batch[0].Content)
	case <-time.After(2 * time.Second):
		t.Fatal("message was not delivered")
	}
}

func TestSignaturesQueryErrorIsAClientError(t *testing.T) {
	f := newReadApiFixture(t, 10, 0)
	f.ingestFailureModes(t, 1, 1, 1)

	recorder, _ := f.signatures(t, "q=data.level ==")
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestSignaturesWithACursor(t *testing.T) {
	f := newReadApiFixture(t, 10, 0)
	f.ingestFailureModes(t, 2, 2, 2)

	cursor := encodeCursor(f.clients.Generation(), 3)
	recorder, body := f.signatures(t, "cursor="+cursor)

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, uint64(3), body.Window.FromSeq-1, "the window starts after the cursor")
}

func TestEngineVersionIsCached(t *testing.T) {
	first := engineVersion()
	second := engineVersion()

	assert.Equal(t, first, second)
	assert.Contains(t, first, "breser")
}

// Closing the socket while the handler is writing is the write-error path: the
// client must be removed rather than the handler spinning on a dead connection.
func TestWsClosesTheClientWhenTheSocketDies(t *testing.T) {
	setBulkWindow(t, 5)

	f := newHandlersFixture(t)
	server := httptest.NewServer(http.HandlerFunc(handleWs("", f.clients)))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, err := websocketDial(wsURL)
	require.NoError(t, err)

	_, _, err = readWsMessage(conn)
	require.NoError(t, err)

	// kill the connection, then push a message: the handler's next write fails
	require.NoError(t, conn.Close())
	f.ingest("after the client died")

	require.Eventually(t, func() bool {
		f.clients.mu.Lock()
		defer f.clients.mu.Unlock()
		return len(f.clients.clients) == 0
	}, 5*time.Second, 20*time.Millisecond)
}

func TestEngineVersionFallsBackWithoutBuildInfo(t *testing.T) {
	previousRead := readBuildInfo
	previousOnce := engineVersionOnce
	previousText := engineVersionText
	t.Cleanup(func() {
		readBuildInfo = previousRead
		engineVersionOnce = previousOnce
		engineVersionText = previousText
	})

	engineVersionOnce = sync.Once{}
	engineVersionText = ""
	readBuildInfo = func() (*debug.BuildInfo, bool) { return nil, false }
	assert.Equal(t, "breser", engineVersion())

	engineVersionOnce = sync.Once{}
	engineVersionText = ""
	readBuildInfo = func() (*debug.BuildInfo, bool) { return &debug.BuildInfo{}, true }
	assert.Equal(t, "breser", engineVersion())
}

// A middleware that fails on a record must not drop it from the stream.
func TestDeliveryKeepsMessagesWhenAMiddlewareFails(t *testing.T) {
	setBulkWindow(t, 5)

	loader := writeLayoutLoader(t, map[string]any{
		"name": "broken",
		"settings": map[string]any{
			"middlewares": []map[string]any{
				{"id": "m", "name": "M", "handlerTsCode": `(line: Message): Message => { return line }`},
			},
		},
	})

	ch := make(chan Message, 8)
	clients := NewClients(ch, 100)
	clients.SetColumnsLoader(loader)

	client := clients.Join(0, true)
	ch <- Message{Id: "bad", Content: "{broken", JsonContent: []byte("{broken"), IsJson: true, Mtype: MessageTypeStdout}

	select {
	case batch := <-client.ch:
		require.Len(t, batch, 1)
		assert.Equal(t, "{broken", batch[0].Content)
	case <-time.After(2 * time.Second):
		t.Fatal("message was not delivered")
	}
}
