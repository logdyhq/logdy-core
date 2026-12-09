package http

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInitChannelIsIdempotent(t *testing.T) {
	previous := Ch
	t.Cleanup(func() { Ch = previous })

	Ch = nil
	InitChannel()
	first := Ch
	require.NotNil(t, first)

	InitChannel()
	assert.Equal(t, first, Ch)
}

func TestInitializeClients(t *testing.T) {
	previousClients := Clients
	previousCh := Ch
	t.Cleanup(func() {
		Clients = previousClients
		Ch = previousCh
	})

	Clients = nil
	Ch = make(chan Message, 8)

	clients := InitializeClients(Config{MaxMessageCount: 10, BufferBytes: 1024})
	require.NotNil(t, clients)

	// a second call must return the existing instance, not start another loop
	assert.Same(t, clients, InitializeClients(Config{MaxMessageCount: 10}))

	// an invalid rotation size is a configuration error and panics
	assert.Panics(t, func() {
		Clients = nil
		InitializeClients(Config{AppendToFileRotateMaxSize: "not-a-size"})
	})
}

func TestStartWebserver(t *testing.T) {
	previous := listenAndServe
	t.Cleanup(func() { listenAndServe = previous })

	var address string
	listenAndServe = func(addr string, handler http.Handler) error {
		address = addr
		return nil
	}

	StartWebserver(&Config{ServerIp: "127.0.0.1", ServerPort: "8099", HttpPathPrefix: "/"})
	assert.Equal(t, "127.0.0.1:8099", address)

	listenAndServe = func(string, http.Handler) error { return errors.New("bind failed") }
	assert.Panics(t, func() {
		StartWebserver(&Config{ServerIp: "127.0.0.1", ServerPort: "1"})
	})
}

func TestHandleLogValidation(t *testing.T) {
	ch := make(chan Message, 8)
	handler := handleLog(ch)

	t.Run("only POST", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handler(recorder, httptest.NewRequest(http.MethodGet, "/api/log", nil))
		assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
	})

	t.Run("broken body", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handler(recorder, httptest.NewRequest(http.MethodPost, "/api/log", strings.NewReader("{")))
		assert.Equal(t, http.StatusInternalServerError, recorder.Code)
	})

	t.Run("accepts a batch", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		body := `{"source":"agent","logs":[{"ts":"2026-12-09T10:00:00Z","log":"first"},{"ts":1700000000000,"log":{"a":1}}]}`
		handler(recorder, httptest.NewRequest(http.MethodPost, "/api/log", strings.NewReader(body)))
		assert.Equal(t, http.StatusAccepted, recorder.Code)

		first := <-ch
		// the log field keeps the raw JSON value, so a string arrives quoted
		assert.Equal(t, `"first"`, first.Content)
		require.NotNil(t, first.Origin)
		assert.Equal(t, "agent", first.Origin.ApiSource)

		second := <-ch
		assert.JSONEq(t, `{"a":1}`, second.Content)
		assert.True(t, second.IsJson)
	})
}
