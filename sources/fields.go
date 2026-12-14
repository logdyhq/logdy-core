package sources

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/buger/jsonparser"
)

// ParsedLine is what a parser extracts from one raw line. Content is the
// message text to show (empty = keep the raw line as-is); Fields are the
// extracted fields used for labelling; Ts/TsOK carry the event time when the
// line had a parseable one.
type ParsedLine struct {
	Content string
	Fields  map[string]string
	Ts      time.Time
	TsOK    bool
	// Free returns the Fields map to its pool once the caller is done
	// reading it. The hot path (a file load) parses every line; without a
	// pool each line allocates a fresh map that the GC carries.
	Free func(map[string]string)
}

// LineParser parses one line. It never fails hard: an unparseable line comes
// back with nil Fields and empty Content (caller keeps the raw line).
type LineParser func(line string) ParsedLine

// unparseable is the fallback every parser returns for a line it cannot make
// sense of: nil Fields and empty Content, so the caller keeps the raw line.
func unparseable() ParsedLine {
	return ParsedLine{}
}

// ---------------------------------------------------------------------------
// nginx log_format compilation
// ---------------------------------------------------------------------------

// logVarName matches a `$name` variable reference at the start of the string.
var logVarName = regexp.MustCompile(`^\$([A-Za-z0-9_]+)`)

// logVarBraced matches a `${name}` variable reference at the start of the string.
var logVarBraced = regexp.MustCompile(`^\$\{([A-Za-z0-9_]+)\}`)

// LogFormatToRegexp compiles an nginx log_format string like
// '$remote_addr - $remote_user [$time_local] "$request" $status $body_bytes_sent' into a
// regexp whose named groups are the variable names without '$' (remote_addr, ...).
// Literals are regex-quoted. Duplicate variables get _2, _3 suffixes. A variable
// followed by a literal captures non-greedily so the literal still matches.
//
// The regexp is anchored at both ends. For robustness the whole format is
// accepted wrapped in a single pair of single quotes (as it appears in
// `log_format name '…';` snippets); the wrapper is stripped only when the
// format both starts and ends with ' and contains exactly those two quotes, so
// formats whose own literals are single-quoted are never mangled.
func LogFormatToRegexp(format string) (*regexp.Regexp, error) {
	format = trimQuoteWrapper(format)
	if format == "" {
		return nil, fmt.Errorf("log format is empty")
	}

	tokens, err := tokenizeLogFormat(format)
	if err != nil {
		return nil, err
	}

	// Collect every variable name so dedupe suffixes (_2, _3) never collide
	// with a variable that is literally called name_2 in the format.
	reserved := map[string]bool{}
	for _, tok := range tokens {
		if tok.varName != "" {
			reserved[tok.varName] = true
		}
	}

	// Build the regexp.
	used := map[string]bool{}
	seen := map[string]int{}
	var b strings.Builder
	b.WriteString(`^`)
	for i, tok := range tokens {
		if tok.varName == "" {
			b.WriteString(regexp.QuoteMeta(tok.literal))
			continue
		}
		group := tok.varName
		if seen[tok.varName] > 0 {
			// Duplicate variable: name_2, name_3, ... skipping any name the
			// format itself uses as a variable.
			for n := seen[tok.varName] + 1; ; n++ {
				candidate := fmt.Sprintf("%s_%d", tok.varName, n)
				if !reserved[candidate] && !used[candidate] {
					group = candidate
					break
				}
			}
		}
		seen[tok.varName]++
		used[group] = true

		// A variable followed by more format captures non-greedily so the
		// literal after it still matches; a trailing variable takes the rest.
		capture := `.*`
		if i < len(tokens)-1 {
			capture = `.*?`
		}
		b.WriteString(`(?P<` + group + `>` + capture + `)`)
	}
	b.WriteString(`$`)

	return regexp.Compile(b.String())
}

// logToken is one piece of a log_format string: either a literal or a
// variable reference.
type logToken struct {
	literal string
	varName string
}

// tokenizeLogFormat splits a log_format string into literal and variable
// tokens. `$name` and `${name}` are variables; a '$' that starts neither is a
// literal. An unterminated `${` is an error.
func tokenizeLogFormat(format string) ([]logToken, error) {
	var tokens []logToken
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			tokens = append(tokens, logToken{literal: lit.String()})
			lit.Reset()
		}
	}
	for i := 0; i < len(format); {
		if format[i] != '$' {
			lit.WriteByte(format[i])
			i++
			continue
		}
		rest := format[i:]
		if m := logVarBraced.FindStringSubmatch(rest); m != nil {
			flush()
			tokens = append(tokens, logToken{varName: m[1]})
			i += len(m[0])
			continue
		}
		if strings.HasPrefix(rest, "${") {
			return nil, fmt.Errorf("unterminated ${ in log format %q", format)
		}
		if m := logVarName.FindStringSubmatch(rest); m != nil {
			flush()
			tokens = append(tokens, logToken{varName: m[1]})
			i += len(m[0])
			continue
		}
		lit.WriteByte('$')
		i++
	}
	flush()
	return tokens, nil
}

