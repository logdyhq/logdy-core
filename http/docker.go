package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/logdyhq/logdy-core/docker"
	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
)

// DockerLogs is the side of the docker source the web UI talks to. Keeping it
// an interface lets the handlers be tested without a Docker daemon.
type DockerLogs interface {
	List(ctx context.Context, all bool) ([]docker.Container, error)
	Attach(ctx context.Context, refs []string, opts docker.LogOptions) docker.AttachResult
	Detach(ref string) bool
	Attachments() []docker.Attachment
}

// Paths of the container picker API, relative to the UI prefix.
const (
	DOCKER_API_CONTAINERS = "api/docker/containers"
	DOCKER_API_ATTACH     = "api/docker/attach"
	DOCKER_API_DETACH     = "api/docker/detach"
)

const (
	// DEFAULT_DOCKER_TAIL is how much history an attachment loads when the UI
	// does not say otherwise. Loading a whole container's history can be slow
	// for a long running service; the UI exposes "--tail all" behaviour by
	// asking for -1.
	DEFAULT_DOCKER_TAIL = 1000

	// MAX_DOCKER_ATTACH_BODY limits the attach/detach payload. Container
	// lists are tiny; anything bigger is a mistake or an abuse.
	MAX_DOCKER_ATTACH_BODY = 1 << 20

	dockerDisabledMessage = "Docker support is not enabled: start Logdy with `logdy docker` to read container logs"
)

// dockerContainersResponse is what GET api/docker/containers returns.
type dockerContainersResponse struct {
	Containers  []docker.Container  `json:"containers"`
	Attachments []docker.Attachment `json:"attachments"`
}

// dockerAttachRequest is the POST api/docker/attach body. Pointer fields
// distinguish "leave the default" from the zero value, so a client can ask for
// tail=0 (new lines only) or follow=false (snapshot).
type dockerAttachRequest struct {
	Containers []string `json:"containers"`
	Tail       *int     `json:"tail"`
	Follow     *bool    `json:"follow"`
	Since      string   `json:"since"`
	Stdout     *bool    `json:"stdout"`
	Stderr     *bool    `json:"stderr"`
}

// dockerDetachRequest is the POST api/docker/detach body.
type dockerDetachRequest struct {
	Container string `json:"container"`
}

// uiPasswordAllowed reports whether a request may call a UI endpoint that is
// not scoped to a websocket client (the buffer is shared by every tab, so there
// is no client id to check). It writes the error response when it refuses.
func uiPasswordAllowed(r *http.Request, w http.ResponseWriter, uiPass string) bool {
	if !sameOriginRequest(r) {
		httpError("cross-origin request refused", w, http.StatusForbidden)
		return false
	}
	if uiPass == "" {
		return true
	}

	if secretEqual(exporterPassword(r), uiPass) {
		return true
	}

	utils.Logger.WithFields(map[string]any{
		"ip": r.RemoteAddr,
		"ua": r.Header.Get("user-agent"),
	}).Info("Client denied")

	httpError("invalid password", w, http.StatusForbidden)

	return false
}

// handleDockerContainers lists the daemon's containers plus the streams Logdy
// currently follows.
//
//	GET api/docker/containers?all=1&password=<ui password>
func handleDockerContainers(dockerLogs DockerLogs, uiPass string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			httpError("This endpoint accepts only GET method", w, http.StatusMethodNotAllowed)
			return
		}

		if !uiPasswordAllowed(r, w, uiPass) {
			return
		}

		if dockerLogs == nil {
			httpError(dockerDisabledMessage, w, http.StatusServiceUnavailable)
			return
		}

		all, _ := strconv.ParseBool(r.URL.Query().Get("all"))

		containers, err := dockerLogs.List(r.Context(), all)
		if err != nil {
			utils.Logger.WithFields(logrus.Fields{
				"error": err.Error(),
			}).Warn("Could not list docker containers")
			httpError(err.Error(), w, http.StatusBadGateway)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(dockerContainersResponse{
			Containers:  containers,
			Attachments: dockerLogs.Attachments(),
		})
	}
}

// handleDockerAttach starts streaming the picked containers.
//
//	POST api/docker/attach {"containers":["api","db"],"tail":1000,"follow":true}
func handleDockerAttach(dockerLogs DockerLogs, uiPass string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpError("This endpoint accepts only POST method", w, http.StatusMethodNotAllowed)
			return
		}

		if !uiPasswordAllowed(r, w, uiPass) {
			return
		}

		if dockerLogs == nil {
			httpError(dockerDisabledMessage, w, http.StatusServiceUnavailable)
			return
		}

		var req dockerAttachRequest
		if err := decodeDockerBody(w, r, &req); err != nil {
			httpError(err.Error(), w, http.StatusBadRequest)
			return
		}

		opts, err := req.logOptions()
		if err != nil {
			httpError(err.Error(), w, http.StatusBadRequest)
			return
		}

		result := dockerLogs.Attach(r.Context(), req.Containers, opts)

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(result)
	}
}

// handleDockerDetach stops streaming one container. The lines already produced
// stay in the buffer.
//
//	POST api/docker/detach {"container":"api"}
func handleDockerDetach(dockerLogs DockerLogs, uiPass string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpError("This endpoint accepts only POST method", w, http.StatusMethodNotAllowed)
			return
		}

		if !uiPasswordAllowed(r, w, uiPass) {
			return
		}

		if dockerLogs == nil {
			httpError(dockerDisabledMessage, w, http.StatusServiceUnavailable)
			return
		}

		var req dockerDetachRequest
		if err := decodeDockerBody(w, r, &req); err != nil {
			httpError(err.Error(), w, http.StatusBadRequest)
			return
		}

		if req.Container == "" {
			httpError("missing 'container' field", w, http.StatusBadRequest)
			return
		}

		if !dockerLogs.Detach(req.Container) {
			httpError("container is not being streamed: "+req.Container, w, http.StatusNotFound)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]bool{"detached": true})
	}
}

// decodeDockerBody reads a small JSON body into out.
func decodeDockerBody(w http.ResponseWriter, r *http.Request, out any) error {
	r.Body = http.MaxBytesReader(w, r.Body, MAX_DOCKER_ATTACH_BODY)

	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(out); err != nil {
		return errors.New("invalid JSON body: " + err.Error())
	}

	return nil
}

// logOptions turns the request into Docker log options, validating the values
// the daemon would otherwise reject with a confusing error.
func (req dockerAttachRequest) logOptions() (docker.LogOptions, error) {
	opts := docker.LogOptions{
		Tail:       DEFAULT_DOCKER_TAIL,
		Follow:     true,
		Stdout:     true,
		Stderr:     true,
		Since:      req.Since,
		Timestamps: true,
	}

	if len(req.Containers) == 0 {
		return opts, errors.New("missing 'containers' field: nothing to attach")
	}

	if req.Tail != nil {
		if *req.Tail < docker.AllLogs {
			return opts, errors.New("'tail' must be -1 (all) or a non-negative line count")
		}
		opts.Tail = *req.Tail
	}

	if req.Follow != nil {
		opts.Follow = *req.Follow
	}

	if req.Stdout != nil {
		opts.Stdout = *req.Stdout
	}

	if req.Stderr != nil {
		opts.Stderr = *req.Stderr
	}

	if !opts.Stdout && !opts.Stderr {
		return opts, errors.New("at least one of 'stdout' and 'stderr' must be enabled")
	}

	return opts, nil
}
