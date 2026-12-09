package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/logdyhq/logdy-core/docker"
	. "github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeDockerLogs stands in for the docker source: the handlers only need the
// four calls, so no daemon is involved.
type fakeDockerLogs struct {
	containers  []docker.Container
	listErr     error
	listAll     bool
	attachments []docker.Attachment

	attachResult docker.AttachResult
	attachRefs   []string
	attachOpts   docker.LogOptions

	detached []string
}

func (f *fakeDockerLogs) List(_ context.Context, all bool) ([]docker.Container, error) {
	f.listAll = all
	return f.containers, f.listErr
}

func (f *fakeDockerLogs) Attach(_ context.Context, refs []string, opts docker.LogOptions) docker.AttachResult {
	f.attachRefs = refs
	f.attachOpts = opts
	return f.attachResult
}

func (f *fakeDockerLogs) Detach(ref string) bool {
	for _, container := range f.attachments {
		if container.Name == ref {
			f.detached = append(f.detached, ref)
			return true
		}
	}
	return false
}

func (f *fakeDockerLogs) Attachments() []docker.Attachment {
	return f.attachments
}

func dockerRequest(t *testing.T, method, target string, body string) *http.Request {
	t.Helper()

	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	return req
}

func TestDockerContainersHandler(t *testing.T) {
	source := &fakeDockerLogs{
		containers:  []docker.Container{{ID: "1", Name: "api", State: "running"}},
		attachments: []docker.Attachment{{ID: "1", Name: "api", Streaming: true, Messages: 4}},
	}

	t.Run("lists containers and attachments", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerContainers(source, "")(recorder, dockerRequest(t, http.MethodGet, "/api/docker/containers?all=1", ""))

		require.Equal(t, http.StatusOK, recorder.Code)
		assert.True(t, source.listAll)

		var body dockerContainersResponse
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
		require.Len(t, body.Containers, 1)
		assert.Equal(t, "api", body.Containers[0].Name)
		require.Len(t, body.Attachments, 1)
		assert.Equal(t, int64(4), body.Attachments[0].Messages)
	})

	t.Run("without all only running containers are listed", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerContainers(source, "")(recorder, dockerRequest(t, http.MethodGet, "/api/docker/containers", ""))

		assert.Equal(t, http.StatusOK, recorder.Code)
		assert.False(t, source.listAll)
	})

	t.Run("rejects other methods", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerContainers(source, "")(recorder, dockerRequest(t, http.MethodPost, "/api/docker/containers", ""))

		assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
	})

	t.Run("explains that docker is disabled", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerContainers(nil, "")(recorder, dockerRequest(t, http.MethodGet, "/api/docker/containers", ""))

		assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
		assert.Contains(t, recorder.Body.String(), "logdy docker")
	})

	t.Run("daemon failures become a bad gateway", func(t *testing.T) {
		failing := &fakeDockerLogs{listErr: errors.New("cannot connect to the docker daemon")}

		recorder := httptest.NewRecorder()
		handleDockerContainers(failing, "")(recorder, dockerRequest(t, http.MethodGet, "/api/docker/containers", ""))

		assert.Equal(t, http.StatusBadGateway, recorder.Code)
		assert.Contains(t, recorder.Body.String(), "cannot connect to the docker daemon")
	})

	t.Run("requires the ui password when one is configured", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerContainers(source, "secret")(recorder, dockerRequest(t, http.MethodGet, "/api/docker/containers", ""))
		assert.Equal(t, http.StatusForbidden, recorder.Code)

		recorder = httptest.NewRecorder()
		handleDockerContainers(source, "secret")(recorder, dockerRequest(t, http.MethodGet, "/api/docker/containers?password=secret", ""))
		assert.Equal(t, http.StatusOK, recorder.Code)

		// a bearer token works too, so the endpoint is scriptable
		recorder = httptest.NewRecorder()
		req := dockerRequest(t, http.MethodGet, "/api/docker/containers", "")
		req.Header.Set("Authorization", "Bearer secret")
		handleDockerContainers(source, "secret")(recorder, req)
		assert.Equal(t, http.StatusOK, recorder.Code)
	})
}

