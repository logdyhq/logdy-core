package sources

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/contentstore"
	"github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// referenceJSON is what the ingest did before the JSON fast path: the parser
// builds the full flattened field map, the filename fields merge into it, the
// labels come from that map, the origin from the labels and the container
// fields.
func referenceJSON(t *testing.T, d *Descriptor, path, line string) (time.Time, bool, Labels, *models.MessageOrigin) {
	t.Helper()

	parser, err := ParseWith(d.Parse)
	require.NoError(t, err)
	parsed := parser(line)
	fields := parsed.Fields

	if path != "" && d.Parse.FilePattern != "" {
		if re, err := regexp.Compile(d.Parse.FilePattern); err == nil {
			if m := re.FindStringSubmatch(filepath.Base(path)); m != nil {
				if fields == nil {
					fields = map[string]string{}
				}
				for i, name := range re.SubexpNames() {
					if i > 0 && name != "" && fields[name] == "" {
						fields[name] = m[i]
					}
				}
			}
		}
	}

	labs := NewLabeler(d.Map).Labels(fields)
	origin := labs.Origin(path)
	if v := fields["CONTAINER_NAME"]; v != "" {
		origin.Container = v
	}
	if v := fields["CONTAINER_ID"]; v != "" {
		origin.ContainerId = v
	}
	return parsed.Ts, parsed.TsOK, labs, origin
}

func jsonFastResult(t *testing.T, d *Descriptor, path, line string) (time.Time, bool, Labels, *models.MessageOrigin) {
	t.Helper()

	jf := newJSONFast(d)
	jf.scan(line)
	ts, tsOK := jf.timestamp()
	file := jf.fileFieldsFor(path)
	labs := jf.labels(file)
	origin := jf.origin(path, file, labs)
	return ts, tsOK, labs, origin
}

// pm2JSONDescriptor mirrors the shipped pm2 source: the app and stream from
// the file name, the level from the line's level, then the stream.
const pm2JSONDescriptor = `
source: jsonapp
description: test
detect: [{dir: .}]
read:
  type: tail
  paths: ["testdata/pm2/*.log"]
parse:
  type: json
  file_pattern: '^(?P<app>.+?)-(?P<stream>out|error)(?:\.\d+)?\.log$'
map:
  source: jsonapp
  service: "{app}"
  level:
    from: level,stream
    error: error
    warn: warn
    info: info
    debug: debug
    out: info
    default: info
`

const richJSONDescriptor = `
source: rich
description: test
detect: [{dir: .}]
read:
  type: tail
  paths: ["testdata/pm2/*.log"]
parse:
  type: json
  ts_field: when
  ts_format: "2006-01-02 15:04:05"
map:
  source: rich
  service: "{context.operationName}"
  unit: "{host.name}"
  level:
    from: severity
    modulo: 8
    0: emerg
    1: alert
    3: err
    6: info
    default: unknown
`

func jsonFastDescriptors(t *testing.T) map[string]*Descriptor {
	t.Helper()
	out := map[string]*Descriptor{}
	for name, yaml := range map[string]string{
		"pm2json": pm2JSONDescriptor,
		"rich":    richJSONDescriptor,
		"bare": `
source: bare
detect: [{dir: .}]
read: {type: tail, paths: ["testdata/pm2/*.log"]}
parse: {type: json}
`,
	} {
		d, err := ParseDescriptor([]byte(yaml))
		require.NoError(t, err, name)
		out[name] = d
	}
	return out
}

