package sources

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// mustParser compiles a spec and fails the test when it does not compile.
func mustParser(t *testing.T, spec ParseSpec) LineParser {
	t.Helper()
	p, err := ParseWith(spec)
	require.NoError(t, err)
	require.NotNil(t, p)
	return p
}

// ---------------------------------------------------------------------------
// LogFormatToRegexp
// ---------------------------------------------------------------------------

func TestLogFormatToRegexp_LiteralsAreQuoted(t *testing.T) {
	re, err := LogFormatToRegexp(`[$level] $msg.`)
	require.NoError(t, err)

	m := re.FindStringSubmatch(`[ERROR] disk full.`)
	require.NotNil(t, m)
	fields := groupFields(re, m)
	require.Equal(t, "ERROR", fields["level"])
	require.Equal(t, "disk full", fields["msg"])

	// The '.' is a literal, so a line not ending in '.' must not match at all.
	require.Nil(t, re.FindStringSubmatch(`[ERROR] disk fullX`))
	// ...and it must not act as a wildcard for a value's own dots.
	m = re.FindStringSubmatch(`[WARN] a.b.c.`)
	require.NotNil(t, m)
	require.Equal(t, "a.b.c", groupFields(re, m)["msg"])
}

func TestLogFormatToRegexp_QuoteAndBracketLiterals(t *testing.T) {
	re, err := LogFormatToRegexp(`[$lvl] "$request" $status`)
	require.NoError(t, err)

	m := re.FindStringSubmatch(`[GET] "GET /a?b=1 HTTP/1.1" 200`)
	require.NotNil(t, m)
	fields := groupFields(re, m)
	require.Equal(t, "GET", fields["lvl"])
	require.Equal(t, "GET /a?b=1 HTTP/1.1", fields["request"])
	require.Equal(t, "200", fields["status"])
}

func TestLogFormatToRegexp_DuplicateVariables(t *testing.T) {
	re, err := LogFormatToRegexp(`$a - $b - $a`)
	require.NoError(t, err)

	m := re.FindStringSubmatch(`x - y - z`)
	require.NotNil(t, m)
	fields := groupFields(re, m)
	require.Equal(t, "x", fields["a"])
	require.Equal(t, "y", fields["b"])
	require.Equal(t, "z", fields["a_2"])
}

func TestLogFormatToRegexp_DedupeSkipsRealVariableNames(t *testing.T) {
	// $a appears twice and the format itself has $a_2: the second `a` must get
	// a_3 so the real $a_2 keeps its natural name.
	re, err := LogFormatToRegexp(`$a $a $a_2`)
	require.NoError(t, err)

	m := re.FindStringSubmatch(`1 2 3`)
	require.NotNil(t, m)
	fields := groupFields(re, m)
	require.Equal(t, "1", fields["a"])
	require.Equal(t, "2", fields["a_3"])
	require.Equal(t, "3", fields["a_2"])
}

func TestLogFormatToRegexp_NonGreedyBeforeLiteral(t *testing.T) {
	// A variable followed by a literal captures non-greedily so the literal
	// still matches: `a` must stop at the first " X ", not the last.
	re, err := LogFormatToRegexp(`$a X $b`)
	require.NoError(t, err)

	m := re.FindStringSubmatch(`1 X 2 X 3`)
	require.NotNil(t, m)
	fields := groupFields(re, m)
	require.Equal(t, "1", fields["a"])
	require.Equal(t, "2 X 3", fields["b"]) // trailing variable takes the rest
}

func TestLogFormatToRegexp_QuotedRequestKeepsSpaces(t *testing.T) {
	re, err := LogFormatToRegexp(`$remote_addr "$request" $status`)
	require.NoError(t, err)

	m := re.FindStringSubmatch(`10.0.0.1 "GET /two words HTTP/1.1" 404`)
	require.NotNil(t, m)
	fields := groupFields(re, m)
	require.Equal(t, "GET /two words HTTP/1.1", fields["request"])
	require.Equal(t, "404", fields["status"])
}

