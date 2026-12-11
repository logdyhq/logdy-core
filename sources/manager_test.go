package sources

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// collectMessages drains the channel into a slice until idle.
func collectMessages(t *testing.T, ch chan models.Message, want int) []models.Message {
	t.Helper()
	var out []models.Message
	deadline := time.After(5 * time.Second)
	for len(out) < want {
		select {
		case msg := <-ch:
			out = append(out, msg)
		case <-deadline:
			t.Fatalf("timed out waiting for %d messages, got %d", want, len(out))
		}
	}
	return out
}

func TestJournalLine(t *testing.T) {
	raw := `{"__REALTIME_TIMESTAMP":"1700000000123456","PRIORITY":"3","_SYSTEMD_UNIT":"nginx.service","SYSLOG_IDENTIFIER":"nginx","MESSAGE":"upstream timed out"}`
	ev := journalLine(raw)

	assert.Equal(t, "upstream timed out", ev.raw)
	require.True(t, ev.tsOK)
	assert.Equal(t, time.UnixMicro(1700000000123456), ev.ts)
	assert.Equal(t, "nginx.service", ev.fields["_SYSTEMD_UNIT"])
	assert.Equal(t, "err", ev.fields["severity"], "PRIORITY 3 maps to err")

	// Not JSON at all: passes through untouched.
	ev = journalLine("plain line")
	assert.Equal(t, "plain line", ev.raw)
	assert.Nil(t, ev.fields)
}

// The full attach path: tail a file, parse it, label it, produce it.
func TestManagerAttachTailProducesLabeledMessages(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "api-out.log")
	require.NoError(t, os.WriteFile(logFile, []byte("old line\n"), 0644))

	descYaml := `
source: pm2
description: test pm2
detect:
  - dir: ` + dir + `
read:
  type: tail
  truncate: true
  full_read: true
  paths: ["` + dir + `/*-out.log", "` + dir + `/*-error.log"]
parse:
  type: plain
  file_pattern: '^(?P<app>.+?)-(?P<stream>out|error)\.log$'
map:
  source: pm2
  service: "{app}"
  level:
    from: stream
    error: error
    out: info
    default: info
`
	d, err := ParseDescriptor([]byte(descYaml))
	require.NoError(t, err)
	reg2 := &Registry{byName: map[string]*Descriptor{"pm2": d}, order: []string{"pm2"}, overridden: map[string]string{}}

	ch := make(chan models.Message, 16)
	mgr := NewManager(ch, reg2)

	info, err := mgr.Attach("pm2")
	require.NoError(t, err)
	// The raw glob stays in the path list: the tailer re-expands it so files
	// created later are picked up too.
	require.Contains(t, info.Paths, filepath.Join(dir, "*-out.log"))

	defer mgr.Close()

	msgs := collectMessages(t, ch, 1)
	require.Len(t, msgs, 1)
	assert.Equal(t, "old line", msgs[0].Content)
	assert.Equal(t, "pm2", msgs[0].Origin.Source)
	assert.Equal(t, "api", msgs[0].Origin.Service)
	assert.Equal(t, "info", msgs[0].Origin.Level)
	assert.Equal(t, models.MessageTypeStdout, msgs[0].Mtype)

	// Append a line to the error stream of another app: error level routes to
	// stderr and the app name comes from the file name.
	errFile := filepath.Join(dir, "worker-error.log")
	require.NoError(t, os.WriteFile(errFile, []byte("boom\n"), 0644))
	msgs = collectMessages(t, ch, 1)
	require.Len(t, msgs, 1)
	assert.Equal(t, "boom", msgs[0].Content)
	assert.Equal(t, "worker", msgs[0].Origin.Service)
	assert.Equal(t, "error", msgs[0].Origin.Level)
	assert.Equal(t, models.MessageTypeStderr, msgs[0].Mtype)

	// Double attach is refused.
	_, err = mgr.Attach("pm2")
	assert.Error(t, err)
	assert.True(t, mgr.Attached("pm2"))

	assert.True(t, mgr.Detach("pm2"))
	assert.False(t, mgr.Attached("pm2"))
	assert.False(t, mgr.Detach("pm2"))
}

func TestManagerAttachErrors(t *testing.T) {
	reg, err := LoadDirOnly(t.TempDir())
	require.NoError(t, err)
	mgr := NewManager(make(chan models.Message, 1), reg)

	_, err = mgr.Attach("nope")
	assert.Error(t, err)

	// Stream sources belong to their runtime integration.
	reg2 := &Registry{
		byName: map[string]*Descriptor{"docker": {
			Source: "docker",
			Detect: []Probe{{Socket: "/var/run/docker.sock"}},
			Read:   ReadSpec{Type: ReadStream, Stream: "docker"},
			Parse:  ParseSpec{Type: ParsePlain},
			Map:    MapSpec{Source: "docker"},
		}},
		order:      []string{"docker"},
		overridden: map[string]string{},
	}
	mgr2 := NewManager(make(chan models.Message, 1), reg2)
	_, err = mgr2.Attach("docker")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "runtime integration")
}
