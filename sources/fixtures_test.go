package sources

// Fixture tests: the SHIPPED embedded descriptors are exercised against
// realistic distro config and log fixtures in testdata/. The fixtures model
// real Debian/Ubuntu and RHEL syntax — the point is to prove the shipped
// descriptors work against genuine-looking configs, not against synthetic
// inputs tailored to the templates.

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// testdataDir returns the absolute path of the fixture directory, so rewrite
// targets read well in assertions.
func testdataDir(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs("testdata")
	require.NoError(t, err)
	return abs
}

// fixture reads one testdata file as text.
func fixture(t *testing.T, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", rel))
	require.NoError(t, err)
	return string(data)
}

// fixtureLines splits a testdata log file into non-empty lines.
func fixtureLines(t *testing.T, rel string) []string {
	t.Helper()
	var out []string
	for _, line := range strings.Split(fixture(t, rel), "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

// shippedYAML returns the embedded YAML text of a shipped descriptor — the
// exact bytes the binary carries.
func shippedYAML(t *testing.T, source string) string {
	t.Helper()
	sub, err := fs.Sub(embeddedFS, "sources")
	require.NoError(t, err)
	data, err := fs.ReadFile(sub, source+".yaml")
	require.NoError(t, err)
	return string(data)
}

// shippedDescriptor loads and validates a shipped descriptor unchanged.
func shippedDescriptor(t *testing.T, source string) *Descriptor {
	t.Helper()
	d, err := ParseDescriptor([]byte(shippedYAML(t, source)))
	require.NoError(t, err)
	return d
}

// rewriteDescriptor loads a shipped descriptor and replaces paths so its
// probes and resolve steps point at the fixtures. Order matters when one
// pattern is a prefix of another (e.g. /etc/my.cnf.d before /etc/my.cnf):
// the pairs are applied in slice order, each must occur in the YAML.
func rewriteDescriptor(t *testing.T, source string, rewrites [][2]string) *Descriptor {
	t.Helper()
	raw := shippedYAML(t, source)
	for _, r := range rewrites {
		require.Contains(t, raw, r[0], "descriptor %s: rewrite source %q not found", source, r[0])
		raw = strings.ReplaceAll(raw, r[0], r[1])
	}
	d, err := ParseDescriptor([]byte(raw))
	require.NoError(t, err)
	return d
}

// applyFilePattern merges the descriptor's file_pattern fields for a log file
// name, mirroring what sources/manager.go does when a reader reports a line.
func applyFilePattern(t *testing.T, d *Descriptor, path string, fields map[string]string) map[string]string {
	t.Helper()
	if d.Parse.FilePattern == "" {
		return fields
	}
	re := regexp.MustCompile(d.Parse.FilePattern)
	m := re.FindStringSubmatch(filepath.Base(path))
	require.NotNil(t, m, "file_pattern %q must match %q", d.Parse.FilePattern, filepath.Base(path))
	if fields == nil {
		fields = map[string]string{}
	}
	for i, name := range re.SubexpNames() {
		if i > 0 && name != "" && fields[name] == "" {
			fields[name] = m[i]
		}
	}
	return fields
}

// parseFixtureLine runs the shipped descriptor's parser over one raw line.
func parseFixtureLine(t *testing.T, d *Descriptor, line string) ParsedLine {
	t.Helper()
	parser, err := ParseWith(d.Parse)
	require.NoError(t, err)
	return parser(line)
}

// ---------------------------------------------------------------------------
// A · path resolution from realistic configs
// ---------------------------------------------------------------------------

func TestFixtureResolveNginx(t *testing.T) {
	td := testdataDir(t)
	d := rewriteDescriptor(t, "nginx", [][2]string{
		{"run: nginx -T", "run: cat " + filepath.Join(td, "nginx", "nginx-T.conf")},
		{"- file: /etc/nginx/nginx.conf", "- file: " + filepath.Join(td, "nginx", "nginx.conf")},
		{"- cmd: nginx", "- cmd: sh"},
	})

	got := Resolve(d)
	assert.Equal(t, []string{
		"/var/log/nginx/access.log",
		"/var/log/nginx/shop.access.log",
		// Both api vhost lines resolve: the optional [<format>] segment no
		// longer swallows the next line's keyword when a directive has no
		// format name.
		"/var/log/nginx/api.access.log",
		"/var/log/nginx/api.json.log",
	}, got)

	// The commented directive produces nothing, `access_log off;` names no
	// file, and pipe / syslog targets are never tail candidates.
	for _, p := range got {
		assert.NotContains(t, p, "commented")
		assert.NotEqual(t, "off", p)
		assert.NotContains(t, p, "rotatelogs")
		assert.NotContains(t, p, "syslog")
	}
}

func TestFixtureResolveApache(t *testing.T) {
	td := testdataDir(t)
	d := rewriteDescriptor(t, "apache", [][2]string{
		{"/etc/apache2/sites-enabled/*.conf", filepath.Join(td, "apache", "sites-enabled", "*.conf")},
		{"/etc/apache2/apache2.conf", filepath.Join(td, "apache", "apache2.conf")},
		{"/etc/httpd/conf.d/*.conf", filepath.Join(td, "apache", "httpd", "conf.d", "*.conf")},
		{"/etc/httpd/conf/httpd.conf", filepath.Join(td, "apache", "none", "httpd.conf")},
	})

	// With APACHE_LOG_DIR set (as envvars sets it on Debian), the config
	// chain resolves across every glob: main config AND vhosts AND conf.d.
	t.Setenv("APACHE_LOG_DIR", "/var/log/apache2")

	got := Resolve(d)
	assert.Equal(t, []string{
		"/var/log/apache2/access.log",
		// sites-enabled globs resolve alphabetically (api.conf, shop.conf).
		"/var/log/apache2/api.access.log",
		"/var/log/apache2/shop.access.log",
		"/var/log/httpd/app.access.log",
	}, got)

	for _, p := range got {
		assert.NotContains(t, p, "rotatelogs", "piped CustomLog must never become a candidate")
	}

	// Without the variable, a ${VAR} path is dropped — never half-expanded
	// into an invented path like /access.log.
	os.Unsetenv("APACHE_LOG_DIR")
	gotNoEnv := Resolve(d)
	assert.Equal(t, []string{"/var/log/httpd/app.access.log"}, gotNoEnv)
	for _, p := range gotNoEnv {
		assert.NotContains(t, p, "${")
		assert.False(t, strings.HasPrefix(p, "/access.log"), "unresolved variables must not invent root paths")
	}
}

func TestFixtureResolveMongodb(t *testing.T) {
	td := testdataDir(t)
	d := rewriteDescriptor(t, "mongodb", [][2]string{
		{"/etc/mongod.conf", filepath.Join(td, "mongodb", "mongod.conf")},
		{"/var/log/mongodb/mongod.log", filepath.Join(td, "mongodb", "mongod.log")},
	})

	got := Resolve(d)
	assert.Equal(t, []string{
		// systemLog.path extracted from the YAML config; the `path: <path>`
		// template correctly ignores dbPath and timeZoneInfo keys and the
		// commented-out engine block.
		"/var/log/mongodb/mongod.log",
		// the descriptor's `files:` fallback glob, pointed at the fixture.
		filepath.Join(td, "mongodb", "mongod.log"),
	}, got)
}

func TestFixtureResolveMysql(t *testing.T) {
	td := testdataDir(t)
	d := rewriteDescriptor(t, "mysql", [][2]string{
		{"/etc/mysql/mysql.conf.d/*.cnf", filepath.Join(td, "mysql", "none", "mysql.conf.d", "*.cnf")},
		{"/etc/mysql/conf.d/*.cnf", filepath.Join(td, "mysql", "none", "conf.d", "*.cnf")},
		{"/etc/mysql/my.cnf", filepath.Join(td, "mysql", "debian", "my.cnf")},
		{"/etc/my.cnf.d/*.cnf", filepath.Join(td, "mysql", "rhel", "my.cnf.d", "*.cnf")},
		{"/etc/my.cnf", filepath.Join(td, "mysql", "none", "my.cnf")},
		{"/var/log/mysql/error.log", filepath.Join(td, "mysql", "error.log")},
		{"/var/log/mysqld.log", filepath.Join(td, "mysql", "mysqld.log")},
	})

	got := Resolve(d)
	assert.Equal(t, []string{
		// The whole my.cnf chain feeds the parse steps: the Debian spelling
		// from my.cnf …
		"/var/log/mysql/error.log",
		// … and both spellings from the RHEL fragment (the hyphen variant
		// via the dedicated `log-error = <path>` step).
		"/var/log/mysql/zz.log",
		"/var/log/mysql/zz-hyphen.log",
		// … then the `files:` fallback globs add the fixture logs.
		filepath.Join(td, "mysql", "error.log"),
		filepath.Join(td, "mysql", "mysqld.log"),
	}, got)

	// Keys that merely contain the words are not log paths.
	for _, p := range got {
		assert.NotContains(t, p, "slow_query")
		assert.NotContains(t, p, "pid-file")
	}
}

func TestFixtureResolvePhpFpm(t *testing.T) {
	td := testdataDir(t)
	d := rewriteDescriptor(t, "php-fpm", [][2]string{
		{"/etc/php/*/fpm/php-fpm.conf", filepath.Join(td, "php-fpm", "debian", "php-fpm.conf")},
		{"/etc/php-fpm.conf", filepath.Join(td, "php-fpm", "none", "php-fpm.conf")},
		{"/etc/php/*/fpm/pool.d/*.conf", filepath.Join(td, "php-fpm", "debian", "pool.d", "*.conf")},
		{"/etc/php-fpm.d/*.conf", filepath.Join(td, "php-fpm", "rhel", "*.conf")},
	})

	got := Resolve(d)
	assert.Equal(t, []string{
		// Global config (Debian php-fpm.conf) and the RHEL pool both spell
		// the directive `error_log =` …
		"/var/log/php8.2-fpm.log",
		"/var/log/php-fpm/error.log",
		// … the pools' access/slow logs follow, Debian and RHEL alike …
		"/var/log/php8.2-fpm.access.log",
		"/var/log/php-fpm/www.access.log",
		"/var/log/php8.2-fpm.slow.log",
		"/var/log/php-fpm/www.slow.log",
	}, got)

	// The bracketed php_admin_value[error_log] spelling (Debian pool) names
	// the same file as the global error_log, so it is deduplicated — but it
	// must be understood: assert the file is present exactly once.
	count := 0
	for _, p := range got {
		if p == "/var/log/php8.2-fpm.log" {
			count++
		}
	}
	assert.Equal(t, 1, count, "php_admin_value[error_log] resolves and deduplicates")
}

func TestFixtureResolveSupervisord(t *testing.T) {
	td := testdataDir(t)
	d := rewriteDescriptor(t, "supervisord", [][2]string{
		{"/etc/supervisor/conf.d/*.conf", filepath.Join(td, "supervisor", "conf.d", "*.conf")},
		{"/etc/supervisor/supervisord.conf", filepath.Join(td, "supervisor", "supervisord.conf")},
	})

	got := Resolve(d)
	// Both the main supervisord.conf [program:myapp] block and the conf.d
	// [program:worker] block are extracted.
	assert.Equal(t, []string{
		"/var/log/supervisor/myapp-stdout.log",
		"/var/log/supervisor/worker-stdout.log",
		"/var/log/supervisor/myapp-stderr.log",
		"/var/log/supervisor/worker-stderr.log",
	}, got)

	// stdout_logfile_maxbytes-style keys must never become candidates.
	for _, p := range got {
		assert.NotContains(t, p, "maxbytes")
	}
}

func TestFixtureResolveTraefik(t *testing.T) {
	td := testdataDir(t)
	d := rewriteDescriptor(t, "traefik", [][2]string{
		{"/etc/traefik/traefik.yml", filepath.Join(td, "traefik", "traefik.yml")},
		{"/etc/traefik/traefik.yaml", filepath.Join(td, "traefik", "none.yaml")},
	})

	got := Resolve(d)
	assert.Equal(t, []string{
		"/var/log/traefik/access.log",
	}, got)
}

// ---------------------------------------------------------------------------
// B · line parsing and labelling from realistic logs
// ---------------------------------------------------------------------------

func TestFixtureParseNginxAccess(t *testing.T) {
	d := shippedDescriptor(t, "nginx")
	lines := fixtureLines(t, "nginx/access.log")
	require.Len(t, lines, 3)

	// 200 line: fields, request split and timestamp.
	pl := parseFixtureLine(t, d, lines[0])
	require.NotNil(t, pl.Fields)
	assert.Equal(t, "203.0.113.5", pl.Fields["remote_addr"])
	assert.Equal(t, "-", pl.Fields["remote_user"])
	assert.Equal(t, "GET /api/v1/items HTTP/1.1", pl.Fields["request"])
	assert.Equal(t, "GET", pl.Fields["request_method"])
	assert.Equal(t, "/api/v1/items", pl.Fields["request_path"])
	assert.Equal(t, "HTTP/1.1", pl.Fields["request_proto"])
	assert.Equal(t, "200", pl.Fields["status"])
	assert.Equal(t, "1234", pl.Fields["body_bytes_sent"])
	assert.Equal(t, "curl/8.4.0", pl.Fields["http_user_agent"])
	require.True(t, pl.TsOK, "ts_field time_local + ts_format must parse")
	assert.True(t, pl.Ts.Equal(time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)))

	labs := NewLabeler(d.Map).Labels(pl.Fields)
	assert.Equal(t, "nginx", labs.Source)
	assert.Equal(t, "info", labs.Level, "200 → default level")
	assert.Equal(t, "", labs.Service, "combined format has no {host} field")

	// 502 line: level mapping via the descriptor's map.
	pl2 := parseFixtureLine(t, d, lines[1])
	labs2 := NewLabeler(d.Map).Labels(pl2.Fields)
	assert.Equal(t, "error", labs2.Level, "502 → 5xx → error")
	assert.Equal(t, "POST", pl2.Fields["request_method"])

	// 404 line: 4xx → warn.
	pl3 := parseFixtureLine(t, d, lines[2])
	labs3 := NewLabeler(d.Map).Labels(pl3.Fields)
	assert.Equal(t, "warn", labs3.Level, "404 → 4xx → warn")
}

func TestFixtureParseApacheAccess(t *testing.T) {
	d := shippedDescriptor(t, "apache")
	lines := fixtureLines(t, "apache/access.log")
	require.Len(t, lines, 2)

	pl := parseFixtureLine(t, d, lines[0])
	require.NotNil(t, pl.Fields)
	assert.Equal(t, "198.51.100.7", pl.Fields["remote_addr"])
	assert.Equal(t, "frank", pl.Fields["remote_user"])
	assert.Equal(t, "POST /login HTTP/1.1", pl.Fields["request"])
	assert.Equal(t, "/login", pl.Fields["request_path"])
	assert.Equal(t, "401", pl.Fields["status"])
	assert.Equal(t, "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36", pl.Fields["http_user_agent"])

	// ts_field time_local with its ts_format parses the CLF timestamp.
	require.True(t, pl.TsOK, "apache lines keep their timestamp")
	assert.True(t, pl.Ts.Equal(time.Date(2026, 12, 11, 10, 5, 0, 0, time.UTC)))

	labs := NewLabeler(d.Map).Labels(pl.Fields)
	assert.Equal(t, "apache", labs.Source)
	assert.Equal(t, "warn", labs.Level, "401 → 4xx → warn")

	labs2 := NewLabeler(d.Map).Labels(parseFixtureLine(t, d, lines[1]).Fields)
	assert.Equal(t, "error", labs2.Level, "500 → 5xx → error")
}

func TestFixtureParseMongodb(t *testing.T) {
	d := shippedDescriptor(t, "mongodb")
	lines := fixtureLines(t, "mongodb/mongod.log")
	require.Len(t, lines, 3)

	pl := parseFixtureLine(t, d, lines[0])
	require.NotNil(t, pl.Fields)
	assert.Equal(t, "E", pl.Fields["s"])
	assert.Equal(t, "listener", pl.Fields["ctx"])
	assert.Equal(t, "NETWORK", pl.Fields["c"])
	assert.Equal(t, "Connection refused", pl.Fields["msg"])
	assert.Equal(t, "203.0.113.5:52244", pl.Fields["attr.remote"], "nested objects flatten with dot notation")

	require.True(t, pl.TsOK, "t.$date must parse")
	assert.True(t, pl.Ts.Equal(time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)))

	// mongod's uppercase severity keys (D/I/W/E/F) map to levels — the rule
	// keys fold to lowercase, so the config's spelling matches.
	labs := NewLabeler(d.Map).Labels(pl.Fields)
	assert.Equal(t, "mongodb", labs.Source)
	assert.Equal(t, "listener", labs.Service)
	assert.Equal(t, "error", labs.Level, "s=E → error")

	labs2 := NewLabeler(d.Map).Labels(parseFixtureLine(t, d, lines[1]).Fields)
	assert.Equal(t, "info", labs2.Level, "s=I → info")

	labs3 := NewLabeler(d.Map).Labels(parseFixtureLine(t, d, lines[2]).Fields)
	assert.Equal(t, "warn", labs3.Level, "s=W → warn")
}