func TestLogFormatToRegexp_BracedVariable(t *testing.T) {
	re, err := LogFormatToRegexp(`${host} $uri`)
	require.NoError(t, err)

	m := re.FindStringSubmatch(`example.com /index`)
	require.NotNil(t, m)
	fields := groupFields(re, m)
	require.Equal(t, "example.com", fields["host"])
	require.Equal(t, "/index", fields["uri"])
}

func TestLogFormatToRegexp_SingleQuoteWrapper(t *testing.T) {
	// A format wrapped as it appears in `log_format name '…';` gets unwrapped…
	re, err := LogFormatToRegexp(`'$a $b'`)
	require.NoError(t, err)
	require.NotNil(t, re.FindStringSubmatch(`1 2`))
	// …but a format whose own literals are single quotes keeps them.
	re2, err := LogFormatToRegexp(`'$a' '$b'`)
	require.NoError(t, err)
	m := re2.FindStringSubmatch(`'x' 'y'`)
	require.NotNil(t, m)
	fields := groupFields(re2, m)
	require.Equal(t, "x", fields["a"])
	require.Equal(t, "y", fields["b"])
}

func TestLogFormatToRegexp_Errors(t *testing.T) {
	_, err := LogFormatToRegexp(``)
	require.Error(t, err)

	_, err = LogFormatToRegexp(`$a ${unclosed`)
	require.Error(t, err)
}

// ---------------------------------------------------------------------------
// plain
// ---------------------------------------------------------------------------

func TestParsePlain(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParsePlain})
	out := p(`anything [12:00] {"json": true}`)
	require.Equal(t, ParsedLine{}, out)
	require.Nil(t, out.Fields)
	require.Empty(t, out.Content)
	require.False(t, out.TsOK)
}

// ---------------------------------------------------------------------------
// json
// ---------------------------------------------------------------------------

func TestParseJSON_Flatten(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseJSON})
	out := p(`{"level":"info","http":{"status":200,"req":{"method":"GET"}},"tags":["a","b"],"ok":true,"nothing":null}`)

	require.Equal(t, "info", out.Fields["level"])
	require.Equal(t, "200", out.Fields["http.status"])
	require.Equal(t, "GET", out.Fields["http.req.method"])
	require.Equal(t, `["a","b"]`, out.Fields["tags"])
	require.Equal(t, "true", out.Fields["ok"])
	require.Equal(t, "", out.Fields["nothing"])
	// Raw line stays the content; no timestamp in this object.
	require.Empty(t, out.Content)
	require.False(t, out.TsOK)
}

func TestParseJSON_ArraysAndEmptyObjects(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseJSON})
	out := p(`{"items":[{"a":1}],"empty":{},"nums":[1,1.5]}`)

	require.Equal(t, `[{"a":1}]`, out.Fields["items"])
	require.Equal(t, "{}", out.Fields["empty"])
	require.Equal(t, `[1,1.5]`, out.Fields["nums"])
}

