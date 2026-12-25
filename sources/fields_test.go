package sources

import (
	"errors"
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

func TestParseSyslog_ISOTimestamp(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseSyslog})
	cases := []struct {
		name, line, tag, pid, message string
		want                          time.Time
	}{
		{
			"with a pid",
			`2026-12-11T10:02:00.123456+01:00 web01 sshd[2189]: Accepted password for root`,
			"sshd", "2189", "Accepted password for root",
			time.Date(2026, time.December, 11, 9, 2, 0, 123456000, time.UTC),
		},
		{
			"without a pid",
			`2026-12-11T10:02:00Z web01 kernel: [    0.000000] Linux version 6.8.0`,
			"kernel", "", "[    0.000000] Linux version 6.8.0",
			time.Date(2026, time.December, 11, 10, 2, 0, 0, time.UTC),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := p(tc.line)
			require.Equal(t, tc.message, out.Content)
			require.Equal(t, "web01", out.Fields["hostname"])
			require.Equal(t, tc.tag, out.Fields["tag"])
			require.Equal(t, tc.pid, out.Fields["pid"])
			require.Equal(t, tc.message, out.Fields["message"])
			require.NotContains(t, out.Fields, "priority")
			require.True(t, out.TsOK)
			require.True(t, tc.want.Equal(out.Ts), "want %v, got %v", tc.want, out.Ts)
		})
	}

	// forwarded lines carry the same layout after <PRI>
	out := p(`<38>2026-12-11T10:02:00.123456+01:00 web01 sshd[2189]: Accepted password for root`)
	require.Equal(t, "info", out.Fields["severity_text"])
	require.Equal(t, "sshd", out.Fields["tag"])

	// a timestamp that is not a time of day is rejected
	require.Nil(t, p(`2026-12-11T99:99:99Z web01 sshd[2189]: hello`).Fields)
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

// ---------------------------------------------------------------------------
// parser edges and helpers
// ---------------------------------------------------------------------------

// A '$' that starts no variable is a literal of the format.
func TestLogFormatToRegexp_DollarLiteral(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseLogFmt, Format: `cost $ $msg`})
	out := p(`cost $ 42`)
	require.NotNil(t, out.Fields)
	require.Equal(t, "42", out.Fields["msg"])

	// a format that ends in a literal '$'
	re, err := LogFormatToRegexp(`price $`)
	require.NoError(t, err)
	require.NotNil(t, re.FindStringSubmatch(`price $`))
	require.Nil(t, re.FindStringSubmatch(`price 100`))
}

func TestSplitRequest_Arity(t *testing.T) {
	// no request field at all
	fields := map[string]string{}
	splitRequest(fields)
	require.Empty(t, fields)

	// a request that is not METHOD PATH PROTO is left alone
	for _, req := range []string{"GET", "GET /x", "GET /x HTTP/1.1 extra"} {
		fields = map[string]string{"request": req}
		splitRequest(fields)
		require.Equal(t, req, fields["request"])
		require.NotContains(t, fields, "request_method", req)
		require.NotContains(t, fields, "request_path", req)
		require.NotContains(t, fields, "request_proto", req)
	}

	fields = map[string]string{"request": "GET /x HTTP/1.1"}
	splitRequest(fields)
	require.Equal(t, "GET", fields["request_method"])
	require.Equal(t, "/x", fields["request_path"])
	require.Equal(t, "HTTP/1.1", fields["request_proto"])
}

func TestTsFromFields_EmptyMap(t *testing.T) {
	_, ok := tsFromFields(map[string]string{}, "", "")
	require.False(t, ok)
}

func TestEpochAndFractionEdges(t *testing.T) {
	// an epoch whose integer part overflows int64 is not a time
	_, ok := epochToTime("99999999999999999999999999")
	require.False(t, ok)
	_, ok = parseAutoTs("99999999999999999999999999")
	require.False(t, ok)

	// more than nine fractional digits truncate to nanoseconds
	require.Equal(t, int64(123456789), fracToNanos("1234567890123"))
	require.Equal(t, int64(500000000), fracToNanos("5"))
	require.Equal(t, int64(0), fracToNanos(""))
	// a non-numeric fraction cannot convert: zero, not a panic
	require.Equal(t, int64(0), fracToNanos("abc"))

	want, ok := parseAutoTs("1700000000.1234567890123")
	require.True(t, ok)
	require.True(t, time.Unix(1700000000, 123456789).Equal(want))
}

