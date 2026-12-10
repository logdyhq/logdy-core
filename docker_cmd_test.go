package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/docker"
	logdyhttp "github.com/logdyhq/logdy-core/http"
	. "github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/modes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeContainerLister is the docker source as the picker sees it.
type fakeContainerLister struct {
	containers []docker.Container
	err        error
	listCalls  int
}

func (f *fakeContainerLister) List(_ context.Context, _ bool) ([]docker.Container, error) {
	f.listCalls++
	return f.containers, f.err
}

// daemonFrame builds one multiplexed docker log frame.
func daemonFrame(stream byte, payload string) []byte {
	out := make([]byte, 8+len(payload))
	out[0] = stream
	binary.BigEndian.PutUint32(out[4:], uint32(len(payload)))
	copy(out[8:], payload)

	return out
}

// startFakeDaemon serves one container with a fixed log body.
func startFakeDaemon(t *testing.T, name string, logs []byte) *httptest.Server {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/json"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"Id":"cid","Name":"/` + name + `","State":{"Status":"running","Running":true},"Config":{"Image":"my/api","Tty":false}}`))
		case strings.HasSuffix(r.URL.Path, "/logs"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(logs)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	return server
}

// setDockerFlags sets the docker command flags for one test and restores them.
func setDockerFlags(t *testing.T, flags map[string]string) {
	t.Helper()

	for name, value := range flags {
		require.NoError(t, dockerCmd.Flags().Set(name, value))
	}

	t.Cleanup(func() {
		for name := range flags {
			flag := dockerCmd.Flags().Lookup(name)
			if flag != nil {
				_ = dockerCmd.Flags().Set(name, flag.DefValue)
			}
		}
	})
}

// resetDockerCh drains the shared message channel and the docker config.
func resetDockerCh(t *testing.T) {
	t.Helper()

	for len(logdyhttp.Ch) > 0 {
		<-logdyhttp.Ch
	}

	previousConfig := config
	config = &logdyhttp.Config{}

	t.Cleanup(func() {
		if config != nil {
			if source, ok := config.Docker.(*modes.DockerSource); ok {
				source.Close()
			}
		}
		config = previousConfig
	})
}

func waitForDockerMessage(t *testing.T) Message {
	t.Helper()

	select {
	case message := <-logdyhttp.Ch:
		return message
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for a docker log message")
		return Message{}
	}
}

func TestParseDockerTail(t *testing.T) {
	t.Run("all means the whole history", func(t *testing.T) {
		for _, value := range []string{"all", "ALL", ""} {
			tail, err := parseDockerTail(value)
			require.NoError(t, err, value)
			assert.Equal(t, docker.AllLogs, tail, value)
		}
	})

	t.Run("a line count is parsed", func(t *testing.T) {
		tail, err := parseDockerTail("250")
		require.NoError(t, err)
		assert.Equal(t, 250, tail)
	})

	t.Run("zero is allowed", func(t *testing.T) {
		tail, err := parseDockerTail("0")
		require.NoError(t, err)
		assert.Equal(t, 0, tail)
	})

	t.Run("garbage is rejected", func(t *testing.T) {
		for _, value := range []string{"-5", "ten", "1.5"} {
			_, err := parseDockerTail(value)
			assert.Error(t, err, value)
		}
	})
}

func TestParseContainerSelection(t *testing.T) {
	containers := []docker.Container{
		{Name: "api"},
		{Name: "db"},
		{Name: "cache"},
	}

	t.Run("numbers pick containers in that order", func(t *testing.T) {
		names, err := parseContainerSelection("3, 1", containers)
		require.NoError(t, err)
		assert.Equal(t, []string{"cache", "api"}, names)
	})

	t.Run("ranges are expanded", func(t *testing.T) {
		names, err := parseContainerSelection("1-2", containers)
		require.NoError(t, err)
		assert.Equal(t, []string{"api", "db"}, names)
	})

	t.Run("a reversed range is fixed", func(t *testing.T) {
		names, err := parseContainerSelection("3-1", containers)
		require.NoError(t, err)
		assert.Equal(t, []string{"api", "db", "cache"}, names)
	})

	t.Run("duplicates are dropped", func(t *testing.T) {
		names, err := parseContainerSelection("1,1,1-2", containers)
		require.NoError(t, err)
		assert.Equal(t, []string{"api", "db"}, names)
	})

	t.Run("all and star select everything", func(t *testing.T) {
		for _, input := range []string{"all", "ALL", "*"} {
			names, err := parseContainerSelection(input, containers)
			require.NoError(t, err, input)
			assert.Equal(t, []string{"api", "db", "cache"}, names)
		}
	})

	t.Run("an empty answer picks nothing", func(t *testing.T) {
		names, err := parseContainerSelection("  ", containers)
		require.NoError(t, err)
		assert.Empty(t, names)
	})

	t.Run("an unknown number is rejected", func(t *testing.T) {
		_, err := parseContainerSelection("4", containers)
		assert.ErrorContains(t, err, "there are 3 containers")
	})

	t.Run("garbage is rejected", func(t *testing.T) {
		for _, input := range []string{"api", "1-x", "0"} {
			_, err := parseContainerSelection(input, containers)
			assert.Error(t, err, input)
		}
	})
}

func TestPickDockerContainers(t *testing.T) {
	containers := []docker.Container{
		{Name: "api", Image: "my/api", Status: "Up 1h", State: "running"},
		{Name: "db", Image: "postgres:17", Status: "Exited (0) 2 days ago", State: "exited"},
	}

	t.Run("does not prompt when stdin is not a terminal", func(t *testing.T) {
		lister := &fakeContainerLister{containers: containers}

		picked := pickDockerContainers(context.Background(), lister, false, strings.NewReader("1\n"), io.Discard, false)

		assert.Empty(t, picked)
		assert.Zero(t, lister.listCalls)
	})

	t.Run("prints the containers and returns the picked ones", func(t *testing.T) {
		lister := &fakeContainerLister{containers: containers}
		out := &bytes.Buffer{}

		picked := pickDockerContainers(context.Background(), lister, true, strings.NewReader("2\n"), out, true)

		assert.Equal(t, []string{"db"}, picked)
		assert.Contains(t, out.String(), "api")
		assert.Contains(t, out.String(), "postgres:17")
		assert.Contains(t, out.String(), "Select containers to stream")
		assert.Equal(t, 1, lister.listCalls)
	})

	t.Run("all selects every container", func(t *testing.T) {
		lister := &fakeContainerLister{containers: containers}

		picked := pickDockerContainers(context.Background(), lister, true, strings.NewReader("all\n"), io.Discard, true)

		assert.Equal(t, []string{"api", "db"}, picked)
	})

	t.Run("an empty answer leaves the picking to the web UI", func(t *testing.T) {
		lister := &fakeContainerLister{containers: containers}

		picked := pickDockerContainers(context.Background(), lister, false, strings.NewReader("\n"), io.Discard, true)

		assert.Empty(t, picked)
	})

	t.Run("an answer without a newline still counts", func(t *testing.T) {
		lister := &fakeContainerLister{containers: containers}

		picked := pickDockerContainers(context.Background(), lister, false, strings.NewReader("1"), io.Discard, true)

		assert.Equal(t, []string{"api"}, picked)
	})

	t.Run("a daemon error is printed instead of crashing", func(t *testing.T) {
		lister := &fakeContainerLister{err: assert.AnError}
		out := &bytes.Buffer{}

		picked := pickDockerContainers(context.Background(), lister, false, strings.NewReader("1\n"), out, true)

		assert.Empty(t, picked)
		assert.Contains(t, out.String(), "Could not list docker containers")
	})

	t.Run("no containers means nothing to pick", func(t *testing.T) {
		lister := &fakeContainerLister{}
		out := &bytes.Buffer{}

		picked := pickDockerContainers(context.Background(), lister, false, strings.NewReader("1\n"), out, true)

		assert.Empty(t, picked)
		assert.Contains(t, out.String(), "No docker containers found")
	})

	t.Run("an invalid selection is explained", func(t *testing.T) {
		lister := &fakeContainerLister{containers: containers}
		out := &bytes.Buffer{}

		picked := pickDockerContainers(context.Background(), lister, false, strings.NewReader("9\n"), out, true)

		assert.Empty(t, picked)
		assert.Contains(t, out.String(), "there are 2 containers")
	})
}

func TestStartDockerModeReadsPickedContainers(t *testing.T) {
	logs := daemonFrame(docker.StreamStdout, "2026-12-09T20:00:00Z hello from a container\n")
	server := startFakeDaemon(t, "api", logs)

	resetDockerCh(t)
	setDockerFlags(t, map[string]string{"host": "tcp://" + server.Listener.Addr().String()})

	err := startDockerMode(dockerCmd, []string{"api"}, strings.NewReader(""), io.Discard)
	require.NoError(t, err)

	require.NotNil(t, config.Docker)

	// container logs arrive as raw JSON: the mode brings a layout so the table
	// opens with columns and facets instead of one opaque column
	require.NotEmpty(t, config.DefaultLayout)

	var layout struct {
		Columns []struct {
			Name    string `json:"name"`
			Faceted bool   `json:"faceted"`
		} `json:"columns"`
	}
	require.NoError(t, json.Unmarshal(config.DefaultLayout, &layout))

	names := make([]string, 0, len(layout.Columns))
	faceted := 0
	for _, column := range layout.Columns {
		names = append(names, column.Name)
		if column.Faceted {
			faceted++
		}
	}
	assert.Contains(t, names, "Container")
	assert.Contains(t, names, "Message")
	assert.GreaterOrEqual(t, faceted, 2, "the container and the stream are facets")

	message := waitForDockerMessage(t)
	assert.Equal(t, "hello from a container", message.Content)
	assert.Equal(t, "api", message.Origin.Container)
	assert.Equal(t, "cid", message.Origin.ContainerId)
	expected, err := time.Parse(time.RFC3339, "2026-12-09T20:00:00Z")
	require.NoError(t, err)
	assert.Equal(t, expected.UnixMilli(), message.Ts)
}

func TestStartDockerModeWithoutContainers(t *testing.T) {
	resetDockerCh(t)
	setDockerFlags(t, map[string]string{"tail": "10"})

	// a test reader is not a terminal, so no prompt is shown and nothing is
	// attached: the containers are picked in the web UI instead
	err := startDockerMode(dockerCmd, nil, strings.NewReader("1\n"), io.Discard)
	require.NoError(t, err)

	require.NotNil(t, config.Docker)
	assert.Empty(t, logdyhttp.Ch)
}

func TestStartDockerModeRejectsBadInput(t *testing.T) {
	t.Run("unsupported daemon address", func(t *testing.T) {
		resetDockerCh(t)
		setDockerFlags(t, map[string]string{"host": "ssh://docker-host"})

		err := startDockerMode(dockerCmd, []string{"api"}, strings.NewReader(""), io.Discard)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ssh")
	})

	t.Run("invalid tail", func(t *testing.T) {
		resetDockerCh(t)
		setDockerFlags(t, map[string]string{"tail": "many"})

		err := startDockerMode(dockerCmd, []string{"api"}, strings.NewReader(""), io.Discard)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--tail")
	})
}

func TestDockerCommandIsRegistered(t *testing.T) {
	found, _, err := rootCmd.Find([]string{"docker"})
	require.NoError(t, err)
	assert.Equal(t, dockerCmd, found)

	for _, flag := range []string{"host", "all", "tail", "since", "no-follow"} {
		assert.NotNil(t, dockerCmd.Flags().Lookup(flag), flag)
	}
}

func TestDockerLogOptions(t *testing.T) {
	setDockerFlags(t, map[string]string{"tail": "42", "since": "10m", "no-follow": "true"})

	opts, err := dockerLogOptions(dockerCmd)
	require.NoError(t, err)

	assert.Equal(t, 42, opts.Tail)
	assert.Equal(t, "10m", opts.Since)
	assert.False(t, opts.Follow)
	assert.True(t, opts.Stdout)
	assert.True(t, opts.Stderr)
	assert.True(t, opts.Timestamps)
}

func TestIsTerminal(t *testing.T) {
	t.Run("a regular file is not a terminal", func(t *testing.T) {
		file, err := os.Create(filepath.Join(t.TempDir(), "input"))
		require.NoError(t, err)
		defer file.Close()

		assert.False(t, isTerminal(file))
	})

	t.Run("a plain reader is not a terminal", func(t *testing.T) {
		assert.False(t, isTerminal(strings.NewReader("")))
	})

	t.Run("a closed file is not a terminal", func(t *testing.T) {
		file, err := os.Create(filepath.Join(t.TempDir(), "closed"))
		require.NoError(t, err)
		require.NoError(t, file.Close())

		assert.False(t, isTerminal(file))
	})
}

// dockerCmd reads containers from a source that must stay attachable.
var _ dockerAttacher = (*modes.DockerSource)(nil)