func TestParseJSON_Timestamps(t *testing.T) {
	cases := []struct {
		name   string
		line   string
		spec   ParseSpec
		want   time.Time
		wantOK bool
	}{
		{
			name: "rfc3339 via ts_field",
			line: `{"when":"2026-12-11T10:00:00Z"}`,
			spec: ParseSpec{Type: ParseJSON, TsField: "when"},
			want: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC), wantOK: true,
		},
		{
			name: "rfc3339nano",
			line: `{"when":"2026-12-11T10:00:00.123456789Z"}`,
			spec: ParseSpec{Type: ParseJSON, TsField: "when"},
			want: time.Date(2026, 12, 11, 10, 0, 0, 123456789, time.UTC), wantOK: true,
		},
		{
			name: "rfc3339 with offset",
			line: `{"when":"2026-12-11T12:00:00+02:00"}`,
			spec: ParseSpec{Type: ParseJSON, TsField: "when"},
			want: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC), wantOK: true,
		},
		{
			name: "space separated bare",
			line: `{"when":"2026-12-11 10:00:00"}`,
			spec: ParseSpec{Type: ParseJSON, TsField: "when"},
			want: time.Date(2026, 12, 11, 10, 0, 0, 0, time.Local), wantOK: true,
		},
		{
			name: "space separated with fraction",
			line: `{"when":"2026-12-11 10:00:00.5"}`,
			spec: ParseSpec{Type: ParseJSON, TsField: "when"},
			want: time.Date(2026, 12, 11, 10, 0, 0, 500000000, time.Local), wantOK: true,
		},
		{
			name: "space separated with Z",
			line: `{"when":"2026-12-11 10:00:00Z"}`,
			spec: ParseSpec{Type: ParseJSON, TsField: "when"},
			want: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC), wantOK: true,
		},
		{
			name: "space separated with named zone",
			line: `{"when":"2026-12-11 10:00:00 UTC"}`,
			spec: ParseSpec{Type: ParseJSON, TsField: "when"},
			want: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC), wantOK: true,
		},
		{
			name: "epoch seconds string",
			line: `{"when":"1700000000"}`,
			spec: ParseSpec{Type: ParseJSON, TsField: "when"},
			want: time.Unix(1700000000, 0), wantOK: true,
		},
		{
			name: "epoch seconds number",
			line: `{"when":1700000000}`,
			spec: ParseSpec{Type: ParseJSON, TsField: "when"},
			want: time.Unix(1700000000, 0), wantOK: true,
		},
		{
			name: "epoch milliseconds",
			line: `{"when":1700000000000}`,
			spec: ParseSpec{Type: ParseJSON, TsField: "when"},
			want: time.Unix(1700000000, 0), wantOK: true,
		},
		{
			name: "epoch microseconds",
			line: `{"when":1700000000000000}`,
			spec: ParseSpec{Type: ParseJSON, TsField: "when"},
			want: time.Unix(1700000000, 0), wantOK: true,
		},
		{
			name: "epoch nanoseconds",
			line: `{"when":1700000000000000000}`,
			spec: ParseSpec{Type: ParseJSON, TsField: "when"},
			want: time.Unix(1700000000, 0), wantOK: true,
		},
		{
			name: "explicit ts_format layout",
			line: `{"when":"2026/12/11"}`,
			spec: ParseSpec{Type: ParseJSON, TsField: "when", TsFormat: "2006/01/02"},
			want: time.Date(2026, 12, 11, 0, 0, 0, 0, time.Local), wantOK: true,
		},
		{
			name:   "ts_format rejects other formats",
			line:   `{"when":"2026-12-11"}`,
			spec:   ParseSpec{Type: ParseJSON, TsField: "when", TsFormat: "2006/01/02"},
			wantOK: false,
		},
		{
			name: "well-known key time",
			line: `{"time":"2026-12-11T10:00:00Z"}`,
			spec: ParseSpec{Type: ParseJSON},
			want: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC), wantOK: true,
		},
		{
			name: "well-known key @timestamp",
			line: `{"@timestamp":"2026-12-11T10:00:00Z"}`,
			spec: ParseSpec{Type: ParseJSON},
			want: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC), wantOK: true,
		},
		{
			name: "well-known keys tried in order",
			line: `{"_logdy_ts":"1700000000","time":"2000-01-01T00:00:00Z"}`,
			spec: ParseSpec{Type: ParseJSON},
			want: time.Unix(1700000000, 0), wantOK: true,
		},
		{
			name:   "unparseable value keeps fields but no ts",
			line:   `{"when":"not a time"}`,
			spec:   ParseSpec{Type: ParseJSON, TsField: "when"},
			wantOK: false,
		},
		{
			name:   "no timestamp key at all",
			line:   `{"level":"info"}`,
			spec:   ParseSpec{Type: ParseJSON},
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := mustParser(t, tc.spec)
			out := p(tc.line)
			require.NotNil(t, out.Fields)
			require.Equal(t, tc.wantOK, out.TsOK)
			if tc.wantOK {
				require.True(t, tc.want.Equal(out.Ts), "want %v, got %v", tc.want, out.Ts)
			}
		})
	}
}

