package docker

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testClient starts a fake daemon and returns a client pointed at it.
func testClient(t *testing.T, handler http.Handler) *Client {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	host, err := ParseHost("tcp://" + server.Listener.Addr().String())
	require.NoError(t, err)

	client, err := NewClient(host)
	require.NoError(t, err)
	t.Cleanup(client.CloseIdleConnections)

	return client
}

// jsonHandler answers every request with body and records the last request.
func jsonHandler(t *testing.T, status int, body string, request **http.Request) http.Handler {
	t.Helper()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*request = r
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
}

func TestNewClientRejectsUnusableHosts(t *testing.T) {
	t.Run("unparseable host", func(t *testing.T) {
		_, err := NewClient(Host{Raw: "ssh://host", err: errors.New("ssh is not supported")})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ssh is not supported")
	})

	t.Run("tls daemon", func(t *testing.T) {
		t.Setenv(TLSVerifyEnv, "1")

		host, err := ParseHost("tcp://127.0.0.1:2375")
		require.NoError(t, err)

		_, err = NewClient(host)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "TLS")
	})

	t.Run("tls disabled explicitly", func(t *testing.T) {
		t.Setenv(TLSVerifyEnv, "0")

		host, err := ParseHost("tcp://127.0.0.1:2375")
		require.NoError(t, err)

		client, err := NewClient(host)
		require.NoError(t, err)
		assert.Equal(t, "tcp", client.Host().Network)
	})
}

// TestUnixSocketTransport proves the unix:// path works against a real socket:
// the URL host is a placeholder and only the dialer knows the path.
func TestUnixSocketTransport(t *testing.T) {
	socketPath := filepath.Join(t.TempDir(), "docker.sock")

	listener, err := net.Listen("unix", socketPath)
	require.NoError(t, err)

	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/_ping", r.URL.Path)
		_, _ = w.Write([]byte("OK"))
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		_ = server.Close()
		_ = os.Remove(socketPath)
	})

	host, err := ParseHost("unix://" + socketPath)
	require.NoError(t, err)

	client, err := NewClient(host)
	require.NoError(t, err)

	require.NoError(t, client.Ping(context.Background()))
}

func TestPing(t *testing.T) {
	t.Run("reachable daemon", func(t *testing.T) {
		client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/_ping", r.URL.Path)
			assert.Equal(t, "logdy", r.Header.Get("User-Agent"))
			_, _ = w.Write([]byte("OK"))
		}))

		require.NoError(t, client.Ping(context.Background()))
	})

	t.Run("unreachable daemon", func(t *testing.T) {
		server := httptest.NewServer(http.NotFoundHandler())
		host, err := ParseHost("tcp://" + server.Listener.Addr().String())
		require.NoError(t, err)

		client, err := NewClient(host)
		require.NoError(t, err)

		server.Close()

		err = client.Ping(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot connect to the docker daemon at")
	})
}

func TestListContainers(t *testing.T) {
	body := `[
		{"Id":"2","Names":["/zeta"],"Image":"img","State":"exited","Status":"Exited (0) 2 days ago","Created":2},
		{"Id":"1","Names":["/alpha"],"Image":"img2","State":"running","Status":"Up 6 days","Created":1}
	]`

	t.Run("all containers are requested and ordered for a picker", func(t *testing.T) {
		var request *http.Request
		client := testClient(t, jsonHandler(t, http.StatusOK, body, &request))

		containers, err := client.ListContainers(context.Background(), true)
		require.NoError(t, err)

		assert.Equal(t, "1", request.URL.Query().Get("all"))
		require.Len(t, containers, 2)

		// running first, then by name
		assert.Equal(t, "alpha", containers[0].Name)
		assert.True(t, containers[0].Running())
		assert.Equal(t, "zeta", containers[1].Name)
		assert.False(t, containers[1].Running())
		assert.Equal(t, "Exited (0) 2 days ago", containers[1].Status)
	})

	t.Run("running containers only", func(t *testing.T) {
		var request *http.Request
		client := testClient(t, jsonHandler(t, http.StatusOK, `[]`, &request))

		containers, err := client.ListContainers(context.Background(), false)
		require.NoError(t, err)

		assert.Empty(t, containers)
		assert.False(t, request.URL.Query().Has("all"))
	})

	t.Run("a container without a name does not panic", func(t *testing.T) {
		client := testClient(t, jsonHandler(t, http.StatusOK, `[{"Id":"1","State":"running"}]`, new(*http.Request)))

		containers, err := client.ListContainers(context.Background(), true)
		require.NoError(t, err)
		require.Len(t, containers, 1)
		assert.Equal(t, "", containers[0].Name)
	})

	t.Run("daemon error is passed through", func(t *testing.T) {
		client := testClient(t, jsonHandler(t, http.StatusInternalServerError, `{"message":"daemon is asleep"}`, new(*http.Request)))

		_, err := client.ListContainers(context.Background(), true)
		require.Error(t, err)

		var apiErr *APIError
		require.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode)
		assert.Equal(t, "daemon is asleep", err.Error())
	})

	t.Run("broken json is reported", func(t *testing.T) {
		client := testClient(t, jsonHandler(t, http.StatusOK, `not json`, new(*http.Request)))

		_, err := client.ListContainers(context.Background(), true)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "could not decode the docker container list")
	})
}