func TestJSONFastMatchesTheFieldMap(t *testing.T) {
	descs := jsonFastDescriptors(t)
	lines := []string{
		`{"timestamp":"2026-12-11T20:12:12.311Z","level":"debug","message":"updateOne","context":{"operationName":"insertMany","duration":3},"prefix":"main","ctxId":"","ctx":{}}`,
		`{"ts":"2026-12-14T10:04:30.123Z","level":"info","msg":"Binance request","data":{"n":1}}`,
		`{"time":1734200000.5,"level":"warn","host":{"name":"srv-1"}}`,
		`{"level":"error","when":"2026-12-11 20:42:05"}`,
		`{"timestamp":"2026-12-11 20:42:05","level":5,"severity":3,"context":{"operationName":"op"}}`,
		`{"level":"","stream":"out"}`,
		`{"level":null,"app":"explicit"}`,
		`{"level":{"nested":true},"app":"explicit"}`,
		`{"context":{"operationName":"x"},"severity":"404"}`,
		`{"severity":"500","host":{"name":"srv"}}`,
		`{"severity":"WARNING","host":{"name":"srv"}}`,
		`{"severity":"ÄRNING"}`,
		`{"severity":400}`,
		`{"level":"debug","message":"a\"b\\n\\u00e9"}`,
		`{"ts":"2026-12-14T10:04:30Z","array":[1, 2, {"a": 3}],"level":"debug"}`,
		`{"array":[1,2],"level":"debug"}`,
		`{"message":"line with  spaces  inside","level":"debug"}`,
		`{"schema_version":"1.2.3"}`,
		`not json at all`,
		`{"level":"x",`,
		`[]`,
		`"just a string"`,
		`null`,
		`{"timestamp":1700000000,"level":"info"}`,
		`{"timestamp":"2026-02-30T10:00:00Z","level":"info"}`,
		`{"timestamp":"2026-12-14T10:04:30.123456789+02:00","level":"info"}`,
		`{"timestamp":"2026-12-14T10:04:30","level":"info"}`,
		`{"timestamp":"  2026-12-14T10:04:30Z","level":"info"}`,
		`{"CONTAINER_NAME":"api","CONTAINER_ID":"abc123","level":"info"}`,
		`{"_SYSTEMD_UNIT":"nginx.service","level":"info"}`,
		`{"level":"info","when":"2026-12-11 20:42:05"}`,
	}
	paths := []string{
		"/var/log/api-out.log",
		"/var/log/worker-error.log",
		"/var/log/api-out.log.1",
		"",
		"/var/log/weird.log",
	}

	for name, d := range descs {
		for _, path := range paths {
			for _, line := range lines {
				// a malformed line is the one place the fast path deliberately
				// differs: the ingest trusts its sources and does not validate,
				// so it takes the fields the prefix carries (see
				// TestJSONFastTrustsTheSource)
				if !json.Valid([]byte(line)) {
					continue
				}
				refTs, refOK, refLabs, refOrigin := referenceJSON(t, d, path, line)
				fastTs, fastOK, fastLabs, fastOrigin := jsonFastResult(t, d, path, line)

				msg := name + " line " + line
				assert.Equal(t, refOK, fastOK, msg)
				if refOK && fastOK {
					assert.True(t, refTs.Equal(fastTs), "%s: ts %v != %v", msg, refTs, fastTs)
				}
				assert.Equal(t, refLabs, fastLabs, msg)
				assert.Equal(t, refOrigin, fastOrigin, msg)
			}
		}
	}
}

// The ingest trusts its sources: no pass proves a line valid. A broken line
// therefore keeps the fields its prefix carries — where the field-map parser
// rejected the whole line — and the readers stop at the break.
func TestJSONFastTrustsTheSource(t *testing.T) {
	d, err := ParseDescriptor([]byte(pm2JSONDescriptor))
	require.NoError(t, err)
	d.Parse.TsField = ""
	const errPath = "/var/log/worker-error.log" // stream=error: the fallback level

	// sanity: the reference rejects each of these outright
	for _, line := range []string{
		`{"level":"debug",`,
		`{"timestamp":"2026-12-11T20:12:12.311Z","level":"debug",`,
		`{"level":"debug"} trailing junk`,
	} {
		_, ok, _, _ := referenceJSON(t, d, errPath, line)
		require.False(t, ok)
	}

	// the prefix's own fields win over the stream fallback
	_, _, labs, _ := jsonFastResult(t, d, errPath, `{"level":"debug",`)
	assert.Equal(t, "debug", labs.Level)

	// the timestamp in the prefix is read, without waiting for the frame
	ts, ok, _, _ := jsonFastResult(t, d, errPath,
		`{"timestamp":"2026-12-11T20:12:12.311Z","level":"debug",`)
	require.True(t, ok)
	assert.Equal(t, time.Date(2026, 12, 11, 20, 12, 12, 311_000_000, time.UTC).UnixMilli(), ts.UnixMilli())

	// trailing bytes after the object do not discard what came before it
	_, _, labs, _ = jsonFastResult(t, d, errPath, `{"level":"debug"} trailing junk`)
	assert.Equal(t, "debug", labs.Level)

	// a break inside a value: nothing of the line is taken, the filename
	// fields still label it
	_, _, labs, _ = jsonFastResult(t, d, errPath, `{"level":"deb`)
	assert.Equal(t, "error", labs.Level, "the scan stopped mid-value: the stream decides")

	// and a line that never opens like JSON reads nothing at all
	_, _, labs, _ = jsonFastResult(t, d, errPath, `not json at all`)
	assert.Equal(t, "error", labs.Level)
}

