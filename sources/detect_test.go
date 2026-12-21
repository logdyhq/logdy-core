package sources

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckPath(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "a.log")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0644))

	found, readable, _ := checkPath(file, false)
	assert.True(t, found)
	assert.True(t, readable)

	found, _, _ = checkPath(filepath.Join(dir, "missing.log"), false)
	assert.False(t, found)

	found, _, _ = checkPath(file, true)
	assert.False(t, found, "a file is not a dir hit")

	found, _, _ = checkPath(dir, true)
	assert.True(t, found)

	// Permission, not presence: a hit that cannot be opened says so.
	if os.Geteuid() != 0 && runtime.GOOS != "windows" {
		secret := filepath.Join(dir, "secret.log")
		require.NoError(t, os.WriteFile(secret, []byte("x"), 0000))
		found, readable, msg := checkPath(secret, false)
		assert.True(t, found, "presence is still detected")
		assert.False(t, readable)
		assert.NotEmpty(t, msg)
	}
}

func TestDetectProbes(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "app.conf")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0644))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "logs"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "logs", "a.log"), []byte("x"), 0644))

	shPath, err := exec.LookPath("sh")
	require.NoError(t, err)

	d, err := ParseDescriptor([]byte(`
source: t
description: test source
detect:
  - file: ` + file + `
  - dir: ` + filepath.Join(dir, "logs") + `
  - glob: ` + filepath.Join(dir, "logs", "*.log") + `
  - cmd: sh
read:
  type: tail
  paths: ["` + filepath.Join(dir, "logs", "*.log") + `"]
parse:
  type: plain
`))
	require.NoError(t, err)
	_ = shPath

	det := Detect(d)
	assert.True(t, det.Matched)
	assert.True(t, det.Readable)
	assert.Len(t, det.Hits, 4)
	assert.True(t, det.Hits[0].Found)
	assert.True(t, det.Hits[1].Found)
	assert.True(t, det.Hits[2].Found)
	assert.True(t, det.Hits[3].Found, "cmd probe hits for sh")
}

func TestDetectUnmatched(t *testing.T) {
	d, err := ParseDescriptor([]byte(`
source: t
detect:
  - file: /definitely/not/here/logdy-test
read:
  type: tail
  paths: ["/tmp/x"]
parse:
  type: plain
`))
	require.NoError(t, err)

	det := Detect(d)
	assert.False(t, det.Matched)
	assert.False(t, det.Readable)
	assert.Empty(t, det.Candidates, "no resolution runs when nothing matched")
}

func TestResolvePaths(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "nginx.conf")
	require.NoError(t, os.WriteFile(conf, []byte(`
http {
  access_log /var/log/nginx/access.log main;
  access_log /var/log/nginx/vhost.log combined;
  error_log /var/log/nginx/error.log;
  access_log "|/usr/bin/rotatelogs /var/log/nginx/rotated.log 1d";
  access_log syslog:server=127.0.0.1;
}
`), 0644))

	d, err := ParseDescriptor([]byte(`
source: t
detect:
  - file: ` + conf + `
resolve:
  - config: ` + conf + `
  - parse: access_log <path> [<format>]
  - config: ` + conf + `
  - parse: error_log <path> [<level>]
read:
  type: tail
parse:
  type: plain
`))
	require.NoError(t, err)

	got := Resolve(d)
	assert.Equal(t, []string{
		"/var/log/nginx/access.log",
		"/var/log/nginx/vhost.log",
		"/var/log/nginx/error.log",
	}, got, "pipe programs and syslog targets are skipped, order preserved")
}

func TestResolveConfigsGlobAndFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.conf", "b.conf"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("CustomLog "+filepath.Join(dir, name+".log")+" combined\n"), 0644))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "static.log"), []byte("x"), 0644))

	d, err := ParseDescriptor([]byte(`
source: t
detect:
  - dir: ` + dir + `
resolve:
  - configs: ` + filepath.Join(dir, "*.conf") + `
  - parse: CustomLog <path> [<format>]
  - files: ` + filepath.Join(dir, "*.log") + `
read:
  type: tail
parse:
  type: plain
`))
	require.NoError(t, err)

	got := Resolve(d)
	assert.Contains(t, got, filepath.Join(dir, "a.conf.log"))
	assert.Contains(t, got, filepath.Join(dir, "b.conf.log"))
	assert.Contains(t, got, filepath.Join(dir, "static.log"))
}

func TestExpandPath(t *testing.T) {
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, ".pm2"), expandPath("~/.pm2"))

	t.Setenv("LOGDY_TEST_DIR", "/opt/x")
	assert.Equal(t, "/opt/x/logs", expandPath("$LOGDY_TEST_DIR/logs"))
}

// A push source is a listener, not a host artefact: it needs no probes and is
// always "detected" and "readable".
func TestDetectPushSourceWithoutProbes(t *testing.T) {
	d, err := ParseDescriptor([]byte(`
source: pushy
read: {type: push, push: otlp}
parse: {type: plain}
`))
	require.NoError(t, err)

	det := Detect(d)
	assert.True(t, det.Matched)
	assert.True(t, det.Readable)
	assert.Empty(t, det.Hits)
	assert.NotNil(t, det.Hits, "hits are never null on the wire")
	assert.Empty(t, det.Candidates)
	assert.Empty(t, det.Items)
}

