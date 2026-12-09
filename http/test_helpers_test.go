package http

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/gorilla/websocket"
)

// Small indirections keep the edge-case tests readable without importing the
// same packages in every file.

func jsonUnmarshal(body []byte, target any) error { return json.Unmarshal(body, target) }

func stringsReader(body string) io.Reader { return strings.NewReader(body) }

func stringsTrimPrefix(s, prefix string) string { return strings.TrimPrefix(s, prefix) }

func websocketDial(url string) (*websocket.Conn, *http.Response, error) {
	return websocket.DefaultDialer.Dial(url, nil)
}

func readWsMessage(conn *websocket.Conn) (int, []byte, error) {
	return conn.ReadMessage()
}