func TestJSONFastSampling(t *testing.T) {
	d, err := ParseDescriptor([]byte(pm2JSONDescriptor))
	require.NoError(t, err)
	jf := newJSONFast(d)

	observed := 0
	for i := 0; i < 1024; i++ {
		if jf.sample() {
			observed++
		}
	}
	assert.Equal(t, 256+768/64, observed, "the first 256 records, then one in 64")
	assert.Equal(t, uint64(1024), jf.LineCount())
}

// The fast timestamp parser accepts exactly the shapes the string parser
// does: same values, same rejections.
func TestParseTsBytesMatchesParseTsValue(t *testing.T) {
	cases := []string{
		"2026-12-11T20:12:12.311Z",
		"2026-12-11T20:12:12Z",
		"2026-12-11T20:12:12.1Z",
		"2026-12-11T20:12:12.123456789Z",
		"2026-12-11T20:12:12.1234567891Z",
		"2026-12-11T20:12:12+02:00",
		"2026-12-11T20:12:12-05:30",
		"2026-12-11T20:12:12",
		"2026-12-11 20:12:12",
		"2026-12-11 20:12:12.5",
		"2026-12-11 20:12:12Z",
		"2026-12-11 20:12:12 +02:00",
		"2026-12-11 20:12:12 UTC",
		"2026-02-29T10:00:00Z",
		"2024-02-29T10:00:00Z",
		"2026-13-01T10:00:00Z",
		"2026-00-01T10:00:00Z",
		"2026-12-32T10:00:00Z",
		"2026-12-11T24:00:00Z",
		"2026-12-11T20:60:00Z",
		"2026-12-11T20:12:60Z",
		"2026-12-11T20:12:12.123456789012Z",
		"2026-12-11t20:12:12z",
		"2026-12-11T20:12:12.",
		"2026-12-11T20:12:12+24:00",
		"2026-12-11T20:12:12+02:60",
		"2026-12-11T20:12:12extra",
		" 2026-12-11T20:12:12Z",
		"1700000000",
		"1700000000000",
		"1700000000000000",
		"1700000000000000000",
		"1700000000.5",
		"1700000000.123456789",
		"1700000000.",
		"01700000000",
		"-1700000000",
		"1700000000abc",
		"",
		"not a date",
		"2026-12-11 20:12:12.5 MST",
		"0001-01-01T00:00:00Z",
		"9999-12-31T23:59:59Z",
	}

	for _, c := range cases {
		t.Run(c, func(t *testing.T) {
			want, wantOK := parseTsValue(c, "")
			got, gotOK := parseTsBytes([]byte(c), "")
			require.Equal(t, wantOK, gotOK, "acceptance differs")
			if wantOK {
				assert.True(t, want.Equal(got), "value %v != %v", want, got)
			}
		})
	}
}

func TestParseTsBytesWithFormat(t *testing.T) {
	got, ok := parseTsBytes([]byte("11/12/2026 20:42:05"), "02/01/2006 15:04:05")
	require.True(t, ok)
	assert.Equal(t, 2026, got.Year())
	assert.Equal(t, time.December, got.Month())

	_, ok = parseTsBytes([]byte("nope"), "02/01/2006 15:04:05")
	assert.False(t, ok)
}

// The full attach path for a JSON source: one file, three lines, the labels
// and the timestamps through the real tailer, and the field inventory seeing
// the parsed fields.
func TestManagerAttachJSONTailProducesLabelsAndTimestamp(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "api-out.log")
	content := `{"timestamp":"2026-12-11T20:12:12.311Z","level":"debug","msg":"first"}` + "\n" +
		`{"level":"warn","msg":"second"}` + "\n" +
		`not json` + "\n"
	require.NoError(t, os.WriteFile(logFile, []byte(content), 0644))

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
  type: json
  file_pattern: '^(?P<app>.+?)-(?P<stream>out|error)\.log$'
map:
  source: pm2
  service: "{app}"
  level:
    from: level,stream
    error: error
    warn: warn
    info: info
    debug: debug
    out: info
    default: info
