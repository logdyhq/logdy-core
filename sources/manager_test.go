package sources

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/contentstore"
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

// journalctl writes a message that isn't printable UTF-8 as an array of bytes.
func TestJournalLineBytes(t *testing.T) {
	ev := journalLine(`{"MESSAGE":[27,91,51,50,109,73,78,70,79,27,91,48,109,32,111,107]}`)
	assert.Equal(t, "\x1b[32mINFO\x1b[0m ok", ev.raw)

	for _, value := range []string{`[256]`, `[-1]`, `[1.5]`, `["a","b"]`} {
		ev = journalLine(`{"MESSAGE":` + value + `}`)
		assert.Equal(t, value, ev.raw, "not a list of bytes")
	}
}

func TestJournalArgs(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  *run
		want string
	}{
		{"follow", &run{follow: true}, "-n 0 -f"},
		{"load and follow", &run{follow: true, fullRead: true}, "-n all -f"},
		{"last entries and follow", &run{follow: true, tailLines: 5}, "-n 5 -f"},
		{"load", &run{fullRead: true}, "-n all"},
		{"last entries", &run{tailLines: 5}, "-n 5"},
		{"units", &run{follow: true, units: []string{"a.service", "b.service"}}, "-n 0 -f -u a.service -u b.service"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.run.desc = &Descriptor{}
			assert.Equal(t, "-o json --no-pager --all "+tc.want, strings.Join(tc.run.journalArgs(), " "))
		})
	}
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

// covBRegistry wraps one descriptor in a registry for tests that do not need
// the embedded set.
func covBRegistry(d *Descriptor) *Registry {
	return &Registry{
		byName:     map[string]*Descriptor{d.Source: d},
		order:      []string{d.Source},
		overridden: map[string]string{},
	}
}

// covBExecutable writes an executable script for a PATH-injected fake tool.
func covBExecutable(t *testing.T, dir, name, script string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(p, []byte(script), 0755))
	return p
}

func TestLoadProgressAggregatesRuns(t *testing.T) {
	mgr := NewManager(make(chan models.Message, 1), nil)
	mk := func(lines, total uint64, follow, done bool) *run {
		r := &run{desc: &Descriptor{Source: "s"}, follow: follow}
		r.lines.Store(lines)
		r.totalLines.Store(total)
		r.done.Store(done)
		return r
	}

	// backfill: counted more lines than read; snapshot: not done yet; follow:
	// caught up and still following; finished: a done snapshot.
	mgr.runs = map[string]*run{
		"backfill": mk(3, 10, true, false),
		"snapshot": mk(5, 5, false, false),
		"follow":   mk(5, 5, true, false),
		"finished": mk(0, 0, false, true),
	}
	assert.Equal(t, LoadProgress{Lines: 13, Total: 20, Loading: true}, mgr.LoadProgress())

	// Nothing is loading once every snapshot is done and every follower has
	// caught up with its counted total.
	mgr.runs = map[string]*run{
		"follow":   mk(5, 5, true, true),
		"finished": mk(1, 1, false, true),
	}
	assert.Equal(t, LoadProgress{Lines: 6, Total: 6, Loading: false}, mgr.LoadProgress())

	mgr.runs = map[string]*run{}
	assert.Equal(t, LoadProgress{}, mgr.LoadProgress())
}

