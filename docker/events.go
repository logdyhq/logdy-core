package docker

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Event is one entry of the daemon's event stream (`GET /events`): container
// lifecycle and health transitions. This is the alert source — die, oom, kill,
// restart and health_status events say something went wrong before any log
// line does.
type Event struct {
	Type   string            `json:"Type"`
	Action string            `json:"Action"`
	Actor  EventActor        `json:"Actor"`
	Time   int64             `json:"time"`
	TimeNs int64             `json:"timeNano"`
	Status string            `json:"status"`
	ID     string            `json:"id"`
	From   string            `json:"from"`
	Attrs  map[string]string `json:"attributes,omitempty"` // older daemons
}

// EventActor is the event subject: the container plus its attributes (name,
// image, exitCode, health_status …).
type EventActor struct {
	ID         string            `json:"ID"`
	Attributes map[string]string `json:"Attributes"`
}

// Name returns the container name the daemon put in the attributes.
func (e Event) Name() string {
	if e.Actor.Attributes != nil {
		if n := e.Actor.Attributes["name"]; n != "" {
			return n
		}
	}
	return e.Actor.ID
}

// Timestamp returns the event time as a time.Time.
func (e Event) Timestamp() time.Time {
	if e.TimeNs > 0 {
		return time.Unix(0, e.TimeNs)
	}
	if e.Time > 0 {
		return time.Unix(e.Time, 0)
	}
	return time.Now()
}

// ExitCode returns the exit code from the event attributes when present.
func (e Event) ExitCode() (int, bool) {
	raw := e.Actor.Attributes["exitCode"]
	if raw == "" {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return n, true
}

// interestingEventActions are the lifecycle actions Logdy surfaces. The
// daemon also emits verbose exec/network events; those stay out of the buffer.
var interestingEventActions = map[string]bool{
	"start": true, "stop": true, "die": true, "kill": true, "oom": true,
	"restart": true, "pause": true, "unpause": true, "destroy": true,
	"health_status": true, "rename": true, "update": true,
}

// Interesting reports whether the event is worth surfacing in the log stream.
func (e Event) Interesting() bool {
	if e.Type != "" && e.Type != "container" {
		return false
	}
	action := e.Action
	if i := strings.IndexByte(action, ':'); i > 0 {
		// health_status: healthy / unhealthy
		if strings.HasPrefix(action, "health_status") {
			return true
		}
		action = action[:i]
	}
	return interestingEventActions[action]
}

// Level maps an event to the severity label it is produced with: a container
// that died non-zero, was OOM-killed or turned unhealthy is an error; a clean
// stop or start is info.
func (e Event) Level() string {
	switch {
	case e.Action == "oom":
		return "error"
	case e.Action == "die":
		if code, ok := e.ExitCode(); ok && code != 0 {
			return "error"
		}
		return "info"
	case e.Action == "kill":
		return "warn"
	case strings.HasPrefix(e.Action, "health_status"):
		if strings.Contains(e.Action, "unhealthy") ||
			(e.Actor.Attributes != nil && strings.Contains(e.Actor.Attributes["health_status"], "unhealthy")) {
			return "error"
		}
		return "info"
	case e.Action == "restart":
		return "warn"
	default:
		return "info"
	}
}

// Summary renders the event as the JSON record produced into the buffer, so
// the UI's JSON view and facets can use the fields directly.
func (e Event) Summary() map[string]any {
	out := map[string]any{
		"event":     e.Action,
		"container": e.Name(),
		"image":     e.From,
		"time":      e.Timestamp().UTC().Format(time.RFC3339Nano),
	}
	if code, ok := e.ExitCode(); ok {
		out["exitCode"] = code
	}
	if e.Actor.Attributes != nil {
		if s := e.Actor.Attributes["image"]; s != "" {
			out["image"] = s
		}
		if s := e.Actor.Attributes["health_status"]; s != "" {
			out["health_status"] = s
		}
	}
	return out
}

// Events streams daemon events until ctx is cancelled or the daemon closes
// the stream. Each decoded event is passed to the handler; a malformed line
// is skipped, never fatal.
func (c *Client) Events(ctx context.Context, handler func(Event)) error {
	body, err := c.get(ctx, "/events")
	if err != nil {
		return err
	}
	defer body.Close()

	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		if ev.Interesting() {
			handler(ev)
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		return fmt.Errorf("docker events stream: %w", err)
	}
	return nil
}