`
	d, err := ParseDescriptor([]byte(descYaml))
	require.NoError(t, err)
	reg := &Registry{byName: map[string]*Descriptor{"pm2": d}, order: []string{"pm2"}, overridden: map[string]string{}}

	ch := make(chan models.Message, 16)
	mgr := NewManager(ch, reg)
	defer mgr.Close()
	_, err = mgr.Attach("pm2")
	require.NoError(t, err)

	msgs := collectMessages(t, ch, 3)

	assert.Equal(t, "debug", msgs[0].Origin.Level)
	assert.Equal(t, "api", msgs[0].Origin.Service)
	assert.Equal(t, "pm2", msgs[0].Origin.Source)
	assert.Equal(t, logFile, msgs[0].Origin.File)
	assert.Equal(t, time.Date(2026, 12, 11, 20, 12, 12, 311_000_000, time.UTC).UnixMilli(), msgs[0].Ts)
	assert.True(t, msgs[0].IsJson)

	assert.Equal(t, "warn", msgs[1].Origin.Level, "the level comes from the line, the stream is the fallback")
	now := time.Now().UnixMilli()
	assert.InDelta(t, float64(now), float64(msgs[1].Ts), 60_000, "no timestamp in the line: the arrival time")
	assert.True(t, msgs[1].IsJson)

	assert.Equal(t, "not json", msgs[2].Content)
	assert.Equal(t, "info", msgs[2].Origin.Level, "a plain line falls back to the stream")
	assert.False(t, msgs[2].IsJson)

	// The field inventory saw these lines (they are within the sample's first
	// few hundred): the line's own fields are known.
	stats := mgr.FieldStats("pm2", logFile)
	require.Positive(t, stats.Records)
	paths := map[string]bool{}
	for _, f := range stats.Fields {
		paths[f.Path] = true
	}
	assert.True(t, paths["level"])
	assert.True(t, paths["msg"])
	assert.True(t, paths["timestamp"])
	assert.True(t, paths["stream"], "the filename fields merge into the inventory")
	assert.True(t, paths["app"])
}

// ---------------------------------------------------------------------------
// composite labels, rule kinds and the ingest's side paths
// ---------------------------------------------------------------------------

// compositeJSONDescriptor exercises multi-part label templates over a filename
// with fields of every JSON kind, and the exact/range/digit-class rule tiers.
const compositeJSONDescriptor = `
source: composite
description: test
detect: [{dir: .}]
read:
  type: tail
  paths: ["testdata/pm2/*.log"]
parse:
  type: json
  file_pattern: '^(?P<app>.+?)-(?P<stream>out|error)\.log$'
map:
  source: "svc:{app}"
  service: "{app}/{stream}/{val}/{arr}/{obj}/{num}/{boolv}/{nul}/{empty}/{missing}"
  unit: "{host.name}"
  level:
    from: level,stream
    "400-499": warn
    "400-450": warn
    "500-599": error
    "5xx": error
    error: error
    warn: warn
    info: info
    default: info
