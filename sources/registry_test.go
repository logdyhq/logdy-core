package sources

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The embedded set must cover the plan's P0 sources and every descriptor must
// validate: a broken descriptor is a broken detection on someone's server.
func TestLoadEmbedded(t *testing.T) {
	reg, err := Load()
	require.NoError(t, err)

	for _, name := range []string{
		"journald", "docker", "nginx", "nginx-error", "apache", "apache-error",
		"pm2", "mongodb", "rsyslog", "k8s", "syslog", "otlp",
		"caddy", "traefik", "supervisord", "php-fpm", "tomcat",
		"postgres", "mysql", "gunicorn", "laravel", "fail2ban", "dmesg",
	} {
		d, ok := reg.Get(name)
		assert.True(t, ok, "embedded descriptor %s missing", name)
		if ok {
			assert.NotEmpty(t, d.Description, "descriptor %s needs a description", name)
		}
	}

	// Sorted, deduplicated names.
	names := reg.Names()
	assert.IsIncreasing(t, names)
}

func TestLoadUserOverride(t *testing.T) {
	dir := t.TempDir()
	override := `
source: nginx
description: my nginx logs
tier: P0
detect:
  - file: /etc/nginx/nginx.conf
read:
  type: tail
  paths: ["/var/log/nginx/access.log"]
parse:
  type: plain
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "nginx.yaml"), []byte(override), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "custom.yaml"), []byte(`
source: custom
description: my app's file
detect:
  - file: /srv/app/app.log
read:
  type: tail
  paths: ["/srv/app/app.log"]
parse:
  type: plain
`), 0644))

	reg, err := Load(dir)
	require.NoError(t, err)

	d, ok := reg.Get("nginx")
	require.True(t, ok)
	assert.Equal(t, "my nginx logs", d.Description, "user descriptor must override the embedded one")
	from, overridden := reg.OverriddenFrom("nginx")
	assert.True(t, overridden)
	assert.Contains(t, from, "nginx.yaml")

	_, ok = reg.Get("custom")
	assert.True(t, ok, "user descriptor must be added to the registry")
}

func TestLoadDirOnlyRejectsBroken(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "broken.yaml"), []byte(`
source: broken
detect: []
read: {type: tail}
`), 0644))

	_, err := LoadDirOnly(dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "broken.yaml")
}

func TestParseDescriptorValidation(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{"missing source", "detect: [{file: /x}]\nread: {type: tail, paths: [/x]}", "source"},
		{"bad name", "source: My Source\ndetect: [{file: /x}]\nread: {type: tail, paths: [/x]}", "must match"},
		{"no detect", "source: x\nread: {type: tail, paths: [/x]}", "detect"},
		{"two probe kinds", "source: x\ndetect: [{file: /x, cmd: y}]\nread: {type: tail, paths: [/x]}", "exactly one"},
		{"bad read type", "source: x\ndetect: [{file: /x}]\nread: {type: nope}", "read.type"},
		{"tail without paths", "source: x\ndetect: [{file: /x}]\nread: {type: tail}", "tail needs"},
		{"exec without cmd", "source: x\ndetect: [{file: /x}]\nread: {type: exec}", "exec needs"},
		{"regex without pattern", "source: x\ndetect: [{file: /x}]\nread: {type: tail, paths: [/x]}\nparse: {type: regex}", "pattern"},
		{"bad regex", "source: x\ndetect: [{file: /x}]\nread: {type: tail, paths: [/x]}\nparse: {type: regex, pattern: '('}", "bad parse.pattern"},
		{"level mapping without from", "source: x\ndetect: [{file: /x}]\nread: {type: tail, paths: [/x]}\nmap: {level: {\"5xx\": error}}", "from"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseDescriptor([]byte(tc.yaml))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestParseDescriptorDefaults(t *testing.T) {
	d, err := ParseDescriptor([]byte(`
source: x
detect: [{file: /x}]
read: {type: tail, paths: [/x]}
`))
	require.NoError(t, err)
	assert.Equal(t, ParsePlain, d.Parse.Type, "empty parse.type must default to plain")
	assert.Equal(t, "x", d.Map.Source, "empty map.source must default to the source name")
}

func TestTemplateToRegexp(t *testing.T) {
	re, err := templateToRegexp("access_log <path> [<format>]")
	require.NoError(t, err)

	m := re.FindStringSubmatch("access_log /var/log/nginx/access.log main;")
	require.NotNil(t, m)
	fields := map[string]string{}
	for i, name := range re.SubexpNames() {
		if i > 0 && name != "" {
			fields[name] = m[i]
		}
	}
	assert.Equal(t, "/var/log/nginx/access.log", fields["path"])
	assert.Equal(t, "main;", fields["format"])

	m = re.FindStringSubmatch("access_log /var/log/a.log")
	require.NotNil(t, m, "optional segment must be optional")

	// Whitespace tolerance: config files vary `k = v` vs `k=v`.
	re2, err := templateToRegexp("log_error = <path>")
	require.NoError(t, err)
	assert.NotNil(t, re2.FindStringSubmatch("log_error=/var/log/mysql/error.log"))
	assert.NotNil(t, re2.FindStringSubmatch("log_error   =   /var/log/mysql/error.log"))

	// Rest captures.
	re3, err := templateToRegexp("pidFilePath: <path:rest>")
	require.NoError(t, err)
	m = re3.FindStringSubmatch("pidFilePath: /var/run/mongod.pid # comment")
	require.NotNil(t, m)
	assert.Equal(t, "/var/run/mongod.pid # comment", m[1])

	_, err = templateToRegexp("broken <path")
	assert.Error(t, err, "unbalanced placeholder must fail at load time")
}