func TestFixtureParseK8sCRI(t *testing.T) {
	d := shippedDescriptor(t, "k8s")
	k8sLog := "k8s/web-6d8f7c5b49-x2v9z_default_web-0f1e2d3c4b5a69788796a5b4c3d2e1f0a9b8c7d6e5f4a3b2c1d0e9f8a7b6c5d4.log"
	lines := fixtureLines(t, k8sLog)
	require.Len(t, lines, 3)

	pl := parseFixtureLine(t, d, lines[0])
	require.NotNil(t, pl.Fields)
	assert.Equal(t, `{"level":"info","ts":"2026-12-11T10:00:00.123Z","msg":"server ready","port":8080}`, pl.Content)
	assert.Equal(t, "stdout", pl.Fields["stream"])
	assert.Equal(t, "false", pl.Fields["partial"])
	require.True(t, pl.TsOK)
	assert.True(t, pl.Ts.Equal(time.Date(2026, 12, 11, 10, 0, 0, 123456789, time.UTC)))

	// pod/namespace/container come from the file name.
	fields := applyFilePattern(t, d, filepath.Join("testdata", k8sLog), pl.Fields)
	assert.Equal(t, "web-6d8f7c5b49-x2v9z", fields["pod"])
	assert.Equal(t, "default", fields["namespace"])
	assert.Equal(t, "web", fields["container"])

	labs := NewLabeler(d.Map).Labels(fields)
	assert.Equal(t, "k8s", labs.Source)
	assert.Equal(t, "default/web-6d8f7c5b49-x2v9z/web", labs.Service)
	// By design: CRI lines carry no level, and the JSON body is not parsed
	// for labels — the level label stays empty.
	assert.Equal(t, "", labs.Level)

	// stderr partial line: stream and partial still parse.
	pl2 := parseFixtureLine(t, d, lines[1])
	assert.Equal(t, "stderr", pl2.Fields["stream"])
	pl3 := parseFixtureLine(t, d, lines[2])
	assert.Equal(t, "true", pl3.Fields["partial"])
}

