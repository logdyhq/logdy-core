package logdy

import (
	"net/http"
	"testing"
	"time"

	logdyhttp "github.com/logdyhq/logdy-core/http"
	"github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newTestLogdy starts an instance without a web server (empty port) so it can be
// used in tests without binding anything.
// resetGlobals drops the package level singletons the http package keeps.
// InitializeClients and InitChannel reuse them when they are set, so without a
// reset the buffer of one test (or of one -count repeat) leaks into the next and
// exact message counts fail.
func resetGlobals() {
	logdyhttp.Clients = nil
	logdyhttp.Ch = nil
}

func newTestLogdy(t *testing.T) Logdy {
	t.Helper()

	resetGlobals()
	t.Cleanup(resetGlobals)

	instance := InitializeLogdy(Config{
		ServerPort: "",
		ServerIp:   "",
		LogLevel:   LOG_LEVEL_SILENT,
	}, http.NewServeMux())

	require.NotNil(t, instance)

	return instance
}

func TestInitializeLogdyReturnsAUsableInstance(t *testing.T) {
	instance := newTestLogdy(t)

	require.NotNil(t, instance.Config())
	assert.Equal(t, LOG_LEVEL_SILENT, instance.Config().LogLevel)
}

func TestInitializeLogdyRegistersTheUiRoutes(t *testing.T) {
	resetGlobals()
	t.Cleanup(resetGlobals)

	mux := http.NewServeMux()

	InitializeLogdy(Config{LogLevel: LOG_LEVEL_SILENT}, mux)

	// /api/status is registered by HandleHttp; a request must not 404.
	recorder := &responseRecorder{}
	req, err := http.NewRequest(http.MethodGet, "/api/status", nil)
	require.NoError(t, err)
	mux.ServeHTTP(recorder, req)

	assert.NotEqual(t, http.StatusNotFound, recorder.status)
}

type responseRecorder struct {
	status int
	header http.Header
	body   []byte
}

func (r *responseRecorder) Header() http.Header {
	if r.header == nil {
		r.header = http.Header{}
	}
	return r.header
}

func (r *responseRecorder) Write(body []byte) (int, error) {
	r.body = append(r.body, body...)
	return len(body), nil
}

func (r *responseRecorder) WriteHeader(status int) { r.status = status }

func TestLogAndLogStringProduceMessages(t *testing.T) {
	instance := newTestLogdy(t)

	require.NoError(t, instance.LogString("plain line"))
	require.NoError(t, instance.Log(Fields{"level": "info", "msg": "structured"}))

	// SnapshotTail keeps the messages, so collect again from scratch on every
	// pass: appending would count the same message once per iteration.
	deadline := time.Now().Add(2 * time.Second)
	var contents []string
	for time.Now().Before(deadline) {
		contents = contents[:0]
		for _, msg := range bufferedMessages() {
			contents = append(contents, msg.Content)
		}

		if len(contents) >= 2 {
			break
		}

		time.Sleep(5 * time.Millisecond)
	}

	require.Len(t, contents, 2)
	assert.Contains(t, contents, "plain line")
	assert.Contains(t, contents[0]+contents[1], "structured")
}

// bufferedMessages returns what the shared clients buffer currently holds. It
// does not remove anything despite the old name this helper had.
func bufferedMessages() []models.Message {
	if logdyhttp.Clients == nil {
		return nil
	}

	return logdyhttp.Clients.SnapshotTail(100)
}

func TestTranslateToConfig(t *testing.T) {
	config := translateToConfig(&Config{
		AnalyticsEnabled: true,
		UiPass:           "pass",
		ConfigFilePath:   "/tmp/config.json",
		BulkWindowMs:     10,
		HttpPathPrefix:   "/logdy",
		ServerPort:       "8080",
		ServerIp:         "127.0.0.1",
		MaxMessageCount:  42,
		BufferBytes:      1024,
		ApiKey:           "key",
	})

	assert.True(t, config.AnalyticsDisabled)
	assert.Equal(t, "pass", config.UiPass)
	assert.Equal(t, "/tmp/config.json", config.ConfigFilePath)
	assert.Equal(t, int64(10), config.BulkWindowMs)
	assert.Equal(t, "/logdy", config.HttpPathPrefix)
	assert.Equal(t, "8080", config.ServerPort)
	assert.Equal(t, "127.0.0.1", config.ServerIp)
	assert.Equal(t, int64(42), config.MaxMessageCount)
	assert.Equal(t, int64(1024), config.BufferBytes)
	assert.Equal(t, "key", config.ApiKey)
}

func TestInitializeLogdyHonoursTheLogLevels(t *testing.T) {
	for _, level := range []LOG_LEVEL{LOG_LEVEL_NORMAL, LOG_LEVEL_VERBOSE} {
		InitializeLogdy(Config{
			ServerPort: "",
			ServerIp:   "",
			LogLevel:   level,
			LogInterceptor: func(entry *LogEntry) {
				_ = entry.Message
			},
		}, http.NewServeMux())
	}

	// the interceptor path is exercised above; a fresh silent instance keeps the
	// rest of the suite quiet
	InitializeLogdy(Config{LogLevel: LOG_LEVEL_SILENT}, http.NewServeMux())
}

func TestLogReturnsMarshallingErrors(t *testing.T) {
	instance := newTestLogdy(t)

	// a channel value cannot be marshalled to JSON
	err := instance.Log(Fields{"bad": make(chan int)})
	assert.Error(t, err)
}