func TestFieldStatsMergesItems(t *testing.T) {
	mgr := NewManager(make(chan models.Message, 1), nil)

	// a has three distinct values of v (fills the sample cap on its own) and
	// d1's three distinct values; b has d1's one value and d2's three distinct
	// values — whichever order the map is merged in, one field's Distinct
	// grows, so the max-Distinct path is deterministic.
	for _, f := range []map[string]string{
		{"v": "a1", "k": "1", "d1": "x", "d2": "x"},
		{"v": "a2", "k": "1", "d1": "y"},
		{"v": "a3", "k": "1", "d1": "z"},
	} {
		mgr.observeFields("src", "a", f)
	}
	for _, f := range []map[string]string{
		{"v": "b1", "k": "text", "d1": "x", "d2": "x"},
		{"d2": "y"},
		{"d2": "z"},
	} {
		mgr.observeFields("src", "b", f)
	}

	all := mgr.FieldStats("src", "")
	assert.EqualValues(t, 6, all.Records)
	paths := make([]string, 0, len(all.Fields))
	for _, f := range all.Fields {
		paths = append(paths, f.Path)
	}
	assert.Equal(t, []string{"d1", "d2", "k", "v"}, paths, "fields sort by presence, then path")

	find := func(stats FieldStats, path string) (FieldStat, bool) {
		for _, f := range stats.Fields {
			if f.Path == path {
				return f, true
			}
		}
		return FieldStat{}, false
	}

	v, ok := find(all, "v")
	require.True(t, ok)
	assert.Equal(t, "text", v.Kind)
	assert.Len(t, v.Samples, fieldSampleCap, "merged samples stay capped")
	assert.EqualValues(t, 3, v.Distinct)

	k, ok := find(all, "k")
	require.True(t, ok)
	assert.Equal(t, "mixed", k.Kind, "number in one item, text in another")
	assert.EqualValues(t, 4, k.Count)

	d1, ok := find(all, "d1")
	require.True(t, ok)
	assert.EqualValues(t, 3, d1.Distinct)
	d2, ok := find(all, "d2")
	require.True(t, ok)
	assert.EqualValues(t, 3, d2.Distinct)

	// Item filtering: one item's inventory, and unknown pairs are empty.
	aOnly := mgr.FieldStats("src", "a")
	assert.EqualValues(t, 3, aOnly.Records)
	_, hasOnlyB := find(aOnly, "onlyB")
	assert.False(t, hasOnlyB)
	assert.Len(t, aOnly.Fields, 4)

	bOnly := mgr.FieldStats("src", "b")
	assert.EqualValues(t, 3, bOnly.Records)
	assert.Len(t, bOnly.Fields, 4)

	assert.Empty(t, mgr.FieldStats("other", "").Fields)
	assert.Empty(t, mgr.FieldStats("src", "missing").Fields)
}

// Resolve steps produce paths that attach uses directly (deduplicated with the
// static read.paths).
func TestManagerAttachResolvedPaths(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(logFile, []byte("resolved line\n"), 0644))

	d, err := ParseDescriptor([]byte(`
source: resolved
detect: [{dir: ` + dir + `}]
resolve:
  - files: "` + filepath.Join(dir, "*.log") + `"
read: {type: tail}
parse: {type: plain}
`))
	require.NoError(t, err)

	ch := make(chan models.Message, 8)
	mgr := NewManager(ch, covBRegistry(d))
	defer mgr.Close()

	info, err := mgr.AttachItems("resolved", nil, false)
	require.NoError(t, err)
	assert.Contains(t, info.Paths, logFile)

	msgs := collectMessages(t, ch, 1)
	assert.Equal(t, "resolved line", msgs[0].Content)
}

func TestManagerAttachRejectsNoResolvedPaths(t *testing.T) {
	dir := t.TempDir()
	d, err := ParseDescriptor([]byte(`
source: empty
detect: [{dir: ` + dir + `}]
resolve:
  - files: "` + filepath.Join(dir, "no-such-*.log") + `"
read: {type: tail}
parse: {type: plain}
`))
	require.NoError(t, err)

	mgr := NewManager(make(chan models.Message, 1), covBRegistry(d))
	_, err = mgr.Attach("empty")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "resolved no log paths")
}

// A picked file that vanishes between detection and the stat must be reported
// as missing, not tailed blindly. The resolve run step removes the file after
// the detection listed it.
func TestManagerAttachRejectsPickedFileThatVanished(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh and rm")
	}
	dir := t.TempDir()
	logFile := filepath.Join(dir, "vanish.log")
	require.NoError(t, os.WriteFile(logFile, []byte("x\n"), 0644))

	d, err := ParseDescriptor([]byte(`
source: vanish
detect: [{dir: ` + dir + `}]
resolve:
  - run: "rm -f '` + logFile + `'"
read:
  type: tail
  paths: ["` + logFile + `"]
parse: {type: plain}
`))
	require.NoError(t, err)

	mgr := NewManager(make(chan models.Message, 1), covBRegistry(d))
	_, err = mgr.AttachItems("vanish", []string{logFile}, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no such file")
	assert.False(t, mgr.Attached("vanish"))
}

