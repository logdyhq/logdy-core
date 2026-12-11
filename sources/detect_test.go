package sources

import (
	"os"
	"os/exec"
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
