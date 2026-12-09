package modes

import (
	"context"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/docker"
	. "github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeContainer is one container the fake daemon answers for.
type fakeContainer struct {
	id    string
	name  string
	image string
	tty   bool
	// logs is the raw body of the log stream.
	logs []byte
	// status makes the logs endpoint fail with that HTTP status.
	status int
	// block keeps the log stream open until the client cancels it, the way a
	// following stream behaves for a running container.
	block bool
}

// fakeDocker is a minimal Docker Engine API: enough to inspect a container and
// stream its logs.
type fakeDocker struct {
	mu         sync.Mutex
	containers map[string]fakeContainer
	// logsQuery records the query of the last logs request per container.
	logsQuery map[string]string
	// logsRequests counts the requests per container.
	logsRequests map[string]int
}

// find resolves a container the way the daemon does: by name or by id.
func (d *fakeDocker) find(ref string) (fakeContainer, bool) {
	if container, ok := d.containers[ref]; ok {
		return container, true
	}

	for _, container := range d.containers {
		if container.id == ref {
			return container, true
		}
	}

	return fakeContainer{}, false
}

func startFakeDocker(t *testing.T, containers ...fakeContainer) (*docker.Client, *fakeDocker) {
	t.Helper()

	daemon := &fakeDocker{
		containers:   map[string]fakeContainer{},
		logsQuery:    map[string]string{},
		logsRequests: map[string]int{},
	}

	for _, container := range containers {
		daemon.containers[container.name] = container
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/containers/")

		switch {
		case strings.HasSuffix(path, "/json"):
			ref := strings.TrimSuffix(path, "/json")

			daemon.mu.Lock()
			container, ok := daemon.find(ref)
			daemon.mu.Unlock()

			if !ok {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprintf(w, `{"message":"No such container: %s"}`, ref)
				return
			}

			fmt.Fprintf(w,
				`{"Id":%q,"Name":%q,"State":{"Status":"running","Running":true},"Config":{"Image":%q,"Tty":%t}}`,
				container.id, "/"+container.name, container.image, container.tty)

		case strings.HasSuffix(path, "/logs"):
			ref := strings.TrimSuffix(path, "/logs")

			daemon.mu.Lock()
			container, ok := daemon.find(ref)
			daemon.logsRequests[container.name]++
			daemon.logsQuery[container.name] = r.URL.RawQuery
			daemon.mu.Unlock()

			if !ok {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprintf(w, `{"message":"No such container: %s"}`, ref)
				return
			}

			if container.status != 0 && container.status != http.StatusOK {
				w.WriteHeader(container.status)
				w.Write([]byte(`{"message":"the daemon said no"}`))
				return
			}

			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			w.Write(container.logs)
			w.(http.Flusher).Flush()

			if container.block {
				<-r.Context().Done()
			}

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	host, err := docker.ParseHost("tcp://" + server.Listener.Addr().String())
	require.NoError(t, err)

	client, err := docker.NewClient(host)
	require.NoError(t, err)
	t.Cleanup(client.CloseIdleConnections)

	return client, daemon
}

// frame builds one multiplexed docker log frame.
func frame(stream byte, payload string) []byte {
	out := make([]byte, 8+len(payload))
	out[0] = stream
	binary.BigEndian.PutUint32(out[4:], uint32(len(payload)))
	copy(out[8:], payload)

	return out
}

func collectMessages(t *testing.T, ch chan Message, count int) []Message {
	t.Helper()

	messages := make([]Message, 0, count)
	timeout := time.After(3 * time.Second)

	for len(messages) < count {
		select {
		case message := <-ch:
			messages = append(messages, message)
		case <-timeout:
			t.Fatalf("expected %d messages, got %d", count, len(messages))
		}
	}

	return messages
}

func TestDockerSourceStreamsMessages(t *testing.T) {
	logs := append(
		frame(docker.StreamStdout, "2026-12-09T20:00:00Z started\n"),
		frame(docker.StreamStderr, "2026-12-09T20:00:01Z a warning\n")...,
	)

	client, daemon := startFakeDocker(t, fakeContainer{
		id:    "cid",
		name:  "api",
		image: "my/api",
		logs:  logs,
	})

	ch := make(chan Message, 10)
	source := NewDockerSource(client, ch)
	t.Cleanup(source.Close)

	result := source.Attach(context.Background(), []string{"api"}, docker.LogOptions{
		Tail:   docker.AllLogs,
		Follow: true,
	})

	require.Empty(t, result.Failed)
	require.Len(t, result.Attached, 1)
	assert.Equal(t, "api", result.Attached[0].Name)
	assert.Equal(t, "my/api", result.Attached[0].Image)
	assert.True(t, result.Attached[0].Streaming)

	messages := collectMessages(t, ch, 2)

	assert.Equal(t, "started", messages[0].Content)
	assert.Equal(t, MessageTypeStdout, messages[0].Mtype)
	assert.Equal(t, "api", messages[0].Origin.Container)
	assert.Equal(t, "cid", messages[0].Origin.ContainerId)
	assert.Equal(t, time.Date(2026, 12, 9, 20, 0, 0, 0, time.UTC).UnixMilli(), messages[0].Ts)

	assert.Equal(t, "a warning", messages[1].Content)
	assert.Equal(t, MessageTypeStderr, messages[1].Mtype)

	// the daemon was asked for timestamps, both streams and the whole history
	query := daemon.logsQuery["api"]
	assert.Contains(t, query, "timestamps=1")
	assert.Contains(t, query, "stdout=1")
	assert.Contains(t, query, "stderr=1")
	assert.Contains(t, query, "tail=all")

	// the stream ends when the fake daemon is done, and the attachment records
	// how much it produced
	require.Eventually(t, func() bool {
		attachments := source.Attachments()
		return len(attachments) == 1 && !attachments[0].Streaming
	}, 2*time.Second, 10*time.Millisecond)

	attachments := source.Attachments()
	assert.Equal(t, int64(2), attachments[0].Messages)
	assert.Empty(t, attachments[0].Error)
}

func TestDockerSourceTTYContainer(t *testing.T) {
	client, _ := startFakeDocker(t, fakeContainer{
		id:    "tty-id",
		name:  "shell",
		image: "ubuntu",
		tty:   true,
		logs:  []byte("first\nsecond\n"),
	})

	ch := make(chan Message, 10)
	source := NewDockerSource(client, ch)
	t.Cleanup(source.Close)

	result := source.Attach(context.Background(), []string{"shell"}, docker.LogOptions{Follow: true})
	require.Empty(t, result.Failed)

	messages := collectMessages(t, ch, 2)
	assert.Equal(t, "first", messages[0].Content)
	assert.Equal(t, "second", messages[1].Content)
}

func TestDockerSourceAttachFailures(t *testing.T) {
	client, _ := startFakeDocker(t, fakeContainer{id: "cid", name: "api", block: true})

	ch := make(chan Message, 10)
	source := NewDockerSource(client, ch)
	t.Cleanup(source.Close)

	t.Run("missing container is reported per ref", func(t *testing.T) {
		result := source.Attach(context.Background(), []string{"api", "ghost", " "}, docker.LogOptions{Follow: true})

		require.Len(t, result.Attached, 1)
		require.Len(t, result.Failed, 1)
		assert.Equal(t, "ghost", result.Failed[0].Ref)
		assert.Contains(t, result.Failed[0].Error, "No such container")
	})

	t.Run("attaching twice is refused", func(t *testing.T) {
		result := source.Attach(context.Background(), []string{"api"}, docker.LogOptions{Follow: true})

		require.Empty(t, result.Attached)
		require.Len(t, result.Failed, 1)
		assert.Contains(t, result.Failed[0].Error, "already streaming")
	})

	t.Run("an empty ref list is not an error", func(t *testing.T) {
		result := source.Attach(context.Background(), nil, docker.LogOptions{})

		assert.Empty(t, result.Attached)
		assert.Empty(t, result.Failed)
	})
}

func TestDockerSourceLogsErrorIsReported(t *testing.T) {
	client, _ := startFakeDocker(t, fakeContainer{
		id:     "cid",
		name:   "api",
		status: http.StatusInternalServerError,
	})

	ch := make(chan Message, 10)
	source := NewDockerSource(client, ch)
	t.Cleanup(source.Close)

	result := source.Attach(context.Background(), []string{"api"}, docker.LogOptions{Follow: true})
	require.Len(t, result.Attached, 1)

	require.Eventually(t, func() bool {
		attachments := source.Attachments()
		return len(attachments) == 1 && !attachments[0].Streaming
	}, 2*time.Second, 10*time.Millisecond)

	assert.Equal(t, "the daemon said no", source.Attachments()[0].Error)
}

func TestDockerSourceDetach(t *testing.T) {
	client, _ := startFakeDocker(t, fakeContainer{
		id:    "cid",
		name:  "api",
		logs:  frame(docker.StreamStdout, "running\n"),
		block: true,
	})

	ch := make(chan Message, 10)
	source := NewDockerSource(client, ch)
	t.Cleanup(source.Close)

	result := source.Attach(context.Background(), []string{"api"}, docker.LogOptions{Follow: true})
	require.Empty(t, result.Failed)

	require.Eventually(t, func() bool {
		return len(source.Attachments()) == 1
	}, 2*time.Second, 10*time.Millisecond)

	assert.True(t, source.Detach("cid"))
	assert.Empty(t, source.Attachments())

	// detaching something that is not attached says so
	assert.False(t, source.Detach("api"))
	assert.False(t, source.Detach("cid"))
}

func TestDockerSourceDetachByNameAndReattach(t *testing.T) {
	client, daemon := startFakeDocker(t, fakeContainer{
		id:   "cid",
		name: "api",
		logs: frame(docker.StreamStdout, "line\n"),
	})

	ch := make(chan Message, 10)
	source := NewDockerSource(client, ch)
	t.Cleanup(source.Close)

	require.Empty(t, source.Attach(context.Background(), []string{"api"}, docker.LogOptions{}).Failed)
	collectMessages(t, ch, 1)

	// wait for the snapshot stream to finish, then attach again: a finished
	// container can be read again without detaching first
	require.Eventually(t, func() bool {
		attachments := source.Attachments()
		return len(attachments) == 1 && !attachments[0].Streaming
	}, 2*time.Second, 10*time.Millisecond)

	require.Empty(t, source.Attach(context.Background(), []string{"api"}, docker.LogOptions{}).Failed)
	collectMessages(t, ch, 1)

	daemon.mu.Lock()
	requests := daemon.logsRequests["api"]
	daemon.mu.Unlock()

	assert.GreaterOrEqual(t, requests, 2)
}

func TestDockerSourceClose(t *testing.T) {
	client, _ := startFakeDocker(t, fakeContainer{
		id:    "cid",
		name:  "api",
		block: true,
	})

	ch := make(chan Message, 10)
	source := NewDockerSource(client, ch)

	require.Empty(t, source.Attach(context.Background(), []string{"api"}, docker.LogOptions{Follow: true}).Failed)

	source.Close()
	assert.Empty(t, source.Attachments())

	result := source.Attach(context.Background(), []string{"api"}, docker.LogOptions{Follow: true})
	require.Len(t, result.Failed, 1)
	assert.Contains(t, result.Failed[0].Error, "shutting down")
}

func TestDockerSourceList(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`[{"Id":"1","Names":["/api"],"Image":"my/api","State":"running","Status":"Up 1h","Created":1}]`))
	}))
	t.Cleanup(server.Close)

	host, err := docker.ParseHost("tcp://" + server.Listener.Addr().String())
	require.NoError(t, err)

	client, err := docker.NewClient(host)
	require.NoError(t, err)

	source := NewDockerSource(client, make(chan Message, 1))

	containers, err := source.List(context.Background(), true)
	require.NoError(t, err)
	require.Len(t, containers, 1)
	assert.Equal(t, "api", containers[0].Name)
}

func TestDockerSourceClientAccessor(t *testing.T) {
	source := NewDockerSource(nil, make(chan Message, 1))

	assert.Nil(t, source.Client())
}