// A descriptor whose parser cannot compile falls back to raw lines instead of
// leaving the source unreadable.
func TestManagerAttachParserFailureFallsBackToRaw(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "raw.log")
	require.NoError(t, os.WriteFile(logFile, []byte("raw text\n"), 0644))

	// Deliberately bypass Validate: a descriptor loaded from disk cannot have
	// a bad regex, but the runtime fallback must still hold.
	d := &Descriptor{
		Source: "badparse",
		Detect: []Probe{{Dir: dir}},
		Read:   ReadSpec{Type: ReadTail, Paths: []string{logFile}, FullRead: true},
		Parse:  ParseSpec{Type: ParseRegex, Pattern: "("},
		Map:    MapSpec{Source: "badparse"},
	}

	ch := make(chan models.Message, 4)
	mgr := NewManager(ch, covBRegistry(d))
	defer mgr.Close()

	_, err := mgr.AttachItems("badparse", nil, false)
	require.NoError(t, err)
	msgs := collectMessages(t, ch, 1)
	assert.Equal(t, "raw text", msgs[0].Content, "unparseable parser still delivers the raw line")
}

func TestManagerAttachUnsupportedReadType(t *testing.T) {
	d := &Descriptor{
		Source: "unsupported",
		Read:   ReadSpec{Type: ReadType("bogus")},
		Parse:  ParseSpec{Type: ParsePlain},
		Map:    MapSpec{Source: "unsupported"},
	}
	mgr := NewManager(make(chan models.Message, 1), covBRegistry(d))

	info, err := mgr.Attach("unsupported")
	require.Error(t, err)
	assert.Nil(t, info)
	assert.Contains(t, err.Error(), "unsupported read type")
	assert.False(t, mgr.Attached("unsupported"))
}

// A push source that cannot start its listener is detached again and stops
// occupying the source name.
func TestManagerAttachPushUnknownProtocolDetaches(t *testing.T) {
	d, err := ParseDescriptor([]byte(`
source: badpush
read: {type: push, push: nope}
parse: {type: plain}
`))
	require.NoError(t, err)

	mgr := NewManager(make(chan models.Message, 1), covBRegistry(d))
	info, err := mgr.Attach("badpush")
	require.NoError(t, err)
	require.NotNil(t, info)

	require.Eventually(t, func() bool {
		return !mgr.Attached("badpush")
	}, 5*time.Second, 10*time.Millisecond, "the failed push listener detaches its source")
}

func TestManagerAttachExecReadsNonEmptyLines(t *testing.T) {
	d, err := ParseDescriptor([]byte(`
source: execsrc
detect: [{cmd: sh}]
read:
  type: exec
  cmd: "printf 'alpha\\n\\nbeta\\n'"
parse: {type: plain}
`))
	require.NoError(t, err)

	ch := make(chan models.Message, 8)
	mgr := NewManager(ch, covBRegistry(d))
	defer mgr.Close()

	_, err = mgr.Attach("execsrc")
	require.NoError(t, err)

	msgs := collectMessages(t, ch, 2)
	assert.Equal(t, "alpha", msgs[0].Content)
	assert.Equal(t, "beta", msgs[1].Content)
	assert.Equal(t, "execsrc", msgs[0].Origin.Source)
}

// commandStream's failures are logged, never fatal: a bad command must leave
// the manager running and must skip blank output lines.
func TestCommandStreamErrorPaths(t *testing.T) {
	newRun := func() (*Manager, *run) {
		d := &Descriptor{Source: "cmdstream", Map: MapSpec{Source: "cmdstream"}}
		return NewManager(make(chan models.Message, 4), nil), covBRun(d, parsePlain)
	}

	t.Run("stdout already set", func(t *testing.T) {
		mgr, r := newRun()
		cmd := exec.Command("sh", "-c", "echo hi")
		cmd.Stdout = io.Discard // forces StdoutPipe to fail before Start
		r.commandStream(context.Background(), mgr, cmd, func(string) lineEvent {
			t.Fatal("no line may be adapted when the pipe cannot be opened")
			return lineEvent{}
		})
	})

	t.Run("start failure", func(t *testing.T) {
		mgr, r := newRun()
		cmd := exec.CommandContext(context.Background(), "logdy-definitely-not-a-command-xyz")
		r.commandStream(context.Background(), mgr, cmd, func(string) lineEvent {
			t.Fatal("no line may be adapted when the command cannot start")
			return lineEvent{}
		})
	})

	t.Run("non-zero exit and blank lines", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("needs sh")
		}
		mgr, r := newRun()
		cmd := exec.CommandContext(context.Background(), "sh", "-c", "printf 'ok\\n\\n'; exit 3")
		var got []string
		r.commandStream(context.Background(), mgr, cmd, func(line string) lineEvent {
			got = append(got, line)
			return lineEvent{raw: line}
		})
		assert.Equal(t, []string{"ok"}, got, "blank lines are skipped")
		require.Len(t, mgr.ch, 1)
		assert.Equal(t, "ok", (<-mgr.ch).Content)
	})

	t.Run("a very long line", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("needs sh")
		}
		mgr, r := newRun()
		cmd := exec.CommandContext(context.Background(), "sh", "-c", "head -c 5000000 /dev/zero | tr '\\0' x; printf '\\nnext\\n'")
		var got []int
		r.commandStream(context.Background(), mgr, cmd, func(line string) lineEvent {
			got = append(got, len(line))
			return lineEvent{raw: line}
		})
		assert.Equal(t, []int{5000000, len("next")}, got)
	})
}