`

func TestJSONFastCompositeLabelsMatchReference(t *testing.T) {
	d, err := ParseDescriptor([]byte(compositeJSONDescriptor))
	require.NoError(t, err)

	paths := []string{"/var/log/api-out.log", "/var/log/worker-error.log"}
	lines := []string{
		`{"timestamp":"2026-12-11T20:12:12.311Z","level":"error","val":"a\"b\ncaf\u00e9","arr":[1, 2, {"a": 3}],"obj":{},"num":42.5,"boolv":true,"nul":null,"empty":"","host":{"name":"srv-1"}}`,
		`{"timestamp":"2026-12-11T20:12:12.311\u005a","level":"404","val":"plain","arr":[1,2],"obj":{"a": 1},"num":7,"boolv":false,"nul":null,"empty":"x","host":{"name":"srv-2"}}`,
		`{"level":"503","val":"x","boolv":true,"host":{"name":"srv-3"}}`,
		`{"level":404,"val":"x"}`,
		`{"level":"   ","val":"x"}`,
		`{"level":"ÄRNING","val":"x"}`,
		`{"level":"ERROR","val":"x"}`,
		`{"level":"warning","val":"x"}`,
		`{"level":null,"val":"x"}`,
		`{"level":"","stream":"error","val":"x"}`,
		`{"level":"5","val":"x"}`,
		`{"app":"explicit","level":"info"}`,
		`{"app":"","level":"info"}`,
		`{"app":{"nested":true},"level":"info"}`,
		`{"app":{},"level":"info"}`,
		`{"level":"info"}`,
	}
	// Exact-match, range, digit-class and fallback levels per line. Line 8
	// (level null) falls through to the filename's stream, which differs for
	// the two paths.
	levels := []string{
		"error", "warn", "error", "warn", "info", "info", "error", "info",
		"", "error", "error", "info", "info", "info", "info", "info",
	}
	require.Len(t, levels, len(lines))

	for _, path := range paths {
		for i, line := range lines {
			require.True(t, json.Valid([]byte(line)), "test line %d must be valid JSON", i)
			msg := path + " line " + line

			refTs, refOK, refLabs, refOrigin := referenceJSON(t, d, path, line)
			fastTs, fastOK, fastLabs, fastOrigin := jsonFastResult(t, d, path, line)

			assert.Equal(t, refOK, fastOK, msg)
			if refOK && fastOK {
				assert.True(t, refTs.Equal(fastTs), "%s: ts %v != %v", msg, refTs, fastTs)
			}
			assert.Equal(t, refLabs, fastLabs, msg)
			assert.Equal(t, refOrigin, fastOrigin, msg)

			wantLevel := levels[i]
			if wantLevel == "" {
				wantLevel = "info"
				if path == paths[1] {
					wantLevel = "error"
				}
			}
			assert.Equal(t, wantLevel, fastLabs.Level, msg)
		}
	}

	// the composite templates really render the line's values
	_, _, labs, _ := jsonFastResult(t, d, paths[0], lines[0])
	assert.Equal(t, "svc:api", labs.Source)
	assert.Equal(t, "srv-1", labs.Unit)
	assert.Equal(t,
		"api/out/a\"b\ncafé/[1,2,{\"a\":3}]/{}/42.5/true///",
		labs.Service)
}

// The modulo rule, the non-ASCII value path and the empty/absent fallbacks.
func TestJSONFastModuloAndNonASCIILevelsMatchReference(t *testing.T) {
	d, err := ParseDescriptor([]byte(richJSONDescriptor))
	require.NoError(t, err)
	lines := []string{
		`{"severity":"9"}`,
		`{"severity":"8"}`,
		`{"severity":"11"}`,
		`{"severity":" 3 "}`,
		`{"severity":"ÄRNING"}`,
		`{"severity":"   "}`,
		`{"severity":null}`,
		`{"severity":"3"}`,
		`{"severity":3}`,
	}
	want := []string{"alert", "emerg", "err", "err", "unknown", "unknown", "unknown", "err", "err"}
	require.Len(t, want, len(lines))

	for i, line := range lines {
		refTs, refOK, refLabs, refOrigin := referenceJSON(t, d, "/var/log/app.log", line)
		fastTs, fastOK, fastLabs, fastOrigin := jsonFastResult(t, d, "/var/log/app.log", line)
		msg := "line " + line
		assert.Equal(t, refOK, fastOK, msg)
		if refOK && fastOK {
			assert.True(t, refTs.Equal(fastTs), "%s: ts %v != %v", msg, refTs, fastTs)
		}
		assert.Equal(t, refLabs, fastLabs, msg)
		assert.Equal(t, refOrigin, fastOrigin, msg)
		assert.Equal(t, want[i], fastLabs.Level, msg)
	}
}

// An empty rendered source falls back to the template's raw text, exactly as
// the field-map labeler does.
func TestJSONFastSourceFallsBackToRawTemplate(t *testing.T) {
	d, err := ParseDescriptor([]byte(`
source: fallback
detect: [{dir: .}]
read: {type: tail, paths: ["x"]}
parse:
  type: json
  file_pattern: '^(?P<app>.+?)-(?P<stream>out|error)\.log$'
map:
  source: "{missing}"
  service: "svc-{app}"
  level:
    from: level
    info: info
    default: info
`))
	require.NoError(t, err)

	lines := []string{`{"level":"info"}`, `{"level":"info","missing":"present"}`}
	wantSource := []string{"{missing}", "present"}
	for i, line := range lines {
		refTs, refOK, refLabs, refOrigin := referenceJSON(t, d, "/var/log/api-out.log", line)
		fastTs, fastOK, fastLabs, fastOrigin := jsonFastResult(t, d, "/var/log/api-out.log", line)
		assert.Equal(t, refOK, fastOK, line)
		if refOK && fastOK {
			assert.True(t, refTs.Equal(fastTs), "%s: ts %v != %v", line, refTs, fastTs)
		}
		assert.Equal(t, refLabs, fastLabs, line)
		assert.Equal(t, refOrigin, fastOrigin, line)
		assert.Equal(t, wantSource[i], fastLabs.Source, line)
		assert.Equal(t, "svc-api", fastLabs.Service, line)
	}
}

func TestJSONFastBootClock(t *testing.T) {
	boot := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
	orig := readBootClock
	readBootClock = func() (time.Time, bool) { return boot, true }
	t.Cleanup(func() { readBootClock = orig })

	d, err := ParseDescriptor([]byte(`
source: bootjson
detect: [{dir: .}]
read: {type: tail, paths: ["x"]}
parse:
  type: json
  ts_base: boot
map:
  source: bootjson
