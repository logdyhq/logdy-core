package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	. "github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A row consumer that negotiates permessage-deflate receives the same rows:
// the server negotiates the extension the client asks for.
func TestRowClientWithPerMessageDeflate(t *testing.T) {
	setBulkWindow(t, 5)
	f := newHandlersFixture(t)

	server := httptest.NewServer(http.HandlerFunc(handleWs("", f.clients)))
	defer server.Close()

	dialer := websocket.Dialer{EnableCompression: true}
	conn, resp, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/?should_follow=true", nil)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	require.Contains(t, resp.Header.Get("Sec-WebSocket-Extensions"), "permessage-deflate",
		"the extension was negotiated")

	_, payload, err := conn.ReadMessage()
	require.NoError(t, err)
	var joined ClientJoined
	require.NoError(t, json.Unmarshal(payload, &joined))
	require.Equal(t, MessageTypeClientJoined, joined.MessageType)

	f.ingest("compressed row")

	for {
		_, payload, err = conn.ReadMessage()
		require.NoError(t, err)
		var probe struct {
			MessageType string `json:"message_type"`
		}
		require.NoError(t, json.Unmarshal(payload, &probe))
		if probe.MessageType != MessageTypeLogBulk {
			continue
		}
		var bulk MessageBulk
		require.NoError(t, json.Unmarshal(payload, &bulk))
		require.Len(t, bulk.Messages, 1)
		assert.Equal(t, "compressed row", bulk.Messages[0].Content)
		return
	}
}