// A push source attached through the manager binds its listener, adopts the
// bound address as its path, and feeds received records into the pipeline.
func TestManagerPushLoopOTLPRoundTrip(t *testing.T) {
	d, err := ParseDescriptor([]byte(`
source: otlpsrc
read: {type: push, push: otlp, push_addr: "127.0.0.1:0"}
parse: {type: plain}
map: {source: otlpsrc}
`))
	require.NoError(t, err)

	ch := make(chan models.Message, 8)
	mgr := NewManager(ch, covBRegistry(d))
	defer mgr.Close()

	info, err := mgr.Attach("otlpsrc")
	require.NoError(t, err)
	require.NotNil(t, info)

	var addr string
	require.Eventually(t, func() bool {
		atts := mgr.Attachments()
		if len(atts) != 1 || len(atts[0].Paths) != 1 {
			return false
		}
		if !strings.HasPrefix(atts[0].Paths[0], "otlp ") {
			return false
		}
		addr = strings.TrimPrefix(atts[0].Paths[0], "otlp ")
		return true
	}, 5*time.Second, 10*time.Millisecond, "the push source reports its bound address")

	body := `{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"api"}}]},"scopeLogs":[{"logRecords":[{"timeUnixNano":"1700000000000000000","severityText":"ERROR","body":{"stringValue":"hello push"}}]}]}]}`
	resp, err := http.Post("http://"+addr+"/v1/logs", "application/json", bytes.NewReader([]byte(body)))
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	msgs := collectMessages(t, ch, 1)
	assert.Contains(t, msgs[0].Content, "hello push")
	assert.Equal(t, "otlpsrc", msgs[0].Origin.Source)
}