`))
	require.NoError(t, err)

	jf := newJSONFast(d)
	jf.scan(`{"timestamp":1234.5,"level":"info"}`)
	ts, ok := jf.timestamp()
	require.True(t, ok)
	assert.True(t, boot.Add(1234*time.Second+500*time.Millisecond).Equal(ts),
		"1234.5s after boot: want %v, got %v", boot.Add(1234500*time.Millisecond), ts)

	// without /proc/uptime the raw uptime value is kept
	readBootClock = func() (time.Time, bool) { return time.Time{}, false }
	jf = newJSONFast(d)
	jf.scan(`{"timestamp":1234.5}`)
	ts, ok = jf.timestamp()
	require.True(t, ok)
	assert.True(t, time.Unix(1234, 500_000_000).Equal(ts), "raw uptime kept: got %v", ts)
}

// ---------------------------------------------------------------------------
// helper tables
// ---------------------------------------------------------------------------

func TestJSONFastTemplateNames(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"plain", nil},
		{"{a}", []string{"a"}},
		{"svc:{app}", []string{"app"}},
		{"{a}-{b}", []string{"a", "b"}},
		{"{a", nil},
		{"no{close", nil},
		{"{a}tail{", []string{"a"}},
	}
	for _, tc := range cases {
		got := templateNames(tc.in)
		if tc.want == nil {
			require.Nil(t, got, "%q", tc.in)
			continue
		}
		require.Equal(t, tc.want, got, "%q", tc.in)
	}
}

func TestJSONFastCompileTemplate(t *testing.T) {
	ref := func(name string) templatePart {
		return templatePart{ref: fieldRef{json: -1, name: name}}
	}
	lit := func(s string) templatePart {
		return templatePart{lit: s, isLit: true}
	}
	cases := []struct {
		in   string
		want templateFast
	}{
		{"plain", templateFast{raw: "plain", literal: "plain"}},
		{"{a", templateFast{raw: "{a", literal: "{a"}},
		{"x{a", templateFast{raw: "x{a", literal: "x{a"}},
		{"{a}", templateFast{raw: "{a}", single: true, parts: []templatePart{ref("a")}}},
		{"{}", templateFast{raw: "{}", single: true, parts: []templatePart{ref("")}}},
		{"svc:{app}", templateFast{raw: "svc:{app}", parts: []templatePart{lit("svc:"), ref("app"), lit("")}}},
		{"{a}-{b}", templateFast{raw: "{a}-{b}", parts: []templatePart{ref("a"), lit("-"), ref("b"), lit("")}}},
		{"x{a}y{b}z", templateFast{raw: "x{a}y{b}z", parts: []templatePart{lit("x"), ref("a"), lit("y"), ref("b"), lit("z")}}},
		{"{a}{b}", templateFast{raw: "{a}{b}", parts: []templatePart{ref("a"), ref("b"), lit("")}}},
		{"{a}{b", templateFast{raw: "{a}{b", parts: []templatePart{ref("a"), lit("{b")}}},
		{"{a}-{b", templateFast{raw: "{a}-{b", parts: []templatePart{ref("a"), lit("-{b")}}},
	}
	for _, tc := range cases {
		got := compileTemplate(tc.in, func(name string) fieldRef {
			return fieldRef{json: -1, name: name}
		})
		require.Equal(t, tc.want, got, "%q", tc.in)
	}
}

func TestJSONFastLineBytes(t *testing.T) {
	assert.Nil(t, lineBytes(""))
	assert.Equal(t, []byte("abc"), lineBytes("abc"))
	assert.Equal(t, []byte(`{"a":1}`), lineBytes(`{"a":1}`))
}

func TestJSONFastIsDigitsBytes(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"", false},
		{"0", true},
		{"42", true},
		{"12a", false},
		{"-1", false},
		{" 1", false},
		{"١٢", false},
	} {
		require.Equal(t, tc.want, isDigitsBytes([]byte(tc.in)), "%q", tc.in)
	}
}

func TestJSONFastAtoiBytes(t *testing.T) {
	cases := []struct {
		in   string
		want int64
		ok   bool
	}{
		{"", 0, false},
		{"0", 0, true},
		{"42", 42, true},
		{"-42", -42, true},
		{"-", 0, false},
		{"--1", 0, false},
		{"1a", 0, false},
		{"9223372036854775799", 9223372036854775799, true},
		{"9223372036854775807", 0, false}, // the conservative guard rejects it
		{"9223372036854775808", 0, false},
		{"99999999999999999999", 0, false},
	}
	for _, tc := range cases {
		got, ok := atoiBytes([]byte(tc.in))
		require.Equal(t, tc.ok, ok, "%q", tc.in)
		if tc.ok {
			require.Equal(t, tc.want, got, "%q", tc.in)
		}
	}
}

func TestJSONFastInternString(t *testing.T) {
	jf := &jsonFast{}
	long := strings.Repeat("x", labelInternLen+1)
	assert.Equal(t, long, jf.internString(long))
	assert.Empty(t, jf.intern, "long values are not interned")

	assert.Equal(t, "short", jf.internString("short"))
	require.Len(t, jf.intern, 1)
	// a distinct allocation with the same content is served from the table
	assert.Equal(t, "short", jf.internString(strings.Clone("short")))
	require.Len(t, jf.intern, 1)
}

func TestJSONFastInternBytes(t *testing.T) {
	jf := &jsonFast{}
	long := bytes.Repeat([]byte("y"), labelInternLen+1)
	assert.Equal(t, string(long), jf.internBytes(long))
	assert.Empty(t, jf.intern, "long values are not interned")

	assert.Equal(t, "short", jf.internBytes([]byte("short")))
	require.Len(t, jf.intern, 1)
	assert.Equal(t, "short", jf.internBytes([]byte("short")))
	require.Len(t, jf.intern, 1)
}

func TestJSONFastUnescape(t *testing.T) {
	jf := &jsonFast{}
	out, ok := jf.unescape([]byte(`a\"b\n\u00e9`))
	require.True(t, ok)
	assert.Equal(t, "a\"b\né", string(out))

	// the reusable buffer still serves the next value
	out, ok = jf.unescape([]byte(`plain`))
	require.True(t, ok)
	assert.Equal(t, "plain", string(out))

	_, ok = jf.unescape([]byte(`bad\q`))
	assert.False(t, ok, "an invalid escape is an error")
}