func TestParseJSON_UnparseableFallsBack(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseJSON})
	for _, line := range []string{
		`not json`,
		`{invalid`,
		`[1,2]`,           // not an object
		`null`,            // JSON, but not an object
		`{"a":1} {"b":2}`, // two objects on one line
		`{"a":1} x`,       // trailing garbage
		``,                // empty line
	} {
		out := p(line)
		require.Nil(t, out.Fields, "line %q", line)
		require.Empty(t, out.Content, "line %q", line)
		require.False(t, out.TsOK, "line %q", line)
	}
}

// ---------------------------------------------------------------------------
// log_format
// ---------------------------------------------------------------------------

func TestParseLogFmt(t *testing.T) {
	p := mustParser(t, ParseSpec{
		Type:   ParseLogFmt,
		Format: `$remote_addr - $remote_user [$time_local] "$request" $status $body_bytes_sent`,
	})
	out := p(`203.0.113.5 - alice [11/Dec/2026:10:00:00 +0000] "DELETE /api/v1/items/42 HTTP/1.1" 204 0`)

	require.Equal(t, "203.0.113.5", out.Fields["remote_addr"])
	require.Equal(t, "alice", out.Fields["remote_user"])
	require.Equal(t, "11/Dec/2026:10:00:00 +0000", out.Fields["time_local"])
	require.Equal(t, "DELETE /api/v1/items/42 HTTP/1.1", out.Fields["request"])
	require.Equal(t, "204", out.Fields["status"])
	require.Equal(t, "0", out.Fields["body_bytes_sent"])
	// request is split into method/path/proto
	require.Equal(t, "DELETE", out.Fields["request_method"])
	require.Equal(t, "/api/v1/items/42", out.Fields["request_path"])
	require.Equal(t, "HTTP/1.1", out.Fields["request_proto"])
	// raw line stays the content, and no timestamp is extracted without a ts_field
	require.Empty(t, out.Content)
	require.False(t, out.TsOK)
}

func TestParseLogFmt_DuplicateVariables(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseLogFmt, Format: `$a $a $b`})
	out := p(`1 2 3`)
	require.Equal(t, "1", out.Fields["a"])
	require.Equal(t, "2", out.Fields["a_2"])
	require.Equal(t, "3", out.Fields["b"])
}

func TestParseLogFmt_WithTsField(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseLogFmt, Format: `$ts $msg`, TsField: "ts"})
	out := p(`1700000000 hello`)
	require.Equal(t, "1700000000", out.Fields["ts"])
	require.Equal(t, "hello", out.Fields["msg"])
	require.True(t, out.TsOK)
	require.True(t, time.Unix(1700000000, 0).Equal(out.Ts))
}

func TestParseLogFmt_UnparseableFallsBack(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseLogFmt, Format: `$a $b`})
	out := p(`nope`)
	require.Nil(t, out.Fields)
}

// ---------------------------------------------------------------------------
// combined log format
// ---------------------------------------------------------------------------

func TestParseCLF(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseCLF})
	out := p(`127.0.0.1 - frank [10/Oct/2000:13:55:36 -0700] "GET /apache_pb.gif HTTP/1.0" 200 2326 "http://www.example.com/start.html" "Mozilla/4.08 [en] (Win98; I ;Nav)"`)

	require.Equal(t, "127.0.0.1", out.Fields["remote_addr"])
	require.Equal(t, "frank", out.Fields["remote_user"])
	require.Equal(t, "10/Oct/2000:13:55:36 -0700", out.Fields["time_local"])
	require.Equal(t, "GET /apache_pb.gif HTTP/1.0", out.Fields["request"])
	require.Equal(t, "200", out.Fields["status"])
	require.Equal(t, "2326", out.Fields["body_bytes_sent"])
	require.Equal(t, "http://www.example.com/start.html", out.Fields["http_referer"])
	require.Equal(t, "Mozilla/4.08 [en] (Win98; I ;Nav)", out.Fields["http_user_agent"])
	require.Equal(t, "GET", out.Fields["request_method"])
	require.Equal(t, "/apache_pb.gif", out.Fields["request_path"])
	require.Equal(t, "HTTP/1.0", out.Fields["request_proto"])

	// time_local becomes the event time
	require.True(t, out.TsOK)
	want := time.Date(2000, 10, 10, 13, 55, 36, 0, time.FixedZone("", -7*3600))
	require.True(t, want.Equal(out.Ts), "want %v, got %v", want, out.Ts)
}

