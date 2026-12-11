package modes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/logdyhq/logdy-core/docker"
	"github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
)

// DockerSource streams container logs into Logdy's message channel.
//
// One source is shared by the terminal picker and the web UI: attaching is
// idempotent per container, so a container is never read twice and the same
// code path serves `logdy docker` and the container picker in the browser.
type DockerSource struct {
	client *docker.Client
	ch     chan models.Message

	// mu guards streams and closed. It is never held while producing a message,
	// because the message channel can block.
	mu      sync.Mutex
	streams map[string]*dockerStream
	closed  bool

	// eventsCancel stops the daemon event stream (started once per source by
	// EnableEvents); statsEnabled makes attached containers stream stats ticks.
	eventsOnce   sync.Once
	eventsCancel context.CancelFunc
	statsEnabled bool
}

// dockerStream is one container being read.
//
// Everything except messages is guarded by DockerSource.mu; messages is atomic
// because the UI polls the attachment list while the stream is running.
type dockerStream struct {
	id        string
	name      string
	image     string
	state     string
	tty       bool
	follow    bool
	tail      int
	startedAt time.Time
	cancel    context.CancelFunc

	messages atomic.Int64

	ended   bool
	endedAt *time.Time
	err     string
}

// NewDockerSource creates a source that produces into ch. The client decides
// which daemon is read; it is not connected until the first call.
func NewDockerSource(client *docker.Client, ch chan models.Message) *DockerSource {
	return &DockerSource{
		client:  client,
		ch:      ch,
		streams: map[string]*dockerStream{},
	}
}

// Client returns the Docker client the source reads from, so a command can
// ping the daemon or list containers before attaching.
func (s *DockerSource) Client() *docker.Client {
	return s.client
}

// List returns the containers available on the daemon.
func (s *DockerSource) List(ctx context.Context, all bool) ([]docker.Container, error) {
	return s.client.ListContainers(ctx, all)
}

// Attach starts streaming the logs of every ref (name or id) and returns what
// started and what did not. A missing container is reported per ref instead of
// failing the whole request, so picking five containers and mistyping one still
// starts the other four.
func (s *DockerSource) Attach(ctx context.Context, refs []string, opts docker.LogOptions) docker.AttachResult {
	result := docker.AttachResult{
		Attached: []docker.Attachment{},
		Failed:   []docker.Failure{},
	}

	for _, ref := range refs {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}

		detail, err := s.inspect(ctx, ref)
		if err != nil {
			result.Failed = append(result.Failed, docker.Failure{Ref: ref, Error: err.Error()})
			continue
		}

		attachment, err := s.attach(detail, opts)
		if err != nil {
			result.Failed = append(result.Failed, docker.Failure{Ref: ref, Error: err.Error()})
			continue
		}

		result.Attached = append(result.Attached, attachment)
	}

	return result
}

// inspect resolves a container with a bounded timeout: a stuck daemon must not
// hang an HTTP request forever.
func (s *DockerSource) inspect(ctx context.Context, ref string) (docker.ContainerDetail, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	return s.client.Inspect(ctx, ref)
}

// attach registers the stream and starts reading it in the background.
func (s *DockerSource) attach(detail docker.ContainerDetail, opts docker.LogOptions) (docker.Attachment, error) {
	s.mu.Lock()

	if s.closed {
		s.mu.Unlock()
		return docker.Attachment{}, errors.New("docker support is shutting down")
	}

	if existing, ok := s.streams[detail.ID]; ok && !existing.ended {
		s.mu.Unlock()
		return docker.Attachment{}, fmt.Errorf("already streaming logs from container %q", existing.name)
	}

	ctx, cancel := context.WithCancel(context.Background())

	stream := &dockerStream{
		id:        detail.ID,
		name:      detail.Name,
		image:     detail.Image,
		state:     detail.State,
		tty:       detail.TTY,
		follow:    opts.Follow,
		tail:      opts.Tail,
		startedAt: time.Now(),
		cancel:    cancel,
	}
	s.streams[detail.ID] = stream

	attachment := stream.attachment()
	s.mu.Unlock()

	utils.Logger.WithFields(logrus.Fields{
		"container": detail.Name,
		"tail":      opts.Tail,
		"follow":    opts.Follow,
	}).Info("Streaming docker container logs")

	go s.stream(ctx, stream, opts)
	if s.statsEnabled {
		go s.statsLoop(ctx, stream)
	}

	return attachment, nil
}

// EnableEvents starts streaming daemon lifecycle events (die, oom, restart,
// health_status) into the buffer — the alert source: a container that was
// OOM-killed says so here before its log stream ends. Idempotent.
func (s *DockerSource) EnableEvents() {
	s.eventsOnce.Do(func() {
		ctx, cancel := context.WithCancel(context.Background())
		s.eventsCancel = cancel
		go s.eventsLoop(ctx)
	})
}

// EnableStats makes attached containers stream resource stats alongside their
// logs. Must be called before Attach for the streams to pick it up.
func (s *DockerSource) EnableStats() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statsEnabled = true
}

// eventsLoop reads the daemon event stream until the source is closed.
func (s *DockerSource) eventsLoop(ctx context.Context) {
	err := s.client.Events(ctx, func(ev docker.Event) {
		raw, err := json.Marshal(ev.Summary())
		if err != nil {
			return
		}

		level := ev.Level()
		logType := models.MessageTypeStdout
		if level == "error" || level == "warn" {
			logType = models.MessageTypeStderr
		}

		ProduceMessageStringTimestamped(s.ch, string(raw), logType, &models.MessageOrigin{
			Container:   ev.Name(),
			ContainerId: ev.Actor.ID,
			ApiSource:   "docker",
			Source:      "docker",
			Service:     ev.Name(),
			Level:       level,
		}, ev.Timestamp())
	})
	if err != nil && ctx.Err() == nil {
		utils.Logger.WithFields(logrus.Fields{"error": err.Error()}).
			Warn("Docker event stream stopped")
	}
}