func TestJSONFastMapLevelStringAndBytes(t *testing.T) {
	moduloD, err := ParseDescriptor([]byte(richJSONDescriptor))
	require.NoError(t, err)
	mj := newJSONFast(moduloD)
	for _, tc := range []struct{ in, want string }{
		{"9", "alert"},
		{"8", "emerg"},
		{" 11 ", "err"},
		{"-7", "alert"},
		{"26", "unknown"},
		{"abc", "unknown"},
		{"   ", "unknown"},
	} {
		assert.Equal(t, tc.want, mj.mapLevel(tc.in), "mapLevel(%q)", tc.in)
		assert.Equal(t, tc.want, mj.mapLevelBytes([]byte(tc.in)), "mapLevelBytes(%q)", tc.in)
	}
	assert.Equal(t, "unknown", mj.mapLevelBytes([]byte("ÄRNING")), "non-ASCII takes the string path")

	compD, err := ParseDescriptor([]byte(compositeJSONDescriptor))
	require.NoError(t, err)
	cj := newJSONFast(compD)
	for _, tc := range []struct{ in, want string }{
		{"503", "error"},
		{"404", "warn"},
		{"ERROR", "error"},
		{" ERROR ", "error"},
		{"warning", "info"},
		{"999", "info"},
		{"", "info"},
	} {
		assert.Equal(t, tc.want, cj.mapLevel(tc.in), "mapLevel(%q)", tc.in)
		assert.Equal(t, tc.want, cj.mapLevelBytes([]byte(tc.in)), "mapLevelBytes(%q)", tc.in)
	}
}

func TestJSONFastSystemdUnitOf(t *testing.T) {
	d, err := ParseDescriptor([]byte(pm2JSONDescriptor))
	require.NoError(t, err)
	jf := newJSONFast(d)
	jf.scan(`{"_SYSTEMD_UNIT":"nginx.service","level":"info"}`)
	assert.Equal(t, "nginx.service", jf.systemdUnitOf(nil))

	// no field in the line: the filename-derived metadata is the fallback
	jf = newJSONFast(d)
	file := &fileFields{byName: map[string]string{"_SYSTEMD_UNIT": "api.service"}}
	assert.Equal(t, "api.service", jf.systemdUnitOf(file))

	// valueString is the shared reader: the filename value, and no value
	assert.Equal(t, "ctr", jf.valueString(
		fieldRef{json: -1, name: "CONTAINER_NAME"},
		&fileFields{byName: map[string]string{"CONTAINER_NAME": "ctr"}}))
	assert.Equal(t, "", jf.valueString(fieldRef{json: -1, name: "missing"}, nil))
}