func TestInspect(t *testing.T) {
	t.Run("resolves name, image and tty", func(t *testing.T) {
		var request *http.Request
		client := testClient(t, jsonHandler(t, http.StatusOK,
			`{"Id":"abc","Name":"/api","State":{"Status":"running","Running":true},"Config":{"Image":"my/api","Tty":true}}`,
			&request))

		detail, err := client.Inspect(context.Background(), "api")
		require.NoError(t, err)

		assert.Equal(t, "/containers/api/json", request.URL.Path)
		assert.Equal(t, "abc", detail.ID)
		assert.Equal(t, "api", detail.Name)
		assert.Equal(t, "my/api", detail.Image)
		assert.Equal(t, "running", detail.State)
		assert.True(t, detail.Running)
		assert.True(t, detail.TTY)
	})

	t.Run("the ref is escaped", func(t *testing.T) {
		var request *http.Request
		client := testClient(t, jsonHandler(t, http.StatusOK, `{}`, &request))

		_, err := client.Inspect(context.Background(), "my container")
		require.NoError(t, err)
		assert.Equal(t, "/containers/my%20container/json", request.URL.EscapedPath())
	})

	t.Run("broken json is reported", func(t *testing.T) {
		client := testClient(t, jsonHandler(t, http.StatusOK, `{`, new(*http.Request)))

		_, err := client.Inspect(context.Background(), "api")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "could not decode the docker container details")
	})
}

func TestLogs(t *testing.T) {
	t.Run("options become the docker query string", func(t *testing.T) {
		var request *http.Request
		client := testClient(t, jsonHandler(t, http.StatusOK, "", &request))

		body, err := client.Logs(context.Background(), "api", LogOptions{
			Tail:       AllLogs,
			Since:      "10m",
			Until:      "2026-12-09T20:00:00Z",
			Follow:     true,
			Timestamps: true,
		})
		require.NoError(t, err)
		body.Close()

		query := request.URL.Query()
		assert.Equal(t, "/containers/api/logs", request.URL.Path)
		assert.Equal(t, "all", query.Get("tail"))
		// the daemon has no idea what "10m" means: the duration becomes the Unix
		// timestamp that is all it parses
		since, err := strconv.ParseInt(query.Get("since"), 10, 64)
		require.NoError(t, err)
		assert.InDelta(t, time.Now().Add(-10*time.Minute).Unix(), since, 60)
		until, err := strconv.ParseInt(query.Get("until"), 10, 64)
		require.NoError(t, err)
		assert.Equal(t, time.Date(2026, 12, 9, 20, 0, 0, 0, time.UTC).Unix(), until)
		assert.Equal(t, "1", query.Get("follow"))
		assert.Equal(t, "1", query.Get("timestamps"))
		// both streams are read unless the caller says otherwise
		assert.Equal(t, "1", query.Get("stdout"))
		assert.Equal(t, "1", query.Get("stderr"))
	})

	t.Run("a tail count is passed as a number", func(t *testing.T) {
		var request *http.Request
		client := testClient(t, jsonHandler(t, http.StatusOK, "", &request))

		body, err := client.Logs(context.Background(), "api", LogOptions{Tail: 25, Stderr: true})
		require.NoError(t, err)
		body.Close()

		assert.Equal(t, "25", request.URL.Query().Get("tail"))
		assert.Equal(t, "1", request.URL.Query().Get("stderr"))
		assert.False(t, request.URL.Query().Has("stdout"))
	})

	t.Run("missing container reports docker's message", func(t *testing.T) {
		client := testClient(t, jsonHandler(t, http.StatusNotFound, `{"message":"No such container: api"}`, new(*http.Request)))

		_, err := client.Logs(context.Background(), "api", LogOptions{Tail: 10})
		require.Error(t, err)
		assert.Equal(t, "No such container: api", err.Error())
	})
}