func TestFixtureParsePm2Filenames(t *testing.T) {
	d := shippedDescriptor(t, "pm2")

	// <app>-out.log: app name and level come from the file name.
	outLines := fixtureLines(t, "pm2/api-out.log")
	require.NotEmpty(t, outLines)
	pl := parseFixtureLine(t, d, outLines[0])
	require.Nil(t, pl.Fields, "plain parse extracts nothing from the line")

	fields := applyFilePattern(t, d, filepath.Join("testdata", "pm2", "api-out.log"), pl.Fields)
	assert.Equal(t, "api", fields["app"])
	assert.Equal(t, "out", fields["stream"])

	labs := NewLabeler(d.Map).Labels(fields)
	assert.Equal(t, "pm2", labs.Source)
	assert.Equal(t, "api", labs.Service)
	assert.Equal(t, "info", labs.Level, "out stream → info")

	// <app>-error.log: the error stream routes to error level (stderr).
	errLines := fixtureLines(t, "pm2/worker-error.log")
	require.NotEmpty(t, errLines)
	fields2 := applyFilePattern(t, d, filepath.Join("testdata", "pm2", "worker-error.log"), parseFixtureLine(t, d, errLines[0]).Fields)
	assert.Equal(t, "worker", fields2["app"])
	assert.Equal(t, "error", fields2["stream"])

	labs2 := NewLabeler(d.Map).Labels(fields2)
	assert.Equal(t, "worker", labs2.Service)
	assert.Equal(t, "error", labs2.Level)
	assert.Equal(t, models.MessageTypeStderr, LogType(labs2.Level))
}