func TestParseCLF_UnparseableFallsBack(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseCLF})
	out := p(`garbage in, nothing out`)
	require.Nil(t, out.Fields)
	require.False(t, out.TsOK)
}

// ---------------------------------------------------------------------------
// syslog
// ---------------------------------------------------------------------------

func TestParseSyslog_RFC3164(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseSyslog})
	out := p(`<34>Oct 11 22:14:15 mymachine su[1234]: 'su root' failed for lonvick on /dev/pts/8`)

	require.Equal(t, "'su root' failed for lonvick on /dev/pts/8", out.Content)
	require.Equal(t, "34", out.Fields["priority"])
	require.Equal(t, "4", out.Fields["facility"])
	require.Equal(t, "2", out.Fields["severity"])
	require.Equal(t, "crit", out.Fields["severity_text"])
	require.Equal(t, "mymachine", out.Fields["hostname"])
	require.Equal(t, "su", out.Fields["tag"])
	require.Equal(t, "1234", out.Fields["pid"])
	require.Equal(t, "'su root' failed for lonvick on /dev/pts/8", out.Fields["message"])

	// RFC3164 has no year: it is inferred from the current year, in Local.
	require.True(t, out.TsOK)
	now := time.Now()
	want := time.Date(now.Year(), time.October, 11, 22, 14, 15, 0, time.Local)
	require.True(t, want.Equal(out.Ts), "want %v, got %v", want, out.Ts)
}

func TestParseSyslog_RFC3164_SpacePaddedDayNoPid(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseSyslog})
	out := p(`<13>Jun  7 12:00:00 host app: hello world`)

	require.Equal(t, "hello world", out.Content)
	require.Equal(t, "notice", out.Fields["severity_text"]) // 13 % 8 == 5
	require.Equal(t, "host", out.Fields["hostname"])
	require.Equal(t, "app", out.Fields["tag"])
	require.Equal(t, "", out.Fields["pid"])
	require.True(t, out.TsOK)
	require.Equal(t, time.June, out.Ts.Month())
	require.Equal(t, 7, out.Ts.Day())
}

func TestParseSyslog_RFC5424(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseSyslog})
	out := p(`<34>1 2003-10-11T22:14:15.003Z mymachine.example.com su - ID47 - 'su root' failed for lonvick on /dev/pts/8`)

	require.Equal(t, "'su root' failed for lonvick on /dev/pts/8", out.Content)
	require.Equal(t, "34", out.Fields["priority"])
	require.Equal(t, "4", out.Fields["facility"])
	require.Equal(t, "2", out.Fields["severity"])
	require.Equal(t, "crit", out.Fields["severity_text"])
	require.Equal(t, "1", out.Fields["version"])
	require.Equal(t, "mymachine.example.com", out.Fields["hostname"])
	require.Equal(t, "su", out.Fields["tag"])
	require.Equal(t, "", out.Fields["pid"]) // PROCID is NILVALUE
	require.Equal(t, "'su root' failed for lonvick on /dev/pts/8", out.Fields["message"])

	require.True(t, out.TsOK)
	want := time.Date(2003, 10, 11, 22, 14, 15, 3000000, time.UTC)
	require.True(t, want.Equal(out.Ts), "want %v, got %v", want, out.Ts)
}

func TestParseSyslog_RFC5424_StructuredData(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseSyslog})
	out := p(`<165>1 2003-10-11T22:14:15.003Z host evntslog 111 ID47 [exampleSDID@32473 iut="3" eventSource="Application"] An application event log entry...`)

	require.Equal(t, "An application event log entry...", out.Content)
	require.Equal(t, "notice", out.Fields["severity_text"]) // 165 % 8 == 5
	require.Equal(t, "20", out.Fields["facility"])          // 165 / 8 == 20
	require.Equal(t, "1", out.Fields["version"])
	require.Equal(t, "host", out.Fields["hostname"])
	require.Equal(t, "evntslog", out.Fields["tag"])
	require.Equal(t, "111", out.Fields["pid"])
	require.True(t, out.TsOK)
}

