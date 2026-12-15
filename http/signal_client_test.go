package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A signal client buffers no rows: the flush sends one NewData frame carrying
// the newest seq and how many records it stands for.
func TestSignalClientSendsFramesNotRows(t *testing.T) {
	setBulkWindow(t, 5)
	f := newHandlersFixture(t)

	server := httptest.NewServer(http.HandlerFunc(handleWs("", f.clients)))
	defer server.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/?signal=1", nil)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))

	_, payload, err := conn.ReadMessage()
	require.NoError(t, err)
	var joined models.ClientJoined
	require.NoError(t, json.Unmarshal(payload, &joined))
	require.Equal(t, models.MessageTypeClientJoined, joined.MessageType)

	f.ingest("first", "second", "third")

	_, payload, err = conn.ReadMessage()
	require.NoError(t, err)
	var frame models.NewDataMessage
	require.NoError(t, json.Unmarshal(payload, &frame))
	assert.Equal(t, models.MessageTypeNewData, frame.MessageType)
	assert.EqualValues(t, 3, frame.Count, "the frame stands for the three records")
	assert.NotZero(t, frame.Seq, "the newest seq travelled")

	// the signal client holds no rows: only a following row client would
	f.clients.mu.Lock()
	cl := f.clients.clients[joined.ClientId]
	f.clients.mu.Unlock()
	require.NotNil(t, cl)
	require.True(t, cl.signal)
	cl.bufferOpMu.Lock()
	assert.Empty(t, cl.buffer, "a signal client stores no rows")
	cl.bufferOpMu.Unlock()
	assert.EqualValues(t, 3, cl.pendingCount.Load()+frame.Count, "the records accounted once")
}

// A row consumer still gets the rows: the signal mode is opt-in.
func TestRowClientStillGetsTheRows(t *testing.T) {
	setBulkWindow(t, 5)
	f := newHandlersFixture(t)

	server := httptest.NewServer(http.HandlerFunc(handleWs("", f.clients)))
	defer server.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/?should_follow=true", nil)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))

	_, payload, err := conn.ReadMessage()
	require.NoError(t, err)
	var joined models.ClientJoined
	require.NoError(t, json.Unmarshal(payload, &joined))

	// a JSON line whose payload is the content: the wire carries the payload
	// once (the equal json_content is dropped by Dedup, the content stays)
	jsonLine := `{"level":"info","msg":"hello"}`
	f.ch <- models.Message{Content: jsonLine, JsonContent: []byte(jsonLine), IsJson: true, Mtype: models.MessageTypeStdout, Ts: 1700000000000}
	waitForTotal(t, f.clients, 1)

	_, payload, err = conn.ReadMessage()
	require.NoError(t, err)
	var bulk models.MessageBulk
	require.NoError(t, json.Unmarshal(payload, &bulk))
	assert.Equal(t, models.MessageTypeLogBulk, bulk.MessageType)
	require.Len(t, bulk.Messages, 1)
	assert.Equal(t, jsonLine, bulk.Messages[0].Content)
	assert.Equal(t, "null", string(bulk.Messages[0].JsonContent), "the payload is not sent twice: the wire carries json_content null")
	assert.NotContains(t, string(payload), "json_content\":{\"level\"")
}

// Signals coalesce: a flush that finds a frame already waiting leaves the
// counts pending; the next flush reports the newer seq and the full count.
func TestSignalClientCoalescesFrames(t *testing.T) {
	setBulkWindow(t, 10)
	cl := NewClient()
	defer cl.close()
	cl.signal = true
	cl.signalCh = make(chan models.NewDataMessage, 1)
	cl.setCursor(CURSOR_FOLLOWING)

	cl.noteSignal(models.Message{Seq: 1})
	cl.noteSignal(models.Message{Seq: 2})
	cl.flushSignal()
	require.Len(t, cl.signalCh, 1, "one frame queued")

	// a frame is waiting while more records arrive: the flush cannot queue a
	// second one, so the counts stay pending and coalesce into the next frame
	cl.noteSignal(models.Message{Seq: 3})
	cl.flushSignal()
	cl.noteSignal(models.Message{Seq: 4})
	cl.flushSignal()
	require.Len(t, cl.signalCh, 1, "no second frame while one waits")
	require.EqualValues(t, 2, cl.pendingCount.Load(), "the records since the queued frame stay pending")

	first := <-cl.signalCh
	require.EqualValues(t, 2, first.Count)
	require.EqualValues(t, 2, first.Seq)

	cl.flushSignal()
	second := <-cl.signalCh
	assert.EqualValues(t, 4, second.Seq)
	assert.EqualValues(t, 2, second.Count, "the coalesced records travel in the next frame once")
}

// A follower that stops draining its socket loses the live rows instead of
// holding the ingest: the queue is a handful of batches and the ingest runs on.
func TestLaggingFollowerDropsRowsAndNeverStallsTheIngest(t *testing.T) {
	setBulkWindow(t, 5)
	f := newHandlersFixture(t)

	// a row client whose writer never reads
	cl := f.clients.Join(0, true)
	require.NotNil(t, cl)
	// and a signal client that reads, so the funnel has someone following
	sig := f.clients.JoinWith(0, true, true)

	const total = 50000
	for i := 0; i < total; i++ {
		f.ch <- models.Message{Content: "x", Mtype: models.MessageTypeStdout, Ts: 1700000000000}
	}
	// the ingest must process every record even though the row client's
	// socket is stalled
	waitForTotal(t, f.clients, uint64(total))

	require.Eventually(t, func() bool { return cl.droppedRows.Load() > 0 },
		2*time.Second, 10*time.Millisecond, "the stalled follower drops rows")
	assert.LessOrEqual(t, len(cl.ch), CLIENT_BATCH_QUEUE, "the queue is a handful of batches, not 2500")
	_ = sig
}