func TestFlattenJSONFast_InvalidAndMinify(t *testing.T) {
	for _, line := range []string{
		`not json`,
		`{"a":1`,
		`[1,2]`,
		`{"a":"\q"}`, // invalid escape: the string decoder rejects it
	} {
		out := map[string]string{}
		require.Error(t, flattenJSONFast("", []byte(line), out), "line %q", line)
	}

	out := map[string]string{}
	require.NoError(t, flattenJSONFast("", []byte(`{"arr":["a\"b", "c\\d"], "obj":{"x": 1}}`), out))
	require.Equal(t, `["a\"b","c\\d"]`, out["arr"])
	require.Equal(t, "1", out["obj.x"])
	require.NotContains(t, out, "obj", "a non-empty object flattens into its children")
}

func TestMinifyJSONRaw(t *testing.T) {
	cases := []struct{ in, want string }{
		{`[1, 2, 3]`, `[1,2,3]`},
		{`{"a": "b c"}`, `{"a":"b c"}`},
		{`["a\"b", "c\\d"]`, `["a\"b","c\\d"]`},
		{"[1,\n\t2]", "[1,2]"},
		{`[ ]`, `[]`},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, minifyJSONRaw([]byte(tc.in)), "%q", tc.in)
	}
}

func TestReadKVValue_Edges(t *testing.T) {
	// the value starts at the end of the line
	v, next := readKVValue("k=", 2)
	require.Equal(t, "", v)
	require.Equal(t, 2, next)

	// an unterminated quote consumes the rest of the line
	const unterminated = `a="unterminated`
	v, next = readKVValue(unterminated, 2)
	require.Equal(t, "unterminated", v)
	require.Equal(t, len(unterminated), next)

	// a trailing backslash before the end is kept verbatim
	const trailing = `a="abc\`
	v, next = readKVValue(trailing, 2)
	require.Equal(t, `abc\`, v)
	require.Equal(t, len(trailing), next)

	// known escapes decode, an unknown escape is kept as backslash+char
	v, next = readKVValue(`a="x\"y\\z\n"`, 2)
	require.Equal(t, `x"y\z\n`, v)
	require.Equal(t, len(`a="x\"y\\z\n"`), next)

	// single quotes work the same way
	v, _ = readKVValue(`a='it\'s'`, 2)
	require.Equal(t, "it's", v)

	// unquoted values end at whitespace
	v, next = readKVValue("a=one\ttwo", 2)
	require.Equal(t, "one", v)
	require.Equal(t, 5, next)
}

func TestAuditTs_Edges(t *testing.T) {
	cases := []struct {
		in     string
		wantOK bool
		want   time.Time
	}{
		{"123.123", true, time.Unix(123, 123*int64(time.Millisecond))},
		{"123.123456", true, time.Unix(123, 123*int64(time.Millisecond))}, // >3 digits truncate
		{"123.4", true, time.Unix(123, 400*int64(time.Millisecond))},      // short fraction pads
		{"123", true, time.Unix(123, 0)},
		{"abc.123", false, time.Time{}}, // bad seconds
		{"123.abc", false, time.Time{}}, // bad fraction
	}
	for _, tc := range cases {
		got, ok := auditTs(tc.in)
		require.Equal(t, tc.wantOK, ok, "%q", tc.in)
		if tc.wantOK {
			require.True(t, tc.want.Equal(got), "%q: want %v, got %v", tc.in, tc.want, got)
		}
	}
}

func TestParseEpochBytes_Edges(t *testing.T) {
	got, ok := parseEpochBytes([]byte("1700000000.1234567890123"))
	require.True(t, ok)
	want, ok := parseEpochBytes([]byte("1700000000.123456789"))
	require.True(t, ok)
	require.True(t, want.Equal(got), "fraction beyond nanoseconds is truncated")

	for _, in := range []string{
		"",                     // empty
		"-1",                   // negative
		".5",                   // no integer digits
		"12a",                  // non-digit
		"1.2.3",                // two dots
		"123.",                 // dangling dot
		"99999999999999999999", // integer overflow
	} {
		_, ok := parseEpochBytes([]byte(in))
		require.False(t, ok, "input %q", in)
	}
}