func TestParseSyslog_RFC5424_NilTimestamp(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseSyslog})
	out := p(`<34>1 - host app - - -`)

	require.Equal(t, "app", out.Fields["tag"])
	require.Equal(t, "", out.Fields["message"])
	require.False(t, out.TsOK) // NILVALUE timestamp is not a time
}

func TestParseSyslog_UnparseableFallsBack(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseSyslog})
	for _, line := range []string{
		`hello world`,        // no <PRI>
		`<9999>too big`,      // PRI longer than three digits
		`<34>### not syslog`, // matches neither flavour
	} {
		out := p(line)
		require.Nil(t, out.Fields, "line %q", line)
		require.Empty(t, out.Content, "line %q", line)
	}
}

// ---------------------------------------------------------------------------
// CRI
// ---------------------------------------------------------------------------

func TestParseCRI(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseCRI})
	out := p(`2026-12-11T10:00:00.123456789Z stdout F hello world`)

	require.Equal(t, "hello world", out.Content)
	require.Equal(t, "stdout", out.Fields["stream"])
	require.Equal(t, "false", out.Fields["partial"])
	require.True(t, out.TsOK)
	want := time.Date(2026, 12, 11, 10, 0, 0, 123456789, time.UTC)
	require.True(t, want.Equal(out.Ts), "want %v, got %v", want, out.Ts)
}

func TestParseCRI_PartialLine(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseCRI})
	out := p(`2026-12-11T10:00:00.123456789Z stderr P a partial line`)

	require.Equal(t, "a partial line", out.Content)
	require.Equal(t, "stderr", out.Fields["stream"])
	require.Equal(t, "true", out.Fields["partial"])
	require.True(t, out.TsOK)
}

func TestParseCRI_EmptyMessageAndBadTs(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseCRI})

	out := p(`2026-12-11T10:00:00.123456789Z stdout F`)
	require.NotNil(t, out.Fields)
	require.Equal(t, "stdout", out.Fields["stream"])
	require.Empty(t, out.Content)

	// The shape matches but the timestamp is garbage: fields survive, no Ts.
	out = p(`notatimestamp stdout F hi`)
	require.NotNil(t, out.Fields)
	require.Equal(t, "hi", out.Content)
	require.False(t, out.TsOK)
}

func TestParseCRI_UnparseableFallsBack(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseCRI})
	out := p(`not a cri line`)
	require.Nil(t, out.Fields)
}

// ---------------------------------------------------------------------------
// regex
// ---------------------------------------------------------------------------

func TestParseRegex(t *testing.T) {
	p := mustParser(t, ParseSpec{
		Type:    ParseRegex,
		Pattern: `^(?P<lvl>[A-Z]+) (?P<ts>\d+) (?P<msg>.+)$`,
		TsField: "ts",
	})
	out := p(`INFO 1700000000 something happened`)

	require.Equal(t, "INFO", out.Fields["lvl"])
	require.Equal(t, "1700000000", out.Fields["ts"])
	require.Equal(t, "something happened", out.Fields["msg"])
	require.Empty(t, out.Content)
	require.True(t, out.TsOK)
	require.True(t, time.Unix(1700000000, 0).Equal(out.Ts))
}

func TestParseRegex_TsFormat(t *testing.T) {
	p := mustParser(t, ParseSpec{
		Type:     ParseRegex,
		Pattern:  `^(?P<when>\S+) (?P<msg>.+)$`,
		TsField:  "when",
		TsFormat: "2006-01-02",
	})
	out := p(`2026-12-11 hello there`)

	require.Equal(t, "hello there", out.Fields["msg"])
	require.True(t, out.TsOK)
	want := time.Date(2026, 12, 11, 0, 0, 0, 0, time.Local)
	require.True(t, want.Equal(out.Ts))
}