// trimQuoteWrapper strips one enclosing pair of single quotes when the format
// is exactly '…' with no other single quotes inside.
func trimQuoteWrapper(s string) string {
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' && strings.Count(s, "'") == 2 {
		return s[1 : len(s)-1]
	}
	return s
}

// ---------------------------------------------------------------------------
// shared helpers
// ---------------------------------------------------------------------------

// splitRequest expands the `request` field ("METHOD PATH PROTO") into
// request_method, request_path and request_proto when it has that shape.
func splitRequest(fields map[string]string) {
	req, ok := fields["request"]
	if !ok {
		return
	}
	parts := strings.Fields(req)
	if len(parts) != 3 {
		return
	}
	fields["request_method"] = parts[0]
	fields["request_path"] = parts[1]
	fields["request_proto"] = parts[2]
}

// groupFields maps named regexp groups onto a field map. Unnamed groups are
// ignored; named groups always land in the map, even when empty.
func groupFields(re *regexp.Regexp, match []string) map[string]string {
	fields := make(map[string]string, len(match))
	for i, name := range re.SubexpNames() {
		if i == 0 || name == "" {
			continue
		}
		fields[name] = match[i]
	}
	return fields
}

// wellKnownTsFields are tried in order when ParseSpec.TsField is empty.
var wellKnownTsFields = []string{"_logdy_ts", "time", "ts", "timestamp", "@timestamp", "datetime"}

// tsFromFields picks a timestamp out of parsed fields. When tsField is set only
// that field is consulted; otherwise the well-known keys are tried in order.
// When tsFormat is set the value must use that Go time layout (parsed in the
// local zone when the layout carries no zone); otherwise the value formats
// below are auto-detected.
func tsFromFields(fields map[string]string, tsField, tsFormat string) (time.Time, bool) {
	if len(fields) == 0 {
		return time.Time{}, false
	}
	if tsField != "" {
		v, ok := fields[tsField]
		if !ok || v == "" {
			return time.Time{}, false
		}
		return parseTsValue(v, tsFormat)
	}
	for _, key := range wellKnownTsFields {
		v, ok := fields[key]
		if !ok || v == "" {
			continue
		}
		if ts, ok := parseTsValue(v, tsFormat); ok {
			return ts, true
		}
	}
	return time.Time{}, false
}

// parseTsValue parses one timestamp value: the explicit Go layout when
// tsFormat is set, otherwise the auto-detected formats.
func parseTsValue(v, tsFormat string) (time.Time, bool) {
	if tsFormat != "" {
		t, err := time.ParseInLocation(tsFormat, v, time.Local)
		if err != nil {
			return time.Time{}, false
		}
		return t, true
	}
	return parseAutoTs(v)
}

// autoTsLayouts are tried in order for timestamp values without an explicit
// layout. The .999999999 fraction marker makes the fractional part optional,
// so one entry covers both "15:04:05" and "15:04:05.5".
var autoTsLayouts = []string{
	time.RFC3339Nano,                      // 2006-01-02T15:04:05.999999999Z07:00
	"2006-01-02T15:04:05.999999999",       // ISO without zone
	"2006-01-02 15:04:05.999999999Z07:00", // space separator, Z or numeric zone
	"2006-01-02 15:04:05.999999999 Z07:00",
	"2006-01-02 15:04:05.999999999 MST", // space separator, named zone
	"2006-01-02 15:04:05.999999999",     // no zone at all
}

// numericValue matches an integer or decimal epoch value.
var numericValue = regexp.MustCompile(`^\d+(?:\.\d+)?$`)

// parseAutoTs recognises RFC3339/RFC3339Nano, "2006-01-02 15:04:05" with an
// optional fraction and optional " MST" or "Z" suffix, and integer epochs.
func parseAutoTs(v string) (time.Time, bool) {
	for _, layout := range autoTsLayouts {
		if t, err := time.ParseInLocation(layout, v, time.Local); err == nil {
			return t, true
		}
	}
	if numericValue.MatchString(v) {
		return epochToTime(v)
	}
	return time.Time{}, false
}