// The journal reader runs `journalctl -o json`, turns each entry into fields
// plus its message, stamps severity/container metadata, and inventories the
// fields per systemd unit.
func TestManagerJournalIntegration(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	require.NoError(t, os.Mkdir(bin, 0755))
	line1 := `{"__REALTIME_TIMESTAMP":"1700000000123456","PRIORITY":"3","_SYSTEMD_UNIT":"nginx.service","SYSLOG_IDENTIFIER":"nginx","MESSAGE":"upstream timed out","CONTAINER_NAME":"web","CONTAINER_ID":"abc","N":5,"B":true,"ARR":[1,2]}`
	line2 := `{"_SYSTEMD_UNIT":"nginx.service","PRIORITY":"6","MESSAGE":"second"}`
	covBExecutable(t, bin, "journalctl", "#!/bin/sh\nprintf '%s\\n' '"+line1+"' '"+line2+"'\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	probe := filepath.Join(dir, "probe")
	require.NoError(t, os.WriteFile(probe, []byte("x"), 0644))

	d, err := ParseDescriptor([]byte(`
source: jtest
detect: [{file: ` + probe + `}]
read: {type: journal, unit: nginx.service}
parse: {type: plain}
map:
  source: journald
  service: "{_SYSTEMD_UNIT}"
  level:
    from: severity
    err: error
    info: info
    default: info
`))
	require.NoError(t, err)

	ch := make(chan models.Message, 8)
	mgr := NewManager(ch, covBRegistry(d))
	defer mgr.Close()

	_, err = mgr.Attach("jtest")
	require.NoError(t, err)

	msgs := collectMessages(t, ch, 2)
	assert.Equal(t, "upstream timed out", msgs[0].Content)
	assert.Equal(t, "journald", msgs[0].Origin.Source)
	assert.Equal(t, "nginx.service", msgs[0].Origin.Service)
	assert.Equal(t, "error", msgs[0].Origin.Level)
	assert.Equal(t, "web", msgs[0].Origin.Container)
	assert.Equal(t, "abc", msgs[0].Origin.ContainerId)
	assert.Equal(t, models.MessageTypeStderr, msgs[0].Mtype)
	assert.Equal(t, time.UnixMicro(1700000000123456).UnixMilli(), msgs[0].Ts,
		"the journal entry's __REALTIME_TIMESTAMP is the record time")

	assert.Equal(t, "second", msgs[1].Content)
	assert.Equal(t, "info", msgs[1].Origin.Level)
	assert.Equal(t, models.MessageTypeStdout, msgs[1].Mtype)

	stats := mgr.FieldStats("jtest", "nginx.service")
	assert.EqualValues(t, 2, stats.Records, "journal records are inventoried by unit")
	find := func(path string) (FieldStat, bool) {
		for _, f := range stats.Fields {
			if f.Path == path {
				return f, true
			}
		}
		return FieldStat{}, false
	}
	n, ok := find("N")
	require.True(t, ok)
	assert.Equal(t, "number", n.Kind)
	assert.Contains(t, n.Samples, "5")
	b, ok := find("B")
	require.True(t, ok)
	assert.Equal(t, "bool", b.Kind)
	arr, ok := find("ARR")
	require.True(t, ok)
	assert.Equal(t, "json", arr.Kind)
	sev, ok := find("severity")
	require.True(t, ok)
	assert.ElementsMatch(t, []string{"err", "info"}, sev.Samples)
	assert.EqualValues(t, 2, sev.Distinct)

	// The whole-source view merges the unit's inventory.
	assert.EqualValues(t, 2, mgr.FieldStats("jtest", "").Records)
}

// Picking a journal unit restricts the read to that unit, and a pick that
// contains no unit is rejected.
func TestManagerJournalPickedUnits(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	require.NoError(t, os.Mkdir(bin, 0755))
	covBExecutable(t, bin, "systemctl", "#!/bin/sh\nprintf '%s\\n' 'nginx.service loaded active running nginx' 'weird/unit.service loaded active running weird'\n")
	covBExecutable(t, bin, "journalctl", "#!/bin/sh\nprintf '%s\\n' '{\"MESSAGE\":\"picked\",\"PRIORITY\":\"6\",\"_SYSTEMD_UNIT\":\"nginx.service\"}'\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// The unit listing is process-cached; reset it so the fake systemctl is
	// consulted, and restore the previous cache afterwards for other tests.
	unitsMu.Lock()
	oldCached, oldAt := unitsCached, unitsAt
	unitsCached = nil
	unitsMu.Unlock()
	t.Cleanup(func() {
		unitsMu.Lock()
		unitsCached, unitsAt = oldCached, oldAt
		unitsMu.Unlock()
	})

	probe := filepath.Join(dir, "probe")
	require.NoError(t, os.WriteFile(probe, []byte("x"), 0644))
	d, err := ParseDescriptor([]byte(`
source: jpicked
detect: [{file: ` + probe + `}]
read: {type: journal}
parse: {type: plain}
`))
	require.NoError(t, err)

	ch := make(chan models.Message, 8)
	mgr := NewManager(ch, covBRegistry(d))
	defer mgr.Close()

	info, err := mgr.AttachItems("jpicked", []string{"nginx.service"}, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"nginx.service"}, info.Items)

	msgs := collectMessages(t, ch, 1)
	assert.Equal(t, "picked", msgs[0].Content)
	assert.Equal(t, "jpicked", msgs[0].Origin.Source)
	assert.True(t, mgr.Detach("jpicked"))

	// An item id containing a path separator is a file pick, never a unit.
	_, err = mgr.AttachItems("jpicked", []string{"weird/unit.service"}, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "none of the picked items is a unit")
}

func TestCountFileLinesWithoutTrailingNewline(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "no-newline.log")
	require.NoError(t, os.WriteFile(path, []byte("one\ntwo"), 0644))
	assert.EqualValues(t, 2, countFileLines(path), "the unterminated last line still counts")
	assert.EqualValues(t, 0, countFileLines(filepath.Join(dir, "missing.log")))
}