func TestParseRegex_UnparseableFallsBack(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseRegex, Pattern: `^(?P<x>\d+)$`})
	out := p(`not digits`)
	require.Nil(t, out.Fields)
}

// ---------------------------------------------------------------------------
// key=value (auditd)
// ---------------------------------------------------------------------------

func TestParseKeyValue_AuditdLine(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseKeyValue})
	out := p(`type=SYSCALL msg=audit(1234567890.123:456): arch=c000003e syscall=59 success=yes comm="useradd" exe="/usr/sbin/useradd" key="password changes"`)

	require.Empty(t, out.Content)
	// pairs before and after the audit envelope
	require.Equal(t, "SYSCALL", out.Fields["type"])
	require.Equal(t, "audit(1234567890.123:456)", out.Fields["msg"])
	require.Equal(t, "c000003e", out.Fields["arch"])
	require.Equal(t, "59", out.Fields["syscall"])
	require.Equal(t, "yes", out.Fields["success"])
	// quoted values lose their quotes, spaces and all
	require.Equal(t, "useradd", out.Fields["comm"])
	require.Equal(t, "/usr/sbin/useradd", out.Fields["exe"])
	require.Equal(t, "password changes", out.Fields["key"])

	// seconds.millis from the envelope becomes the event time
	require.True(t, out.TsOK)
	want := time.Unix(1234567890, 123*int64(time.Millisecond))
	require.True(t, want.Equal(out.Ts), "want %v, got %v", want, out.Ts)
}

func TestParseKeyValue_EnvelopeWithoutFraction(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseKeyValue})
	out := p(`type=USER_AUTH msg=audit(1234567890:9): op=PAM`)

	require.Equal(t, "USER_AUTH", out.Fields["type"])
	require.Equal(t, "audit(1234567890:9)", out.Fields["msg"])
	require.Equal(t, "PAM", out.Fields["op"])
	require.True(t, out.TsOK)
	require.True(t, time.Unix(1234567890, 0).Equal(out.Ts))
}

func TestParseKeyValue_QuotingAndEscapes(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseKeyValue})
	out := p(`note='hello world' msg="say \"hi\"" x=1`)

	require.Equal(t, "hello world", out.Fields["note"])
	require.Equal(t, `say "hi"`, out.Fields["msg"])
	require.Equal(t, "1", out.Fields["x"])
	require.False(t, out.TsOK) // no audit envelope
}

func TestParseKeyValue_FallbackToTsField(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseKeyValue, TsField: "ts"})
	out := p(`ts=1700000000 foo=bar`)

	require.Equal(t, "bar", out.Fields["foo"])
	require.True(t, out.TsOK)
	require.True(t, time.Unix(1700000000, 0).Equal(out.Ts))
}

func TestParseKeyValue_UnparseableFallsBack(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseKeyValue})
	out := p(`just words, no pairs at all`)
	require.Nil(t, out.Fields)
}

// ---------------------------------------------------------------------------
// ParseWith errors
// ---------------------------------------------------------------------------

func TestParseWith_Errors(t *testing.T) {
	_, err := ParseWith(ParseSpec{Type: "nope"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknown parse type")

	_, err = ParseWith(ParseSpec{Type: ParseLogFmt})
	require.Error(t, err)
	require.Contains(t, err.Error(), "format")

	_, err = ParseWith(ParseSpec{Type: ParseLogFmt, Format: "${unclosed"})
	require.Error(t, err)

	_, err = ParseWith(ParseSpec{Type: ParseRegex})
	require.Error(t, err)
	require.Contains(t, err.Error(), "pattern")

	_, err = ParseWith(ParseSpec{Type: ParseRegex, Pattern: "("})
	require.Error(t, err)
	require.Contains(t, err.Error(), "bad regex pattern")
}

func TestParseWith_EmptyTypeIsPlain(t *testing.T) {
	p := mustParser(t, ParseSpec{})
	require.Equal(t, ParsedLine{}, p(`whatever`))
}