func TestDockerAttachHandler(t *testing.T) {
	source := &fakeDockerLogs{
		attachResult: docker.AttachResult{
			Attached: []docker.Attachment{{ID: "1", Name: "api", Streaming: true}},
			Failed:   []docker.Failure{{Ref: "ghost", Error: "No such container: ghost"}},
		},
	}

	t.Run("attaches the picked containers", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerAttach(source, "")(recorder, dockerRequest(t, http.MethodPost, "/api/docker/attach",
			`{"containers":["api"],"tail":50,"follow":false}`))

		require.Equal(t, http.StatusOK, recorder.Code)
		assert.Equal(t, []string{"api"}, source.attachRefs)
		assert.Equal(t, 50, source.attachOpts.Tail)
		assert.False(t, source.attachOpts.Follow)
		assert.True(t, source.attachOpts.Timestamps)

		var result docker.AttachResult
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &result))
		assert.Len(t, result.Attached, 1)
		assert.Len(t, result.Failed, 1)
	})

	t.Run("defaults load history and follow", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerAttach(source, "")(recorder, dockerRequest(t, http.MethodPost, "/api/docker/attach", `{"containers":["api"]}`))

		require.Equal(t, http.StatusOK, recorder.Code)
		assert.Equal(t, DEFAULT_DOCKER_TAIL, source.attachOpts.Tail)
		assert.True(t, source.attachOpts.Follow)
		assert.True(t, source.attachOpts.Stdout)
		assert.True(t, source.attachOpts.Stderr)
	})

	t.Run("rejects a request without containers", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerAttach(source, "")(recorder, dockerRequest(t, http.MethodPost, "/api/docker/attach", `{}`))

		assert.Equal(t, http.StatusBadRequest, recorder.Code)
		assert.Contains(t, recorder.Body.String(), "nothing to attach")
	})

	t.Run("rejects an impossible tail", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerAttach(source, "")(recorder, dockerRequest(t, http.MethodPost, "/api/docker/attach", `{"containers":["api"],"tail":-5}`))

		assert.Equal(t, http.StatusBadRequest, recorder.Code)
		assert.Contains(t, recorder.Body.String(), "'tail'")
	})

	t.Run("rejects turning off both streams", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerAttach(source, "")(recorder, dockerRequest(t, http.MethodPost, "/api/docker/attach",
			`{"containers":["api"],"stdout":false,"stderr":false}`))

		assert.Equal(t, http.StatusBadRequest, recorder.Code)
		assert.Contains(t, recorder.Body.String(), "at least one")
	})

	t.Run("rejects a broken body", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerAttach(source, "")(recorder, dockerRequest(t, http.MethodPost, "/api/docker/attach", `{"containers":`))

		assert.Equal(t, http.StatusBadRequest, recorder.Code)
		assert.Contains(t, recorder.Body.String(), "invalid JSON body")
	})

	t.Run("rejects other methods", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerAttach(source, "")(recorder, dockerRequest(t, http.MethodGet, "/api/docker/attach", ""))

		assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
	})

	t.Run("explains that docker is disabled", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerAttach(nil, "")(recorder, dockerRequest(t, http.MethodPost, "/api/docker/attach", `{"containers":["api"]}`))

		assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	})

	t.Run("requires the ui password when one is configured", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerAttach(source, "secret")(recorder, dockerRequest(t, http.MethodPost, "/api/docker/attach", `{"containers":["api"]}`))

		assert.Equal(t, http.StatusForbidden, recorder.Code)
	})
}

func TestDockerDetachHandler(t *testing.T) {
	source := &fakeDockerLogs{
		attachments: []docker.Attachment{{ID: "1", Name: "api", Streaming: true}},
	}

	t.Run("stops a stream", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerDetach(source, "")(recorder, dockerRequest(t, http.MethodPost, "/api/docker/detach", `{"container":"api"}`))

		require.Equal(t, http.StatusOK, recorder.Code)
		assert.Equal(t, []string{"api"}, source.detached)
		assert.Contains(t, recorder.Body.String(), "detached")
	})

	t.Run("unknown stream is a not found", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerDetach(source, "")(recorder, dockerRequest(t, http.MethodPost, "/api/docker/detach", `{"container":"ghost"}`))

		assert.Equal(t, http.StatusNotFound, recorder.Code)
		assert.Contains(t, recorder.Body.String(), "not being streamed")
	})

	t.Run("missing container field", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerDetach(source, "")(recorder, dockerRequest(t, http.MethodPost, "/api/docker/detach", `{}`))

		assert.Equal(t, http.StatusBadRequest, recorder.Code)
		assert.Contains(t, recorder.Body.String(), "missing 'container' field")
	})

	t.Run("broken body", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerDetach(source, "")(recorder, dockerRequest(t, http.MethodPost, "/api/docker/detach", `nope`))

		assert.Equal(t, http.StatusBadRequest, recorder.Code)
	})

	t.Run("rejects other methods", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerDetach(source, "")(recorder, dockerRequest(t, http.MethodGet, "/api/docker/detach", ""))

		assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
	})

	t.Run("explains that docker is disabled", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerDetach(nil, "")(recorder, dockerRequest(t, http.MethodPost, "/api/docker/detach", `{"container":"api"}`))

		assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	})

	t.Run("requires the ui password when one is configured", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		handleDockerDetach(source, "secret")(recorder, dockerRequest(t, http.MethodPost, "/api/docker/detach", `{"container":"api"}`))

		assert.Equal(t, http.StatusForbidden, recorder.Code)
	})
}

func TestDockerLogOptions(t *testing.T) {
	t.Run("all history", func(t *testing.T) {
		tail := docker.AllLogs

		opts, err := dockerAttachRequest{Containers: []string{"api"}, Tail: &tail}.logOptions()
		require.NoError(t, err)
		assert.Equal(t, docker.AllLogs, opts.Tail)
	})

	t.Run("since is passed through", func(t *testing.T) {
		opts, err := dockerAttachRequest{Containers: []string{"api"}, Since: "10m"}.logOptions()
		require.NoError(t, err)
		assert.Equal(t, "10m", opts.Since)
	})

	t.Run("only stderr", func(t *testing.T) {
		stdout, stderr := false, true

		opts, err := dockerAttachRequest{Containers: []string{"api"}, Stdout: &stdout, Stderr: &stderr}.logOptions()
		require.NoError(t, err)
		assert.False(t, opts.Stdout)
		assert.True(t, opts.Stderr)
	})
}

func TestDockerApiIsRegistered(t *testing.T) {
	fixture := newReadApiFixture(t, 10, 0)
	config := fixture.config
	config.HttpPathPrefix = "/"
	config.Docker = &fakeDockerLogs{}

	mux := http.NewServeMux()
	HandleHttp(config, fixture.clients, mux)

	for _, path := range []string{DOCKER_API_CONTAINERS, DOCKER_API_ATTACH, DOCKER_API_DETACH} {
		req := httptest.NewRequest(http.MethodGet, "/"+path, nil)
		_, pattern := mux.Handler(req)
		assert.NotEmpty(t, pattern, path)
	}

	// /api/status tells the UI to show the picker
	recorder := httptest.NewRecorder()
	handleStatus(config, fixture.clients)(recorder, httptest.NewRequest(http.MethodGet, "/api/status", nil))

	var init InitMessage
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &init))
	assert.True(t, init.DockerEnabled)
}
