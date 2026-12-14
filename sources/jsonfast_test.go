package sources

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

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