// The ingestion bookkeeping: one announce per file, nothing for pathless
// records, and the "still being written" deferral until the force report.
func TestNoteIngestedAndReportIngested(t *testing.T) {
	r := &run{desc: &Descriptor{Source: "ingest"}}
	r.noteIngested("") // no file to track (exec/stream/push)
	path := filepath.Join("var", "log", "app.log")
	r.noteIngested(path)
	r.noteIngested(path)

	r.reportIngested(false) // recent lines: not reported yet
	r.ingestMu.Lock()
	f := r.ingest[path]
	lines, reported := f.lines, f.reported
	r.ingestMu.Unlock()
	assert.Equal(t, 2, lines)
	assert.False(t, reported, "a file that just produced a line is not drained yet")

	r.reportIngested(true) // a finished load reports everything left
	r.ingestMu.Lock()
	reported = r.ingest[path].reported
	r.ingestMu.Unlock()
	assert.True(t, reported)

	r.reportIngested(false) // already reported: nothing changes
	r.ingestMu.Lock()
	assert.True(t, r.ingest[path].reported)
	r.ingestMu.Unlock()
}

func TestAttachmentsSortAndDetachAll(t *testing.T) {
	mgr := NewManager(make(chan models.Message, 1), nil)
	canceled := map[string]int{}
	mk := func(name string) *run {
		return &run{
			desc:   &Descriptor{Source: name, Read: ReadSpec{Type: ReadTail}},
			cancel: func() { canceled[name]++ },
		}
	}
	mgr.runs = map[string]*run{"zeta": mk("zeta"), "alpha": mk("alpha")}

	atts := mgr.Attachments()
	require.Len(t, atts, 2)
	assert.Equal(t, "alpha", atts[0].Source)
	assert.Equal(t, "zeta", atts[1].Source)

	mgr.DetachAll()
	assert.Equal(t, map[string]int{"alpha": 1, "zeta": 1}, canceled)
	assert.Empty(t, mgr.Attachments())

	mgr.DetachAll() // nothing left: no panic, no extra cancels
	assert.Equal(t, map[string]int{"alpha": 1, "zeta": 1}, canceled)
}

func TestManagerRegistryAndDetect(t *testing.T) {
	dir := t.TempDir()
	probe := filepath.Join(dir, "probe")
	require.NoError(t, os.WriteFile(probe, []byte("x"), 0644))
	d, err := ParseDescriptor([]byte(`
source: mgrsrc
description: manager wrapper test
detect: [{file: ` + probe + `}]
read: {type: tail, paths: ["` + filepath.Join(dir, "*.log") + `"]}
parse: {type: plain}
`))
	require.NoError(t, err)
	reg := covBRegistry(d)
	mgr := NewManager(make(chan models.Message, 1), reg)

	assert.Same(t, reg, mgr.Registry())
	dets := mgr.Detect()
	require.Len(t, dets, 1)
	assert.Equal(t, "mgrsrc", dets[0].Source)
	assert.True(t, dets[0].Matched)
}