func TestFixtureParseRsyslogAuth(t *testing.T) {
	d := shippedDescriptor(t, "rsyslog")
	lines := fixtureLines(t, "rsyslog/auth.log")
	require.Len(t, lines, 4)

	// <38> = auth(4).info(6)
	pl := parseFixtureLine(t, d, lines[0])
	require.NotNil(t, pl.Fields)
	assert.Equal(t, "sshd", pl.Fields["tag"])
	assert.Equal(t, "2189", pl.Fields["pid"])
	assert.Equal(t, "web01", pl.Fields["hostname"])
	assert.Equal(t, "38", pl.Fields["priority"])
	assert.Equal(t, "info", pl.Fields["severity_text"])
	assert.Equal(t, "Accepted password for root from 203.0.113.5 port 52244 ssh2", pl.Content, "the syslog prefix is stripped")

	require.True(t, pl.TsOK)
	assert.Equal(t, time.December, pl.Ts.Month())
	assert.Equal(t, 11, pl.Ts.Day())
	assert.Equal(t, 10, pl.Ts.Hour(), "RFC3164 time parses (year inferred)")

	labs := NewLabeler(d.Map).Labels(pl.Fields)
	assert.Equal(t, "rsyslog", labs.Source)
	assert.Equal(t, "sshd", labs.Service)
	assert.Equal(t, "info", labs.Level)

	// <85> = syslog(5).notice(5)
	pl2 := parseFixtureLine(t, d, lines[1])
	assert.Equal(t, "sudo", pl2.Fields["tag"])
	assert.Equal(t, "notice", pl2.Fields["severity_text"])
	assert.Equal(t, "notice", NewLabeler(d.Map).Labels(pl2.Fields).Level)

	// rsyslog's TraditionalFileFormat carries no <PRI> prefix — the
	// typical on-disk /var/log/auth.log line parses just like the rest.
	pl3 := parseFixtureLine(t, d, lines[2])
	require.NotNil(t, pl3.Fields, "PRI-less syslog lines parse")
	assert.Equal(t, "systemd-logind", pl3.Fields["tag"])
	assert.Equal(t, "712", pl3.Fields["pid"])
	assert.Equal(t, "web01", pl3.Fields["hostname"])
	assert.Equal(t, "New session 42 of user deploy.", pl3.Content)
	require.True(t, pl3.TsOK)
	assert.NotContains(t, pl3.Fields, "priority", "no PRI means no priority fields")
	assert.Equal(t, "", NewLabeler(d.Map).Labels(pl3.Fields).Level, "no severity without PRI")

	// rsyslog's default FileFormat (since Debian 12) has an ISO timestamp.
	pl4 := parseFixtureLine(t, d, lines[3])
	require.NotNil(t, pl4.Fields, "lines with an ISO timestamp parse")
	assert.Equal(t, "systemd-logind", NewLabeler(d.Map).Labels(pl4.Fields).Service)
	assert.Equal(t, "New session 43 of user deploy.", pl4.Content)
	require.True(t, pl4.TsOK)
}