// statsInterval throttles stats records to one per container per interval:
// ticks arrive roughly every second, and the buffer is for logs, not a
// metrics database.
const statsInterval = 5 * time.Second

// statsLoop streams resource stats for one attached container. It shares the
// stream's context, so detaching the container stops its stats too.
func (s *DockerSource) statsLoop(ctx context.Context, stream *dockerStream) {
	last := time.Time{}
	err := s.client.Stats(ctx, stream.id, func(tick docker.Stats) {
		if time.Since(last) < statsInterval {
			return
		}
		last = time.Now()

		raw, err := json.Marshal(tick.Fields())
		if err != nil {
			return
		}
		ProduceMessageStringTimestamped(s.ch, string(raw), models.MessageTypeStdout, &models.MessageOrigin{
			Container:   stream.name,
			ContainerId: stream.id,
			ApiSource:   "docker",
			Source:      "docker",
			Service:     stream.name,
		}, time.Now())
	})
	if err != nil && ctx.Err() == nil {
		utils.Logger.WithFields(logrus.Fields{"container": stream.name, "error": err.Error()}).
			Debug("Docker stats stream stopped")
	}
}

// stream reads the daemon's log stream until it ends or the attachment is
// cancelled.
func (s *DockerSource) stream(ctx context.Context, stream *dockerStream, opts docker.LogOptions) {
	defer stream.cancel()

	opts.Follow = stream.follow
	// Docker timestamps let every line keep the moment the application wrote
	// it: a log read from history should not look like it just happened.
	opts.Timestamps = true

	if !opts.Stdout && !opts.Stderr {
		opts.Stdout = true
		opts.Stderr = true
	}

	body, err := s.client.Logs(ctx, stream.id, opts)
	if err != nil {
		s.finish(stream, err)
		return
	}
	defer body.Close()

	reader := docker.NewLogReader(body, !stream.tty)

	for {
		entry, err := reader.ReadEntry()
		if err != nil {
			if errors.Is(err, io.EOF) {
				s.finish(stream, nil)
				return
			}
			s.finish(stream, err)
			return
		}

		ts := entry.Timestamp
		if ts.IsZero() {
			ts = time.Now()
		}

		logType := models.MessageTypeStdout
		if entry.Stderr {
			logType = models.MessageTypeStderr
		}

		ProduceMessageStringTimestamped(s.ch, entry.Content, logType, &models.MessageOrigin{
			Container:   stream.name,
			ContainerId: stream.id,
		}, ts)

		stream.messages.Add(1)
	}
}

// finish records why a stream stopped. A detached stream is not an error: the
// user asked for it.
func (s *DockerSource) finish(stream *dockerStream, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	endedAt := time.Now()
	stream.ended = true
	stream.endedAt = &endedAt

	if err != nil && !errors.Is(err, context.Canceled) {
		stream.err = err.Error()

		utils.Logger.WithFields(logrus.Fields{
			"container": stream.name,
			"error":     err.Error(),
		}).Warn("Docker log stream stopped")
		return
	}

	utils.Logger.WithFields(logrus.Fields{
		"container": stream.name,
		"messages":  stream.messages.Load(),
	}).Info("Docker log stream finished")
}

// Detach stops streaming one container. The lines already produced stay in the
// buffer; only the live stream goes away.
func (s *DockerSource) Detach(ref string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	for id, stream := range s.streams {
		if id != ref && stream.name != ref {
			continue
		}

		stream.cancel()
		delete(s.streams, id)

		utils.Logger.WithFields(logrus.Fields{
			"container": stream.name,
		}).Info("Stopped streaming docker container logs")

		return true
	}

	return false
}

// Attachments returns every known stream, running ones first and then by name
// so the UI does not reorder on every poll.
func (s *DockerSource) Attachments() []docker.Attachment {
	s.mu.Lock()
	defer s.mu.Unlock()

	attachments := make([]docker.Attachment, 0, len(s.streams))
	for _, stream := range s.streams {
		attachments = append(attachments, stream.attachment())
	}

	sort.SliceStable(attachments, func(i, j int) bool {
		if attachments[i].Streaming != attachments[j].Streaming {
			return attachments[i].Streaming
		}
		return attachments[i].Name < attachments[j].Name
	})

	return attachments
}

// Close stops every stream. It is called when Logdy exits, and by tests.
func (s *DockerSource) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.closed = true

	if s.eventsCancel != nil {
		s.eventsCancel()
	}

	for id, stream := range s.streams {
		stream.cancel()
		delete(s.streams, id)
	}
}

// attachment renders the stream as the value the API returns. Callers must hold
// DockerSource.mu.
func (stream *dockerStream) attachment() docker.Attachment {
	return docker.Attachment{
		ID:        stream.id,
		Name:      stream.name,
		Image:     stream.image,
		State:     stream.state,
		Follow:    stream.follow,
		Tail:      stream.tail,
		StartedAt: stream.startedAt,
		EndedAt:   stream.endedAt,
		Messages:  stream.messages.Load(),
		Error:     stream.err,
		Streaming: !stream.ended,
	}
}