// handleLine releases parser-pooled fields, merges reader fields under the
// parsed ones, extracts filename fields, honors timestamp precedence, keys the
// field inventory by unit when there is no path, and propagates container
// metadata to the record origin.
func TestHandleLineFieldAndOriginPaths(t *testing.T) {
	t.Run("Free releases parser fields", func(t *testing.T) {
		ch := make(chan models.Message, 4)
		mgr := NewManager(ch, nil)
		d := &Descriptor{Source: "free", Map: MapSpec{Source: "free"}}
		freed := false
		fields := map[string]string{"k": "v"}
		r := covBRun(d, func(string) ParsedLine {
			return ParsedLine{Fields: fields, Free: func(f map[string]string) {
				freed = true
				delete(f, "k")
			}}
		})
		r.handleLine(mgr, lineEvent{raw: "raw line"})
		assert.True(t, freed, "the parser's Free must run once the record is produced")
		assert.Empty(t, fields)
		assert.Equal(t, "raw line", (<-ch).Content)
	})

	t.Run("reader fields merge under parsed fields", func(t *testing.T) {
		ch := make(chan models.Message, 4)
		mgr := NewManager(ch, nil)
		d := &Descriptor{
			Source: "merge",
			Map: MapSpec{
				Source:  "merge",
				Service: "{svc}",
				Level:   LevelSpec{From: "level", Rules: map[string]string{"parsed": "error", "reader": "warn"}},
			},
		}
		r := covBRun(d, func(string) ParsedLine {
			return ParsedLine{
				Content: "shown",
				Fields:  map[string]string{"level": "parsed", "svc": "api", "fromparser": "p"},
			}
		})
		r.handleLine(mgr, lineEvent{raw: "raw", fields: map[string]string{
			"level": "reader", "svc": "reader-svc", "readerOnly": "r",
		}})

		msg := <-ch
		assert.Equal(t, "shown", msg.Content)
		assert.Equal(t, "api", msg.Origin.Service, "the parsed field wins over the reader field")
		assert.Equal(t, "error", msg.Origin.Level)

		stats := mgr.FieldStats("merge", "")
		assert.EqualValues(t, 1, stats.Records)
		find := func(path string) (FieldStat, bool) {
			for _, f := range stats.Fields {
				if f.Path == path {
					return f, true
				}
			}
			return FieldStat{}, false
		}
		level, ok := find("level")
		require.True(t, ok)
		assert.Equal(t, []string{"parsed"}, level.Samples)
		readerOnly, ok := find("readerOnly")
		require.True(t, ok)
		assert.Equal(t, []string{"r"}, readerOnly.Samples)
	})

	t.Run("file pattern labels and explicit fields", func(t *testing.T) {
		ch := make(chan models.Message, 4)
		mgr := NewManager(ch, nil)
		d := &Descriptor{
			Source: "pm",
			Parse: ParseSpec{
				Type:        ParsePlain,
				FilePattern: `^(?P<app>.+?)-(?P<stream>out|error)\.log$`,
			},
			Map: MapSpec{
				Source:  "pm",
				Service: "{app}",
				Level:   LevelSpec{From: "stream", Rules: map[string]string{"out": "info", "error": "error"}},
			},
		}
		r := covBRun(d, func(line string) ParsedLine {
			if line == "explicit" {
				return ParsedLine{Fields: map[string]string{"app": "explicit"}}
			}
			return ParsedLine{}
		})
		r.handleLine(mgr, lineEvent{raw: "plain", path: "/var/log/api-out.log"})
		r.handleLine(mgr, lineEvent{raw: "explicit", path: "/var/log/api-error.log"})

		msg := <-ch
		assert.Equal(t, "api", msg.Origin.Service)
		assert.Equal(t, "info", msg.Origin.Level)
		assert.Equal(t, "/var/log/api-out.log", msg.Origin.File)

		msg = <-ch
		assert.Equal(t, "explicit", msg.Origin.Service, "an explicit line field wins over the filename")
		assert.Equal(t, "error", msg.Origin.Level)
	})

	t.Run("timestamp precedence", func(t *testing.T) {
		ch := make(chan models.Message, 4)
		mgr := NewManager(ch, nil)
		d := &Descriptor{Source: "ts", Map: MapSpec{Source: "ts"}}
		readerTs := time.Unix(100, 0)
		parsedTs := time.Unix(200, 0)
		r := covBRun(d, func(line string) ParsedLine {
			if line == "parser" {
				return ParsedLine{Ts: parsedTs, TsOK: true}
			}
			return ParsedLine{}
		})
		before := time.Now().UnixMilli()
		r.handleLine(mgr, lineEvent{raw: "reader", ts: readerTs, tsOK: true})
		r.handleLine(mgr, lineEvent{raw: "parser", ts: readerTs, tsOK: true})
		r.handleLine(mgr, lineEvent{raw: "now"})
		after := time.Now().UnixMilli()

		msg := <-ch
		assert.Equal(t, readerTs.UnixMilli(), msg.Ts, "the reader's timestamp is used when the parser has none")
		msg = <-ch
		assert.Equal(t, parsedTs.UnixMilli(), msg.Ts, "a parsed timestamp wins over the reader's")
		msg = <-ch
		assert.GreaterOrEqual(t, msg.Ts, before)
		assert.LessOrEqual(t, msg.Ts, after)
	})

	t.Run("unit keyed inventory and container origin", func(t *testing.T) {
		ch := make(chan models.Message, 4)
		mgr := NewManager(ch, nil)
		d := &Descriptor{Source: "unit", Map: MapSpec{Source: "unit"}}
		r := covBRun(d, func(string) ParsedLine {
			return ParsedLine{Fields: map[string]string{
				"_SYSTEMD_UNIT":  "web.service",
				"foo":            "bar",
				"CONTAINER_NAME": "web",
				"CONTAINER_ID":   "cid",
			}}
		})
		r.handleLine(mgr, lineEvent{raw: "x"})
		msg := <-ch
		assert.Equal(t, "web", msg.Origin.Container)
		assert.Equal(t, "cid", msg.Origin.ContainerId)

		stats := mgr.FieldStats("unit", "web.service")
		assert.EqualValues(t, 1, stats.Records)
		found := false
		for _, f := range stats.Fields {
			if f.Path == "foo" {
				found = true
				assert.Equal(t, []string{"bar"}, f.Samples)
			}
		}
		assert.True(t, found, "records without a path are inventoried by _SYSTEMD_UNIT")
		assert.EqualValues(t, 1, mgr.FieldStats("unit", "").Records)
	})
}