func TestFixtureParseFail2ban(t *testing.T) {
	d := shippedDescriptor(t, "fail2ban")
	lines := fixtureLines(t, "fail2ban/fail2ban.log")
	require.Len(t, lines, 2)

	// The native fail2ban file format (its own timestamp, space before
	// [pid]) is what /var/log/fail2ban.log carries by default.
	pl := parseFixtureLine(t, d, lines[1])
	require.NotNil(t, pl.Fields, "native fail2ban.log line parses")
	assert.Equal(t, "2026-12-11 10:03:00,123", pl.Fields["ts"])
	assert.Equal(t, "fail2ban.actions", pl.Fields["tag"])
	assert.Equal(t, "1234", pl.Fields["pid"])
	assert.Equal(t, "NOTICE", pl.Fields["level"])
	assert.Equal(t, "sshd", pl.Fields["jail"])
	assert.Equal(t, "Unban 203.0.113.9", pl.Fields["message"])

	require.True(t, pl.TsOK)
	assert.True(t, pl.Ts.Equal(time.Date(2026, 12, 11, 10, 3, 0, 123000000, time.Local)))

	labs := NewLabeler(d.Map).Labels(pl.Fields)
	assert.Equal(t, "fail2ban", labs.Source)
	assert.Equal(t, "sshd", labs.Service, "the jail is the service")
	assert.Equal(t, "info", labs.Level, "NOTICE → info")

	// A syslog-wrapped fail2ban line is not this descriptor's shape — when
	// fail2ban logs through rsyslog, the rsyslog source covers it.
	pl2 := parseFixtureLine(t, d, lines[0])
	assert.Nil(t, pl2.Fields, "syslog-wrapped lines belong to the rsyslog source")
}

