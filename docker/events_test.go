package docker

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEventInteresting(t *testing.T) {
	cases := []struct {
		typ, action string
		want        bool
	}{
		{"container", "start", true},
		{"container", "die", true},
		{"container", "oom", true},
		{"container", "restart", true},
		{"container", "health_status: healthy", true},
		{"container", "health_status: unhealthy", true},
		{"container", "exec_create: /bin/sh", false},
		{"container", "exec_start: /bin/sh", false},
		{"container", "connect", false},
		{"network", "create", false},
		{"", "die", true},
	}
	for _, tc := range cases {
		ev := Event{Type: tc.typ, Action: tc.action}
		assert.Equalf(t, tc.want, ev.Interesting(), "%s/%s", tc.typ, tc.action)
	}
}

func TestEventLevel(t *testing.T) {
	die := func(code string) Event {
		return Event{
			Type:   "container",
			Action: "die",
			Actor:  EventActor{Attributes: map[string]string{"exitCode": code, "name": "api"}},
		}
	}

	assert.Equal(t, "error", die("1").Level(), "non-zero exit is an error")
	assert.Equal(t, "info", die("0").Level(), "clean exit is info")
	assert.Equal(t, "error", Event{Action: "oom"}.Level())
	assert.Equal(t, "warn", Event{Action: "kill"}.Level())
	assert.Equal(t, "warn", Event{Action: "restart"}.Level())
	assert.Equal(t, "error", Event{
		Action: "health_status: unhealthy",
		Actor:  EventActor{Attributes: map[string]string{"health_status": "unhealthy"}},
	}.Level())
	assert.Equal(t, "info", Event{
		Action: "health_status: healthy",
		Actor:  EventActor{Attributes: map[string]string{"health_status": "healthy"}},
	}.Level())
	assert.Equal(t, "info", Event{Action: "start"}.Level())
}

func TestEventNameAndSummary(t *testing.T) {
	ev := Event{
		Type:   "container",
		Action: "die",
		TimeNs: 1700000000123456789,
		Actor: EventActor{
			ID:         "3f5c1a9",
			Attributes: map[string]string{"name": "api", "image": "nginx:1.25", "exitCode": "137"},
		},
	}

	assert.Equal(t, "api", ev.Name())
	code, ok := ev.ExitCode()
	require.True(t, ok)
	assert.Equal(t, 137, code)

	sum := ev.Summary()
	assert.Equal(t, "die", sum["event"])
	assert.Equal(t, "api", sum["container"])
	assert.Equal(t, "nginx:1.25", sum["image"])
	assert.Equal(t, 137, sum["exitCode"])
	assert.Contains(t, sum["time"], "2023-11-14")
}

func TestEventFallbacks(t *testing.T) {
	ev := Event{Actor: EventActor{ID: "abc"}}
	assert.Equal(t, "abc", ev.Name(), "falls back to the actor id when no name attribute")
	_, ok := ev.ExitCode()
	assert.False(t, ok)
	assert.False(t, ev.Timestamp().IsZero(), "missing timestamps fall back to now")
}