// epochToTime converts an epoch number to a time. The magnitude of the integer
// part selects the unit: above 1e17 nanoseconds, above 1e14 microseconds,
// above 1e11 milliseconds, otherwise seconds (with an optional fraction).
func epochToTime(v string) (time.Time, bool) {
	intPart, fracPart, _ := strings.Cut(v, ".")
	sec, err := strconv.ParseInt(intPart, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	switch {
	case sec > 1e17:
		return time.Unix(0, sec), true // nanoseconds
	case sec > 1e14:
		return time.Unix(0, sec*1000), true // microseconds
	case sec > 1e11:
		return time.Unix(0, sec*1_000_000), true // milliseconds
	default:
		return time.Unix(sec, fracToNanos(fracPart)), true
	}
}

// fracToNanos converts the digits after the decimal point of a seconds epoch
// into nanoseconds: ".5" is 500ms, ".123" is 123ms.
func fracToNanos(frac string) int64 {
	if frac == "" {
		return 0
	}
	if len(frac) > 9 {
		frac = frac[:9]
	}
	for len(frac) < 9 {
		frac += "0"
	}
	n, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// ---------------------------------------------------------------------------
// plain
// ---------------------------------------------------------------------------

// parsePlain extracts nothing: the caller keeps the raw line.
func parsePlain(string) ParsedLine {
	return ParsedLine{}
}

// ---------------------------------------------------------------------------
// json
// ---------------------------------------------------------------------------

// parseJSON builds a parser for one JSON object per line. Nested objects
// flatten with dot notation (a.b), arrays keep their compact JSON text.
// Content stays empty so the raw line is shown.
// parseJSON parses one JSON object per line into flat dotted fields. It
// walks the document directly (jsonparser) instead of decoding into an
// intermediate tree: the tree was 45 allocations per line, and a file load
// pays it per line.
// fieldsPool recycles the per-line fields map: a file load parses
// hundreds of thousands of lines and each fresh map is churn the GC pays
// for twice (allocation + collection).
var fieldsPool = sync.Pool{
	New: func() any { return make(map[string]string, 24) },
}

// releaseFields is shared so assigning it costs nothing per line.
func releaseFields(fields map[string]string) {
	fieldsPool.Put(fields)
}

func parseJSON(spec ParseSpec) LineParser {
	return func(line string) ParsedLine {
		data := []byte(line)
		if !json.Valid(data) {
			// covers broken JSON, non-objects (null, arrays, scalars) and
			// trailing garbage: one strict value per line
			return unparseable()
		}

		fields := fieldsPool.Get().(map[string]string)
		clear(fields)
		if err := flattenJSONFast("", data, fields); err != nil {
			fieldsPool.Put(fields)
			return unparseable()
		}

		out := ParsedLine{Fields: fields, Free: releaseFields}
		if ts, ok := tsFromFields(fields, spec.TsField, spec.TsFormat); ok {
			out.Ts, out.TsOK = ts, true
		}
		return out
	}
}

// flattenJSONFast walks a JSON object into dotted fields without building a
// tree. The value rendering matches flattenJSON: strings verbatim, numbers as
// their literal text, booleans and null as in the tree path, empty objects as
// "{}", and arrays as their minified JSON at the parent key.
func flattenJSONFast(prefix string, data []byte, out map[string]string) error {
	return jsonparser.ObjectEach(data, func(key []byte, value []byte, dataType jsonparser.ValueType, _ int) error {
		name := string(key)
		if prefix != "" {
			name = prefix + "." + name
		}

		switch dataType {
		case jsonparser.Object:
			if len(bytes.TrimSpace(value)) <= 2 {
				out[name] = "{}"
				return nil
			}
			return flattenJSONFast(name, value, out)
		case jsonparser.Array:
			out[name] = minifyJSONRaw(value)
		case jsonparser.String:
			str, err := jsonparser.ParseString(value)
			if err != nil {
				return err
			}
			out[name] = str
		case jsonparser.Number, jsonparser.Boolean:
			out[name] = string(value)
		case jsonparser.Null:
			out[name] = ""
		}
		return nil
	})
}

// minifyJSONRaw strips insignificant whitespace while respecting strings and
// escapes, mirroring what a marshal of the parsed array would print.
func minifyJSONRaw(data []byte) string {
	var b strings.Builder
	b.Grow(len(data))
	inString := false
	escaped := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inString {
			b.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case ' ', '\t', '\n', '\r':
			continue
		case '"':
			inString = true
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// flattenJSON walks a decoded JSON value and writes leaf values into out.
// Nested objects become dotted keys, arrays (and empty objects) keep compact
// JSON text, null becomes an empty value.
func flattenJSON(prefix string, val interface{}, out map[string]string) {
	switch v := val.(type) {
	case map[string]interface{}:
		if len(v) == 0 {
			if prefix != "" {
				out[prefix] = "{}"
			}
			return
		}
		for k, child := range v {
			key := k
			if prefix != "" {
				key = prefix + "." + k
			}
			flattenJSON(key, child, out)
		}
	case []interface{}:
		out[prefix] = compactJSON(v)
	case string:
		out[prefix] = v
	case json.Number:
		out[prefix] = v.String()
	case bool:
		out[prefix] = strconv.FormatBool(v)
	case float64: // only reachable without UseNumber
		out[prefix] = strconv.FormatFloat(v, 'f', -1, 64)
	case nil:
		out[prefix] = ""
	}
}

// compactJSON renders a value as compact JSON text (no HTML escaping).
func compactJSON(v interface{}) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return ""
	}
	return strings.TrimRight(b.String(), "\n")
}

// ---------------------------------------------------------------------------
// nginx log_format / combined log format
// ---------------------------------------------------------------------------

// clfLogFormat is the $-form equivalent of the Apache/nginx combined format
// `%h %l %u %t "%r" %>s %b "%{Referer}i" "%{User-agent}i"`.
const clfLogFormat = `$remote_addr - $remote_user [$time_local] "$request" $status $body_bytes_sent "$http_referer" "$http_user_agent"`

// clfTimeLayout is the nginx/Apache time_local format.
const clfTimeLayout = "02/Jan/2006:15:04:05 -0700"

// newLogFmtParser builds a parser over a compiled log_format regexp: named
// groups become fields (names kept verbatim, including _2-style duplicates) and
// the `request` field is split into method/path/proto when it has that shape.
// Content stays empty so the raw line is shown.
func newLogFmtParser(re *regexp.Regexp) LineParser {
	return func(line string) ParsedLine {
		match := re.FindStringSubmatch(line)
		if match == nil {
			return unparseable()
		}
		fields := groupFields(re, match)
		splitRequest(fields)
		return ParsedLine{Fields: fields}
	}
}

// parseCLF is ParseLogFmt over the combined format, plus the time_local →
// event-time translation that makes CLF lines carry a timestamp.
func parseCLF(spec ParseSpec) (LineParser, error) {
	re, err := LogFormatToRegexp(clfLogFormat)
	if err != nil {
		return nil, err // unreachable: the preset format is valid
	}
	base := newLogFmtParser(re)
	return func(line string) ParsedLine {
		out := base(line)
		if out.Fields == nil {
			return out
		}
		if spec.TsField != "" {
			// An explicit ts_field overrides the preset time_local handling.
			if ts, ok := tsFromFields(out.Fields, spec.TsField, spec.TsFormat); ok {
				out.Ts, out.TsOK = ts, true
			}
			return out
		}
		if v, ok := out.Fields["time_local"]; ok {
			if ts, err := time.ParseInLocation(clfTimeLayout, v, time.Local); err == nil {
				out.Ts, out.TsOK = ts, true
			}
		}
		return out
	}, nil
}

// ---------------------------------------------------------------------------
// syslog
// ---------------------------------------------------------------------------

// severityTexts maps the syslog severity number to its name.
var severityTexts = [...]string{"emerg", "alert", "crit", "err", "warning", "notice", "info", "debug"}

var (
	// syslogPriRe splits the <PRI> prefix from the rest of the line.
	syslogPriRe = regexp.MustCompile(`^<(\d{1,3})>(.*)$`)
	// syslog5424Re matches the RFC5424 header after <PRI>:
	// VERSION TIMESTAMP HOSTNAME APP-NAME PROCID MSGID STRUCTURED-DATA [MSG]
	syslog5424Re = regexp.MustCompile(`^(\d{1,3}) (\S+) (\S+) (\S+) (\S+) (\S+) (-|(?:\[(?:\\.|[^\]\\])*\])+)(?: (.*))?$`)
	// syslog3164Re matches the RFC3164 line after <PRI>:
	// Mmm [ ]dd hh:mm:ss HOST TAG[PID]: MSG
	syslog3164Re = regexp.MustCompile(`^([A-Z][a-z]{2}) +(\d{1,2}) (\d{2}:\d{2}:\d{2}) (\S+) ([^\s:\[]+)(?:\[([^\]]*)\])?: ?(.*)$`)
)

// syslogMonths maps RFC3164 English month abbreviations to time.Month.
var syslogMonths = map[string]time.Month{
	"Jan": time.January, "Feb": time.February, "Mar": time.March,
	"Apr": time.April, "May": time.May, "Jun": time.June,
	"Jul": time.July, "Aug": time.August, "Sep": time.September,
	"Oct": time.October, "Nov": time.November, "Dec": time.December,
}

// parseSyslogLine parses RFC3164 and RFC5424 syslog lines. The message part
// becomes Content (the prefix is stripped), the header becomes fields, and the
// event time comes from the header timestamp.
func parseSyslogLine(line string) ParsedLine {
	rest := line
	fields := map[string]string{}

	// The <PRI> prefix is optional: wire-format syslog carries it, but the
	// lines rsyslog writes to /var/log/syslog and /var/log/auth.log (the
	// default TraditionalFileFormat) do not — those are the lines this parser
	// meets most often on disk.
	if pm := syslogPriRe.FindStringSubmatch(line); pm != nil {
		pri, err := strconv.Atoi(pm[1])
		if err != nil {
			return unparseable()
		}
		rest = pm[2]
		fields["priority"] = strconv.Itoa(pri)
		fields["facility"] = strconv.Itoa(pri / 8)
		fields["severity"] = strconv.Itoa(pri % 8)
		fields["severity_text"] = severityTexts[pri%8]
	}

	if m := syslog5424Re.FindStringSubmatch(rest); len(m) > 0 && looksLike5424(rest) {
		// RFC5424: <PRI>1 TIMESTAMP HOST APP PROCID MSGID SD MSG
		fields["version"] = m[1]
		fields["hostname"] = nilValue(m[3])
		fields["tag"] = nilValue(m[4])
		fields["pid"] = nilValue(m[5])
		fields["message"] = m[8]
		out := ParsedLine{Content: m[8], Fields: fields}
		if ts, err := time.Parse(time.RFC3339Nano, m[2]); err == nil {
			out.Ts, out.TsOK = ts, true
		}
		return out
	}
	if m := syslog3164Re.FindStringSubmatch(rest); m != nil {
		// RFC3164: Mmm dd hh:mm:ss HOST TAG[PID]: MSG
		month, ok := syslogMonths[m[1]]
		if !ok {
			return unparseable()
		}
		day, err1 := strconv.Atoi(m[2])
		clock, err2 := time.Parse("15:04:05", m[3])
		if err1 != nil || err2 != nil {
			return unparseable()
		}
		fields["hostname"] = m[4]
		fields["tag"] = m[5]
		fields["pid"] = m[6]
		fields["message"] = m[7]
		out := ParsedLine{Content: m[7], Fields: fields}
		// RFC3164 carries no year and no timezone. We infer the year from
		// "now": a Dec 31 line read on Jan 1 lands in the wrong year, and
		// lines from other timezones shift by their offset. Good enough for a
		// viewer; a shipping integration should use RFC5424 or journald.
		now := time.Now()
		out.Ts = time.Date(now.Year(), month, day,
			clock.Hour(), clock.Minute(), clock.Second(), 0, time.Local)
		out.TsOK = true
		return out
	}
	return unparseable()
}

// looksLike5424 reports whether the post-PRI text starts with a version
// number, which is what separates RFC5424 from RFC3164.
func looksLike5424(rest string) bool {
	v := rest
	if i := strings.IndexByte(v, ' '); i > 0 {
		v = v[:i]
	}
	if v == "" || len(v) > 3 {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return false
		}
	}
	return true
}

// nilValue maps the RFC5424 NILVALUE ("-") to an empty string.
func nilValue(v string) string {
	if v == "-" {
		return ""
	}
	return v
}

// ---------------------------------------------------------------------------
// CRI
// ---------------------------------------------------------------------------

// criRe matches a Kubernetes CRI log line: <ts> <stream> <F|P> <msg>. The
// message may be empty or absent.
var criRe = regexp.MustCompile(`^(\S+) (stdout|stderr) (F|P)(?: (.*))?$`)

// parseCRILine parses CRI log lines (the /var/log/containers/*.log format).
// Content is the message; the prefix becomes the stream and partial fields and
// the event time.
func parseCRILine(line string) ParsedLine {
	m := criRe.FindStringSubmatch(line)
	if m == nil {
		return unparseable()
	}
	out := ParsedLine{
		Content: m[4],
		Fields: map[string]string{
			"stream":  m[2],
			"partial": strconv.FormatBool(m[3] == "P"),
		},
	}
	if ts, err := time.Parse(time.RFC3339Nano, m[1]); err == nil {
		out.Ts, out.TsOK = ts, true
	}
	return out
}

// ---------------------------------------------------------------------------
// regex
// ---------------------------------------------------------------------------

// parseRegex builds a parser over a user pattern with named groups.
func parseRegex(spec ParseSpec) (LineParser, error) {
	if spec.Pattern == "" {
		return nil, fmt.Errorf("regex parse needs a pattern")
	}
	re, err := regexp.Compile(spec.Pattern)
	if err != nil {
		return nil, fmt.Errorf("bad regex pattern: %w", err)
	}
	return func(line string) ParsedLine {
		match := re.FindStringSubmatch(line)
		if match == nil {
			return unparseable()
		}
		fields := groupFields(re, match)
		out := ParsedLine{Fields: fields}
		if ts, ok := tsFromFields(fields, spec.TsField, spec.TsFormat); ok {
			out.Ts, out.TsOK = ts, true
		}
		return out
	}, nil
}

// ---------------------------------------------------------------------------
// key=value (auditd)
// ---------------------------------------------------------------------------

var (
	// kvKeyStart matches a key= pair start.
	kvKeyStart = regexp.MustCompile(`^[A-Za-z0-9_]+=`)
	// auditEnvelope matches the auditd msg envelope value
	// `audit(<seconds.millis>:<serial>)` with its optional trailing colon.
	auditEnvelope = regexp.MustCompile(`^audit\((\d+(?:\.\d+)?):(\d+)\):?$`)
)

// parseKeyValueLine parses auditd-style `key=value` pairs. Values may be
// unquoted (up to whitespace) or quoted with " or ' (backslash escapes inside).
// The leading pairs before the `msg=audit(ts.msec:serial):` envelope count too,
// and the envelope supplies the event time. Content stays empty.
func parseKeyValueLine(spec ParseSpec) LineParser {
	return func(line string) ParsedLine {
		fields := map[string]string{}
		var ts time.Time
		tsOK := false
		found := false

		i := 0
		for i < len(line) {
			m := kvKeyStart.FindStringIndex(line[i:])
			if m == nil || m[0] != 0 {
				// Not a pair here; skip one byte and rescan. Values are
				// consumed wholesale below, so this only walks over prose.
				i++
				continue
			}
			eq := strings.IndexByte(line[i:], '=')
			key := line[i : i+eq]
			value, next := readKVValue(line, i+eq+1)
			i = next
			found = true
			if em := auditEnvelope.FindStringSubmatch(value); em != nil {
				// Normalise `audit(…):` → `audit(…)` and take its timestamp
				// (first envelope wins if a line somehow carries more).
				value = fmt.Sprintf("audit(%s:%s)", em[1], em[2])
				if !tsOK {
					if t, ok := auditTs(em[1]); ok {
						ts, tsOK = t, true
					}
				}
			}
			fields[key] = value
		}

		if !found {
			return unparseable()
		}
		out := ParsedLine{Fields: fields}
		if !tsOK {
			// No envelope timestamp: fall back to the configured ts field.
			if t, ok := tsFromFields(fields, spec.TsField, spec.TsFormat); ok {
				ts, tsOK = t, true
			}
		}
		if tsOK {
			out.Ts, out.TsOK = ts, true
		}
		return out
	}
}

// readKVValue reads one key=value value starting at line[i] and returns the
// decoded value plus the index to continue scanning from. Quoted values keep
// their spaces and drop the wrapping quotes; unquoted values end at whitespace.
func readKVValue(line string, i int) (value string, next int) {
	if i >= len(line) {
		return "", i
	}
	switch line[i] {
	case '"', '\'':
		quote := line[i]
		var b strings.Builder
		j := i + 1
		for j < len(line) {
			c := line[j]
			if c == '\\' && j+1 < len(line) {
				n := line[j+1]
				if n == '\\' || n == '"' || n == '\'' {
					b.WriteByte(n)
				} else {
					b.WriteByte(c)
					b.WriteByte(n)
				}
				j += 2
				continue
			}
			if c == quote {
				j++
				break
			}
			b.WriteByte(c)
			j++
		}
		return b.String(), j
	default:
		j := i
		for j < len(line) && line[j] != ' ' && line[j] != '\t' {
			j++
		}
		return line[i:j], j
	}
}

// auditTs converts the auditd envelope timestamp `seconds.millis` to a time.
func auditTs(v string) (time.Time, bool) {
	secPart, fracPart, _ := strings.Cut(v, ".")
	sec, err := strconv.ParseInt(secPart, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	// The fraction is milliseconds (msec), pad or trim it to three digits.
	if len(fracPart) > 3 {
		fracPart = fracPart[:3]
	}
	for len(fracPart) < 3 {
		fracPart += "0"
	}
	ms, err := strconv.ParseInt(fracPart, 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(sec, ms*int64(time.Millisecond)), true
}

// ---------------------------------------------------------------------------
// parser selection
// ---------------------------------------------------------------------------

// ParseWith compiles a ParseSpec into a LineParser.
// ParseWith compiles a ParseSpec into a LineParser. When ts_base is "boot",
// parsed timestamps are treated as seconds since kernel boot and placed on the
// wall clock (the kernel ring speaks in uptime: `[ 1234.56]` is not a date).
func ParseWith(spec ParseSpec) (LineParser, error) {
	parser, err := parseWith(spec)
	if err != nil {
		return nil, err
	}

	if spec.TsBase != tsBaseBoot {
		return parser, nil
	}
	base, ok := readBootClock()
	if !ok {
		// no /proc/uptime: keep the raw parse and let the ingest policy
		// restamp the record
		return parser, nil
	}
	epoch := time.Unix(0, 0)

	return func(line string) ParsedLine {
		out := parser(line)
		if out.TsOK {
			out.Ts = base.Add(out.Ts.Sub(epoch))
		}
		return out
	}, nil
}

// tsBaseBoot marks uptime-relative timestamps (seconds since kernel boot).
const tsBaseBoot = "boot"

// readBootClock is a seam so tests can pin the boot time on hosts without
// /proc/uptime (the real one reads it).
var readBootClock = bootWallClock

// bootWallClock returns the wall time of the kernel boot from /proc/uptime,
// and whether it could be read (Linux only).
func bootWallClock() (time.Time, bool) {
	data, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return time.Time{}, false
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return time.Time{}, false
	}
	uptime, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || uptime < 0 {
		return time.Time{}, false
	}
	return time.Now().Add(-time.Duration(uptime * float64(time.Second))), true
}

// parseWith is ParseWith without the timestamp base transform.
func parseWith(spec ParseSpec) (LineParser, error) {
	switch spec.Type {
	case ParsePlain, "":
		return parsePlain, nil
	case ParseJSON:
		return parseJSON(spec), nil
	case ParseLogFmt:
		if spec.Format == "" {
			return nil, fmt.Errorf("log_format parse needs a format")
		}
		re, err := LogFormatToRegexp(spec.Format)
		if err != nil {
			return nil, err
		}
		base := newLogFmtParser(re)
		if spec.TsField == "" {
			return base, nil
		}
		// An explicit ts_field teaches the generic log_format parser where the
		// event time lives; without one it leaves Ts unset.
		return func(line string) ParsedLine {
			out := base(line)
			if out.Fields != nil {
				if ts, ok := tsFromFields(out.Fields, spec.TsField, spec.TsFormat); ok {
					out.Ts, out.TsOK = ts, true
				}
			}
			return out
		}, nil
	case ParseCLF:
		return parseCLF(spec)
	case ParseSyslog:
		return parseSyslogLine, nil
	case ParseCRI:
		return parseCRILine, nil
	case ParseRegex:
		return parseRegex(spec)
	case ParseKeyValue:
		return parseKeyValueLine(spec), nil
	default:
		return nil, fmt.Errorf("unknown parse type %q", spec.Type)
	}
}

// ---------------------------------------------------------------------------
// byte-level timestamp parsing (the JSON ingest path)
// ---------------------------------------------------------------------------

// parseTsBytes parses one timestamp value from its bytes: the same shapes
// and formats as parseTsValue, with the common ISO/RFC3339 and numeric epoch
// forms parsed in place (no string copy); anything else falls back to the
// string parser.
func parseTsBytes(b []byte, tsFormat string) (time.Time, bool) {
	if tsFormat != "" {
		t, err := time.ParseInLocation(tsFormat, string(b), time.Local)
		if err != nil {
			return time.Time{}, false
		}
		return t, true
	}
	if t, ok := parseIsoBytes(b); ok {
		return t, true
	}
	if t, ok := parseEpochBytes(b); ok {
		return t, true
	}
	return parseAutoTs(string(b))
}

// parseIsoBytes parses the ISO/RFC3339 shapes the auto layouts cover:
// "2006-01-02T15:04:05[.frac][Z|±hh:mm]" and the space-separated form without
// a zone. A named (" MST") or spaced zone, or anything out of range, is left
// to the string parser so the accepted set stays exactly the same.
func parseIsoBytes(b []byte) (time.Time, bool) {
	// the smallest shape is 19 bytes: 2006-01-02T15:04:05
	if len(b) < 19 {
		return time.Time{}, false
	}
	digits := func(lo, hi int) (int, bool) {
		n := 0
		for i := lo; i < hi; i++ {
			c := b[i]
			if c < '0' || c > '9' {
				return 0, false
			}
			n = n*10 + int(c-'0')
		}
		return n, true
	}

	year, ok1 := digits(0, 4)
	month, ok2 := digits(5, 7)
	day, ok3 := digits(8, 10)
	hour, ok4 := digits(11, 13)
	minute, ok5 := digits(14, 16)
	second, ok6 := digits(17, 19)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
		return time.Time{}, false
	}
	if b[4] != '-' || b[7] != '-' || (b[10] != 'T' && b[10] != ' ') || b[13] != ':' || b[16] != ':' {
		return time.Time{}, false
	}
	if month < 1 || month > 12 || day < 1 || day > daysInMonth(year, month) || hour > 23 || minute > 59 || second > 59 {
		return time.Time{}, false
	}

	i := 19
	nanos := 0
	if i < len(b) && b[i] == '.' {
		i++
		start := i
		for i < len(b) && b[i] >= '0' && b[i] <= '9' {
			i++
		}
		n := i - start
		if n == 0 || n > 9 {
			return time.Time{}, false
		}
		scale := 100_000_000
		for k := 0; k < n; k++ {
			nanos += int(b[start+k]-'0') * scale
			scale /= 10
		}
	}

	loc := time.Local
	switch {
	case i == len(b):
		// no zone: the auto layouts parse it in the local zone
	case b[i] == 'Z' && i+1 == len(b):
		loc = time.UTC
	case (b[i] == '+' || b[i] == '-') && i+6 == len(b) && b[i+3] == ':':
		off, ok := digits(i+1, i+3)
		if !ok {
			return time.Time{}, false
		}
		mins, ok := digits(i+4, i+6)
		if !ok || off > 23 || mins > 59 {
			return time.Time{}, false
		}
		total := (off*60 + mins) * 60
		if b[i] == '-' {
			total = -total
		}
		loc = time.FixedZone("", total)
	default:
		// a spaced or named zone: the string parser handles those layouts
		return time.Time{}, false
	}

	return time.Date(year, time.Month(month), day, hour, minute, second, nanos, loc), true
}

// parseEpochBytes parses a numeric epoch (seconds with an optional fraction,
// or milliseconds/microseconds/nanoseconds by magnitude) like epochToTime.
func parseEpochBytes(b []byte) (time.Time, bool) {
	if len(b) == 0 || b[0] < '0' || b[0] > '9' {
		return time.Time{}, false
	}
	fracStart := -1
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c >= '0' && c <= '9' {
			continue
		}
		if c == '.' && fracStart < 0 {
			fracStart = i
			continue
		}
		return time.Time{}, false
	}
	// more than one dot
	if fracStart >= 0 {
		for i := fracStart + 1; i < len(b); i++ {
			if b[i] == '.' {
				return time.Time{}, false
			}
		}
	}

	intPart := b
	if fracStart >= 0 {
		intPart = b[:fracStart]
		if fracStart == len(b)-1 {
			// "123." is not an epoch the string parser accepts
			return time.Time{}, false
		}
	}
	sec, ok := atoiBytes(intPart)
	if !ok {
		return time.Time{}, false
	}

	var nanos int64
	if fracStart >= 0 {
		frac := b[fracStart+1:]
		if len(frac) > 9 {
			frac = frac[:9]
		}
		// scale "5" to 500000000 without allocating
		for k := 0; k < len(frac); k++ {
			nanos = nanos*10 + int64(frac[k]-'0')
		}
		for k := len(frac); k < 9; k++ {
			nanos *= 10
		}
	}

	switch {
	case sec > 1e17:
		return time.Unix(0, sec), true
	case sec > 1e14:
		return time.Unix(0, sec*1000), true
	case sec > 1e11:
		return time.Unix(0, sec*1_000_000), true
	default:
		return time.Unix(sec, nanos), true
	}
}

// daysInMonth is the calendar check the ISO fast path makes so it never
// accepts a date the string parser would reject.
func daysInMonth(year, month int) int {
	switch month {
	case 1, 3, 5, 7, 8, 10, 12:
		return 31
	case 4, 6, 9, 11:
		return 30
	case 2:
		if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
			return 29
		}
		return 28
	}
	return 0
}