func TestFixtureParseLaravel(t *testing.T) {
	d := shippedDescriptor(t, "laravel")
	lines := fixtureLines(t, "laravel/laravel.log")
	require.Len(t, lines, 3)

	pl := parseFixtureLine(t, d, lines[0])
	require.NotNil(t, pl.Fields)
	assert.Equal(t, "2026-12-11 10:00:00", pl.Fields["ts"])
	assert.Equal(t, "production", pl.Fields["env"])
	assert.Equal(t, "ERROR", pl.Fields["level"])
	assert.Equal(t, `SQLSTATE[HY000] [2002] Connection refused {"exception":"RuntimeException"} []`, pl.Fields["message"])

	require.True(t, pl.TsOK)
	assert.True(t, pl.Ts.Equal(time.Date(2026, 12, 11, 10, 0, 0, 0, time.Local)))

	labs := NewLabeler(d.Map).Labels(pl.Fields)
	assert.Equal(t, "laravel", labs.Source)
	assert.Equal(t, "production", labs.Service)
	assert.Equal(t, "ERROR", labs.Level)
	assert.Equal(t, models.MessageTypeStderr, LogType(labs.Level))

	labs2 := NewLabeler(d.Map).Labels(parseFixtureLine(t, d, lines[1]).Fields)
	assert.Equal(t, "local", labs2.Service)
	assert.Equal(t, "DEBUG", labs2.Level)
}