func TestDetectSocketProbe(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "fake.sock")
	require.NoError(t, os.WriteFile(socket, []byte("x"), 0644))

	d, err := ParseDescriptor([]byte(`
source: sock
detect:
  - socket: ` + socket + `
read: {type: tail, paths: [/x]}
parse: {type: plain}
`))
	require.NoError(t, err)

	det := Detect(d)
	require.Len(t, det.Hits, 1)
	assert.Equal(t, "socket", det.Hits[0].Kind)
	assert.Equal(t, socket, det.Hits[0].Target)
	assert.True(t, det.Hits[0].Found)
	assert.True(t, det.Hits[0].Readable)
	assert.True(t, det.Matched)
	assert.True(t, det.Readable)
}

func TestDetectCmdProbeMissing(t *testing.T) {
	d, err := ParseDescriptor([]byte(`
source: nope
detect:
  - cmd: logdy-definitely-not-a-command-xyz
read: {type: tail, paths: [/x]}
parse: {type: plain}
`))
	require.NoError(t, err)

	det := Detect(d)
	require.Len(t, det.Hits, 1)
	assert.False(t, det.Hits[0].Found)
	assert.False(t, det.Hits[0].Readable)
	assert.NotEmpty(t, det.Hits[0].Error, "a missing command is reported, not hidden")
	assert.False(t, det.Matched)
}

// Permission, not presence: a found-but-unreadable probe carries a hint, with
// the probe's own hint winning over the generic one.
func TestDetectHintForUnreadableProbe(t *testing.T) {
	if os.Geteuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("needs a non-root POSIX user")
	}
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.log")
	hinted := filepath.Join(dir, "hinted.log")
	require.NoError(t, os.WriteFile(plain, []byte("x"), 0644))
	require.NoError(t, os.WriteFile(hinted, []byte("x"), 0644))
	require.NoError(t, os.Chmod(plain, 0000))
	require.NoError(t, os.Chmod(hinted, 0000))

	d, err := ParseDescriptor([]byte(`
source: secret
detect:
  - file: ` + plain + `
  - file: ` + hinted + `
    hint: add your user to the logdy group
read: {type: tail, paths: [/x]}
parse: {type: plain}
`))
	require.NoError(t, err)

	det := Detect(d)
	require.Len(t, det.Hits, 2)
	assert.True(t, det.Hits[0].Found)
	assert.False(t, det.Hits[0].Readable)
	assert.Equal(t, defaultPermissionHint, det.Hits[0].Hint)
	assert.True(t, det.Hits[1].Found)
	assert.False(t, det.Hits[1].Readable)
	assert.Equal(t, "add your user to the logdy group", det.Hits[1].Hint)
	assert.True(t, det.Matched)
	assert.False(t, det.Readable)
	assert.Equal(t, defaultPermissionHint, det.Hint)
}

// DetectAll keeps descriptor order and reports items for matched sources and
// nothing for unmatched ones.
func TestDetectAllBranchesAndItems(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "app.conf")
	logFile := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(conf, []byte("x"), 0644))
	require.NoError(t, os.WriteFile(logFile, []byte("line\n"), 0644))

	matched, err := ParseDescriptor([]byte(`
source: matched
detect:
  - file: ` + conf + `
read: {type: tail, paths: [` + logFile + `]}
parse: {type: plain}
`))
	require.NoError(t, err)
	unmatched, err := ParseDescriptor([]byte(`
source: unmatched
detect:
  - file: ` + filepath.Join(dir, "absent.conf") + `
read: {type: tail, paths: [` + filepath.Join(dir, "no-such-dir", "*.log") + `]}
parse: {type: plain}
`))
	require.NoError(t, err)

	dets := DetectAll([]*Descriptor{unmatched, matched})
	require.Len(t, dets, 2)
	assert.Equal(t, "unmatched", dets[0].Source)
	assert.Equal(t, "matched", dets[1].Source)
	assert.False(t, dets[0].Matched)
	assert.Empty(t, dets[0].Items)
	assert.Empty(t, dets[0].Candidates)
	require.Len(t, dets[0].Hits, 1)
	assert.False(t, dets[0].Hits[0].Found)

	assert.True(t, dets[1].Matched)
	assert.Equal(t, []string{logFile}, dets[1].Candidates)
	require.Len(t, dets[1].Items, 1)
	assert.Equal(t, logFile, dets[1].Items[0].ID)
	assert.Equal(t, "file", dets[1].Items[0].Kind)
}

// HOME is not always set in service environments; the passwd entry is the
// fallback for a leading ~.
func TestExpandPathHomeFallback(t *testing.T) {
	t.Setenv("HOME", "")
	u, err := user.Current()
	if err != nil || u.HomeDir == "" {
		t.Skipf("no passwd home available: %v", err)
	}
	assert.Equal(t, filepath.Join(u.HomeDir, ".pm2"), expandPath("~/.pm2"))
}

// A broken glob, an unparseable template and a failing resolve command must
// never break detection: they yield no candidates, not a panic or an error.
func TestResolveFailureBranches(t *testing.T) {
	empty := map[string][]Step{
		"bad files glob":     {{Files: "["}},
		"bad configs glob":   {{Configs: "["}},
		"bad parse template": {{Run: "echo access_log /tmp/x;", Parse: "broken <path"}},
	}
	for name, steps := range empty {
		t.Run(name, func(t *testing.T) {
			d := &Descriptor{Source: "t", Resolve: steps}
			assert.Empty(t, Resolve(d))
		})
	}

	assert.Empty(t, runResolveCommand("t", "exit 3"), "a failing resolve command yields no output")
}

func TestFirstWord(t *testing.T) {
	assert.Equal(t, "nginx", firstWord("nginx -T"))
	assert.Equal(t, "journalctl", firstWord("journalctl"))
	assert.Equal(t, "", firstWord(""))
}