func TestParseIsoBytes_Edges(t *testing.T) {
	for _, in := range []string{
		"2026-12-11T20:12:12+ab:00", // non-digit offset
		"2026-12-11T20:12:12+02:60", // minute out of range
		"2026-12-11T20:12:12+24:00", // hour out of range
		"2026-12-11T20:12:12 UTC",   // named zone: left to the string parser
		"2026-12-11T20:12:12.1234567890Z",
		"2026-12-11T20:12:12.",
		"2026-12-11t20:12:12z",
	} {
		_, ok := parseIsoBytes([]byte(in))
		require.False(t, ok, "input %q", in)
	}
}

func TestLooksLike5424(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"", false},
		{"1234 rest", false}, // longer than a version
		{"1 host", true},
		{"12", true},
		{"12x", false},
		{"abc", false},
		{"-", false},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, looksLike5424(tc.in), "%q", tc.in)
	}
}

func TestParseSyslog_Edges(t *testing.T) {
	p := mustParser(t, ParseSpec{Type: ParseSyslog})

	// Three-digit PRI is accepted and decoded: 999 = facility 124, severity 7.
	out := p(`<999>Oct 11 22:14:15 host app: hello`)
	require.NotNil(t, out.Fields)
	require.Equal(t, "999", out.Fields["priority"])
	require.Equal(t, "124", out.Fields["facility"])
	require.Equal(t, "7", out.Fields["severity"])
	require.Equal(t, "debug", out.Fields["severity_text"])
	require.Equal(t, "hello", out.Content)

	// Four digits is not a PRI: the line is not syslog at all.
	out = p(`<1000>Oct 11 22:14:15 host app: hello`)
	require.Nil(t, out.Fields)

	// an unknown month abbreviation matches the shape but is not a date
	out = p(`<34>Foo 11 22:14:15 host app: hello`)
	require.Nil(t, out.Fields)

	// a clock that is not a time of day is rejected
	out = p(`<34>Jan 11 99:99:99 host app: hello`)
	require.Nil(t, out.Fields)

	// RFC5424 with a garbage timestamp keeps its fields, without a Ts
	out = p(`<34>1 not-a-date host app - - - message`)
	require.NotNil(t, out.Fields)
	require.Equal(t, "message", out.Content)
	require.Equal(t, "1", out.Fields["version"])
	require.False(t, out.TsOK)
}

func TestDaysInMonth(t *testing.T) {
	cases := []struct {
		year, month, want int
	}{
		{2026, 1, 31}, {2026, 3, 31}, {2026, 5, 31}, {2026, 7, 31},
		{2026, 8, 31}, {2026, 10, 31}, {2026, 12, 31},
		{2026, 4, 30}, {2026, 6, 30}, {2026, 9, 30}, {2026, 11, 30},
		{2026, 2, 28}, {2024, 2, 29},
		{2000, 2, 29}, // divisible by 400
		{1900, 2, 28}, // divisible by 100 but not 400
		{2026, 0, 0}, {2026, 13, 0},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, daysInMonth(tc.year, tc.month),
			"daysInMonth(%d, %d)", tc.year, tc.month)
	}
}

func TestBootWallClock(t *testing.T) {
	orig := readUptime
	t.Cleanup(func() { readUptime = orig })

	// The real seam reads the kernel source when the host has one; the result
	// is platform-dependent, but the call must stay safe either way.
	if got, ok := bootWallClock(); ok {
		require.False(t, got.IsZero())
	}

	cases := []struct {
		name   string
		data   string
		err    error
		wantOK bool
	}{
		{"read error", "", errors.New("no /proc/uptime"), false},
		{"empty file", "", nil, false},
		{"unparseable uptime", "abc 1.0\n", nil, false},
		{"negative uptime", "-5.0 1.0\n", nil, false},
		{"valid", "1234.50 200.00\n", nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data, err := tc.data, tc.err
			readUptime = func() ([]byte, error) {
				if err != nil {
					return nil, err
				}
				return []byte(data), nil
			}
			got, ok := bootWallClock()
			require.Equal(t, tc.wantOK, ok)
			if !tc.wantOK {
				require.True(t, got.IsZero())
				return
			}
			// bootWallClock computes from "now": allow a tiny scheduling delta.
			want := time.Now().Add(-1234500 * time.Millisecond)
			require.WithinDuration(t, want, got, 2*time.Second)
		})
	}
}