func TestDockerErrorMessage(t *testing.T) {
	t.Run("json message", func(t *testing.T) {
		assert.Equal(t, "boom", dockerErrorMessage(strings.NewReader(`{"message":"boom"}`)))
	})

	t.Run("plain text", func(t *testing.T) {
		assert.Equal(t, "plain failure", dockerErrorMessage(strings.NewReader("plain failure")))
	})

	t.Run("json without a message field", func(t *testing.T) {
		assert.Equal(t, `{"detail":"none"}`, dockerErrorMessage(strings.NewReader(`{"detail":"none"}`)))
	})

	t.Run("empty body", func(t *testing.T) {
		assert.Equal(t, "", dockerErrorMessage(strings.NewReader("")))
	})
}

func TestAPIErrorWithoutMessage(t *testing.T) {
	err := &APIError{StatusCode: http.StatusTeapot}
	assert.Equal(t, "docker daemon answered HTTP 418", err.Error())
}

func TestLogOptionsQueryDefaults(t *testing.T) {
	query := LogOptions{Tail: 0}.query()

	assert.Equal(t, "0", query.Get("tail"))
	assert.False(t, query.Has("follow"))
	assert.False(t, query.Has("timestamps"))
	assert.False(t, query.Has("since"))
	assert.False(t, query.Has("until"))
	assert.False(t, query.Has("stdout"))
	assert.False(t, query.Has("stderr"))
}

func TestContainerJSONShape(t *testing.T) {
	// the UI reads these field names, so a rename would be a silent break
	raw, err := json.Marshal(Container{ID: "1", Name: "api", Image: "img", State: "running", Status: "Up", Created: 5})
	require.NoError(t, err)

	assert.JSONEq(t, `{"id":"1","name":"api","image":"img","state":"running","status":"Up","created":5}`, string(raw))
}

func TestRelativeSinceTurnsDurationsIntoUnixSeconds(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		in   string
		want time.Time
	}{
		{"30m", now.Add(-30 * time.Minute)},
		{"2h", now.Add(-2 * time.Hour)},
		{"7d", now.Add(-7 * 24 * time.Hour)},
		{"1d12h", now.Add(-36 * time.Hour)},
	}

	for _, tc := range cases {
		// Docker parses `since` as an integer: it only takes Unix seconds
		got, err := strconv.ParseInt(relativeSince(tc.in, now), 10, 64)
		require.NoError(t, err, "duration %q", tc.in)
		assert.Equal(t, tc.want.Unix(), got, "duration %q", tc.in)
	}
}

func TestRelativeSinceTurnsTimestampsIntoUnixSeconds(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	moment := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)

	for _, value := range []string{
		"2026-12-10T10:00:00Z",
		"2026-12-10T10:00:00.000Z",
	} {
		assert.Equal(t, strconv.FormatInt(moment.Unix(), 10), relativeSince(value, now), "value %q", value)
	}
}

func TestRelativeSincePassesThroughWhatDockerUnderstands(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	// a number is already what the daemon wants, and a typo has to reach Docker so
	// its own message explains it
	for _, value := range []string{
		"1700000000",
		"1700000000000",
		"not-a-time",
	} {
		assert.Equal(t, value, relativeSince(value, now))
	}

	assert.Equal(t, "", relativeSince("  ", now))
}