func TestJSONFastTimestampEscapes(t *testing.T) {
	d, err := ParseDescriptor([]byte(pm2JSONDescriptor))
	require.NoError(t, err)
	jf := newJSONFast(d)

	// an escaped timestamp string is unescaped before it is parsed
	jf.scan(`{"timestamp":"2026-12-11T20:12:12.311\u005a"}`)
	ts, ok := jf.timestamp()
	require.True(t, ok)
	assert.Equal(t, time.Date(2026, 12, 11, 20, 12, 12, 311_000_000, time.UTC).UnixMilli(), ts.UnixMilli())

	// an invalid escape cannot be a timestamp: the next candidate gets its turn
	jf.scan(`{"_logdy_ts":"\q","timestamp":"2026-12-11T20:12:12Z"}`)
	ts, ok = jf.timestamp()
	require.True(t, ok)
	assert.Equal(t, time.Date(2026, 12, 11, 20, 12, 12, 0, time.UTC).UnixMilli(), ts.UnixMilli())
}

func TestJSONFastScanWithoutPaths(t *testing.T) {
	jf := &jsonFast{}
	jf.scan(`{"level":"info"}`)
	assert.Empty(t, jf.vals)
}

func TestJSONFastNestedScanSkipsMalformedValue(t *testing.T) {
	d, err := ParseDescriptor([]byte(richJSONDescriptor))
	require.NoError(t, err)
	jf := newJSONFast(d)
	jf.scan(`{"context":{"operationName":},"severity":"3","host":{"name":"srv"}}`)

	labs := jf.labels(nil)
	assert.Equal(t, "", labs.Service, "the malformed nested value is skipped")
	assert.Equal(t, "err", labs.Level, "the other wanted fields are still read")
	assert.Equal(t, "srv", labs.Unit)
}

// handleJSONLine's reader-side paths: an event-supplied time, an ANSI line,
// a journal-style empty path and the two source-reference outcomes.
func TestHandleJSONLinePaths(t *testing.T) {
	d, err := ParseDescriptor([]byte(pm2JSONDescriptor))
	require.NoError(t, err)
	parser, err := ParseWith(d.Parse)
	require.NoError(t, err)
	reg := &Registry{byName: map[string]*Descriptor{d.Source: d}, order: []string{d.Source}, overridden: map[string]string{}}
	ch := make(chan models.Message, 16)
	m := NewManager(ch, reg)
	t.Cleanup(m.Close)
	m.Sources = &contentstore.Sources{}
	r := &run{desc: d, parser: parser, labeler: NewLabeler(d.Map), jsonFast: newJSONFast(d)}

	// an event time is used when the line carries none
	eventTime := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	r.handleJSONLine(m, lineEvent{raw: `{"level":"info"}`, path: "/var/log/api-out.log", ts: eventTime, tsOK: true})
	msg := <-ch
	assert.Equal(t, eventTime.UnixMilli(), msg.Ts)
	assert.Equal(t, "api", msg.Origin.Service)
	assert.Equal(t, "info", msg.Origin.Level)

	// a raw ANSI escape means the line cannot be JSON: nothing is scanned
	r.handleJSONLine(m, lineEvent{raw: "\x1b[31m{\"level\":\"debug\"}\x1b[0m", path: "/var/log/api-out.log"})
	msg = <-ch
	assert.Equal(t, `{"level":"debug"}`, msg.Content, "ANSI codes are stripped for display")
	assert.Equal(t, "api", msg.Origin.Service)
	assert.Equal(t, "info", msg.Origin.Level, "the ANSI line is not scanned: the stream decides")

	// journal entries have no path: the systemd unit names the item
	r.handleJSONLine(m, lineEvent{raw: `{"_SYSTEMD_UNIT":"nginx.service","level":"warn"}`})
	msg = <-ch
	assert.Equal(t, "", msg.Origin.File)
	assert.Equal(t, "warn", msg.Origin.Level)
	stats := m.FieldStats(d.Source, "nginx.service")
	require.Positive(t, stats.Records, "the sampled fields are keyed by the unit")

	// a clean line keeps its source reference
	ref := models.ContentRef{Seg: -1, Off: 0, Len: 5}
	r.handleJSONLine(m, lineEvent{raw: `{"level":"info"}`, path: "/var/log/api-out.log", srcRef: ref})
	msg = <-ch
	assert.Equal(t, ref, msg.ContentRef)

	// a rewritten (ANSI) line drops it and returns the source reference
	r.handleJSONLine(m, lineEvent{
		raw:    "\x1b[31m{\"level\":\"info\"}",
		path:   "/var/log/api-out.log",
		srcRef: models.ContentRef{Seg: -1, Off: 0, Len: 3},
	})
	msg = <-ch
	assert.Equal(t, models.ContentRef{}, msg.ContentRef)
}