// A line whose bytes are still pinned is referenced in place; when the parser
// rewrites the content the pin is released and the record carries a copy.
func TestHandleLineSourceReferences(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pinned.log")
	require.NoError(t, os.WriteFile(path, []byte("hello\n"), 0644))
	pins := contentstore.NewSources()
	id, ok := pins.Pin(path, nil)
	require.True(t, ok)
	require.NotZero(t, id)
	ref := models.ContentRef{Seg: -int32(id), Off: 0, Len: 5}

	ch := make(chan models.Message, 4)
	mgr := NewManager(ch, nil)
	mgr.Sources = pins
	d := &Descriptor{Source: "ref", Map: MapSpec{Source: "ref"}}

	r := covBRun(d, parsePlain)
	r.handleLine(mgr, lineEvent{raw: "hello", path: path, srcRef: ref})
	msg := <-ch
	assert.Equal(t, ref, msg.ContentRef, "an unchanged line stays referenced in place")
	assert.Equal(t, 1, pins.Pins())

	rewritten := covBRun(d, func(string) ParsedLine {
		return ParsedLine{Content: "rewritten"}
	})
	rewritten.handleLine(mgr, lineEvent{raw: "hello", path: path, srcRef: ref})
	msg = <-ch
	assert.Equal(t, "rewritten", msg.Content)
	assert.Equal(t, models.ContentRef{}, msg.ContentRef, "a rewritten line is copied into the record")
	assert.Equal(t, 0, pins.Pins(), "the unused pin is released")
}

// journalLine stringifies non-string JSON values and flattens a non-string
// MESSAGE, and only maps known priorities.
func TestJournalLineValueShapes(t *testing.T) {
	ev := journalLine(`{"MESSAGE":{"code":500},"N":5,"B":true,"ARR":[1,2],"PRIORITY":"9"}`)
	assert.Equal(t, `{"code":500}`, ev.raw)
	assert.Equal(t, "5", ev.fields["N"])
	assert.Equal(t, "true", ev.fields["B"])
	assert.Equal(t, "[1,2]", ev.fields["ARR"])
	assert.NotContains(t, ev.fields, "severity", "out-of-range PRIORITY has no severity name")

	ev = journalLine(`{"MESSAGE":123}`)
	assert.Equal(t, "123", ev.raw)

	ev = journalLine(`{"MESSAGE":null}`)
	assert.Equal(t, `{"MESSAGE":null}`, ev.raw)
}

// covBRun builds a run around a descriptor and parser without starting a
// reader goroutine, for direct handleLine tests.
func covBRun(d *Descriptor, parser LineParser) *run {
	r := &run{desc: d, parser: parser, labeler: NewLabeler(d.Map)}
	if d.Parse.FilePattern != "" {
		if re, err := regexp.Compile(d.Parse.FilePattern); err == nil {
			r.fileRe = re
		}
	}
	return r
}

// A tail-lines attach loads the last N lines of the existing files and keeps
// following from there (issue #93).
func TestManagerAttachTailLines(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(logFile, []byte("l1\nl2\nl3\nl4\nl5\n"), 0644))

	d, err := ParseDescriptor([]byte(`
source: tailed
detect: [{dir: ` + dir + `}]
resolve:
  - files: "` + filepath.Join(dir, "*.log") + `"
read: {type: tail, full_read: true}
parse: {type: plain}
`))
	require.NoError(t, err)

	ch := make(chan models.Message, 8)
	mgr := NewManager(ch, covBRegistry(d))
	defer mgr.Close()

	if _, err := mgr.AttachWithOptions("tailed", nil, AttachOptions{Follow: false, TailLines: -1}); err == nil {
		t.Fatal("a negative tail_lines must be refused")
	}

	_, err = mgr.AttachWithOptions("tailed", nil, AttachOptions{Follow: false, TailLines: 2})
	require.NoError(t, err)

	msgs := collectMessages(t, ch, 2)
	assert.Equal(t, "l4", msgs[0].Content)
	assert.Equal(t, "l5", msgs[1].Content)
}