// ---------------------------------------------------------------------------
// C · end-to-end detection against fixtures
// ---------------------------------------------------------------------------

func TestFixtureDetectNginx(t *testing.T) {
	td := testdataDir(t)
	d := rewriteDescriptor(t, "nginx", [][2]string{
		{"run: nginx -T", "run: cat " + filepath.Join(td, "nginx", "nginx-T.conf")},
		{"- file: /etc/nginx/nginx.conf", "- file: " + filepath.Join(td, "nginx", "nginx.conf")},
		{"- cmd: nginx", "- cmd: sh"},
	})

	det := Detect(d)
	assert.Equal(t, "nginx", det.Source)
	assert.True(t, det.Matched, "the fixture config probe and the cmd probe hit")
	assert.True(t, det.Readable)
	assert.Equal(t, "tail", det.ReadType)
	assert.Len(t, det.Hits, 2)
	assert.True(t, det.Hits[0].Found)
	assert.True(t, det.Hits[0].Readable)
	assert.True(t, det.Hits[1].Found)

	// Candidates are the resolved paths plus the static read.paths entry
	// (deduplicated: /var/log/nginx/access.log appears in both).
	assert.Equal(t, []string{
		"/var/log/nginx/access.log",
		"/var/log/nginx/shop.access.log",
		"/var/log/nginx/api.access.log",
		"/var/log/nginx/api.json.log",
	}, det.Candidates)
}
