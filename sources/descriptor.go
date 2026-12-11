// Package sources implements Logdy's native log-source registry: declarative
// descriptors (detect probes, path resolution, read mode, parsing and labelling)
// plus the readers that turn a detected source into messages.
//
// The design rule from the native-sources plan: a source is a ~40-line data
// file unless it needs one of the five reader types (tail, journal, exec,
// stream, push). This file is the schema every descriptor is validated against.
package sources

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ReadType selects the reader that feeds the source into the message channel.
type ReadType string

const (
	ReadTail    ReadType = "tail"    // files / globs, with rotation and truncation handling
	ReadJournal ReadType = "journal" // systemd-journald (journalctl -o json -f)
	ReadExec    ReadType = "exec"    // fork a command, read its stdout (dmesg -w, pm2 jlist)
	ReadStream  ReadType = "stream"  // attach to a runtime API (docker engine)
	ReadPush    ReadType = "push"    // be a server (syslog, OTLP)
)

// ParseType selects how a raw line becomes fields.
type ParseType string

const (
	ParsePlain    ParseType = "plain"      // no fields, content as-is
	ParseJSON     ParseType = "json"       // one JSON object per line
	ParseLogFmt   ParseType = "log_format" // nginx log_format string ($remote_addr …)
	ParseCLF      ParseType = "clf"        // preset: combined log format
	ParseSyslog   ParseType = "syslog"     // RFC3164 / RFC5424 text
	ParseCRI      ParseType = "cri"        // <ts> <stream> <F|P> <msg>
	ParseRegex    ParseType = "regex"      // user pattern with named groups
	ParseKeyValue ParseType = "keyvalue"   // auditd-style key=value pairs
)

// Probe is one detection check. Exactly one field must be set. A hit on any
// probe in a descriptor's detect list makes the source a candidate.
type Probe struct {
	File   string `yaml:"file"`
	Dir    string `yaml:"dir"`
	Glob   string `yaml:"glob"`
	Cmd    string `yaml:"cmd"`
	Socket string `yaml:"socket"`
	// Hint is shown when the probe hits but the target is not readable
	// ("add user to the systemd-journal group"). Defaults to a generic
	// permission hint.
	Hint string `yaml:"hint"`
}

// Validate returns an error when the probe has no or more than one check.
func (p Probe) Validate() error {
	set := 0
	for _, v := range []string{p.File, p.Dir, p.Glob, p.Cmd, p.Socket} {
		if v != "" {
			set++
		}
	}
	if set != 1 {
		return fmt.Errorf("probe must set exactly one of file/dir/glob/cmd/socket, got %d", set)
	}
	return nil
}

// Kind names the single check a probe performs, for reporting.
func (p Probe) Kind() string {
	switch {
	case p.File != "":
		return "file"
	case p.Dir != "":
		return "dir"
	case p.Glob != "":
		return "glob"
	case p.Cmd != "":
		return "cmd"
	default:
		return "socket"
	}
}

// Target is the path or command the probe checks.
func (p Probe) Target() string {
	switch p.Kind() {
	case "file":
		return p.File
	case "dir":
		return p.Dir
	case "glob":
		return p.Glob
	case "cmd":
		return p.Cmd
	default:
		return p.Socket
	}
}

// Step resolves where the log files actually are. Steps run in order; the
// output of Run (or the contents of Config / Configs) is fed to the next Parse
// step, whose `path` placeholders become fields — `path` fields are appended
// to the candidate path list. Static Files globs are appended as-is.
type Step struct {
	Run     string `yaml:"run"`
	Config  string `yaml:"config"`
	Configs string `yaml:"configs"`
	Parse   string `yaml:"parse"`
	Files   string `yaml:"files"`
}

// Validate returns an error when the step does nothing. A step with only
// `parse` is valid: it re-runs over the previous step's output, which is what
// `run: nginx -T` followed by `parse: access_log <path>` does.
func (s Step) Validate() error {
	input := 0
	for _, v := range []string{s.Run, s.Config, s.Configs, s.Files} {
		if v != "" {
			input++
		}
	}
	if input > 1 {
		return fmt.Errorf("resolve step must set at most one of run/config/configs/files, got %d", input)
	}
	if input == 0 && s.Parse == "" {
		return fmt.Errorf("resolve step does nothing: set run/config/configs/files or parse")
	}
	if s.Parse != "" && s.Files != "" {
		return fmt.Errorf("resolve step %q: parse needs run, config or configs output to work on", s.Parse)
	}
	return nil
}

// ReadSpec configures the reader for a source.
type ReadSpec struct {
	Type ReadType `yaml:"type"`
	// Paths are files or globs for the tail reader. A `path` field produced by
	// resolve steps is appended to this list at attach time.
	Paths []string `yaml:"paths"`
	// FullRead reads each file from the beginning instead of following from
	// the end.
	FullRead bool `yaml:"full_read"`
	// Truncate expects in-place truncation (pm2 truncates its logs on flush,
	// keeping the same inode). Tail handles it regardless; the flag documents
	// the expectation and suppresses rotation warnings for the source.
	Truncate bool `yaml:"truncate"`
	// Cmd is the command the exec reader forks (stdout is read, stderr logged).
	Cmd string `yaml:"cmd"`
	// Stream names the runtime the stream reader attaches to ("docker").
	Stream string `yaml:"stream"`
	// Push names the wire protocol the push reader serves ("syslog", "otlp").
	Push string `yaml:"push"`
	// PushAddr overrides the listen address for the push reader.
	PushAddr string `yaml:"push_addr"`
	// Unit filters the journal reader to one systemd unit.
	Unit string `yaml:"unit"`
}

// ParseSpec configures line parsing.
type ParseSpec struct {
	Type ParseType `yaml:"type"`
	// Format is the nginx-style log_format string for ParseLogFmt.
	Format string `yaml:"format"`
	// Pattern is the named-group regexp for ParseRegex.
	Pattern string `yaml:"pattern"`
	// FilePattern extracts fields from the log file's base name — pm2 apps
	// and k8s pods are identified by their filename, not their content. Its
	// named groups merge under the parsed line's fields.
	FilePattern string `yaml:"file_pattern"`
	// TsField names the field carrying the event timestamp, with TsFormat a Go
	// time layout. Well-known formats (syslog, CRI, ISO8601) are recognised
	// even without TsFormat.
	TsField  string `yaml:"ts_field"`
	TsFormat string `yaml:"ts_format"`
	// TsBase reinterprets the parsed timestamp: "boot" means the value is
	// seconds since kernel boot (the kernel ring's [ 1234.56] format) and is
	// placed on the wall clock via /proc/uptime.
	TsBase string `yaml:"ts_base"`
}

// LevelSpec maps a parsed field to a severity label. As a scalar it is a
// template over parsed fields ("{level}"); as a mapping it selects a field and
// maps its value to levels: exact values ("500"), digit classes ("5xx") and
// ranges ("400-499") are recognised, anything else falls to default. Modulo,
// when set, reduces the field value first (kernel <pri> is facility*8+severity,
// so modulo 8 yields the severity).
type LevelSpec struct {
	From    string
	Value   string
	Modulo  int
	Rules   map[string]string
	Default string
}

// UnmarshalYAML accepts both the scalar and the mapping form.
func (l *LevelSpec) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		l.Value = node.Value
		return nil
	}
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("level must be a template string or a mapping, got kind %d", node.Kind)
	}
	var raw map[string]string
	if err := node.Decode(&raw); err != nil {
		return err
	}
	l.Rules = map[string]string{}
	for k, v := range raw {
		switch k {
		case "from":
			l.From = v
		case "default":
			l.Default = v
		case "modulo":
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				return fmt.Errorf("level modulo must be a positive integer, got %q", v)
			}
			l.Modulo = n
		default:
			// Rule keys fold to lowercase: mapLevel compares against a
			// lowercased field value, so mongodb's "D"/"I"/"E" and mysql's
			// "[ERROR]" rules must not depend on how the config spells them.
			l.Rules[strings.ToLower(k)] = v
		}
	}
	if l.From == "" {
		return fmt.Errorf("level mapping needs a 'from' field name")
	}
	return nil
}

// MapSpec turns parsed fields into the labels every record carries.
type MapSpec struct {
	Source  string    `yaml:"source"`
	Service string    `yaml:"service"`
	Unit    string    `yaml:"unit"`
	Level   LevelSpec `yaml:"level"`
}

// ListSpec names what the picker should enumerate beyond the configured
// paths: extra globs whose existing files are loadable items (the "show me
// everything in /var/log/nginx" case).
type ListSpec struct {
	Files []string `yaml:"files"`
}

// Descriptor is one native log source: how to detect it, where its logs live,
// how to read them, how to parse lines and which labels to stamp on records.
type Descriptor struct {
	Source      string    `yaml:"source"`
	Description string    `yaml:"description"`
	Tier        string    `yaml:"tier"`
	Platform    []string  `yaml:"platform"`
	Detect      []Probe   `yaml:"detect"`
	Resolve     []Step    `yaml:"resolve"`
	Read        ReadSpec  `yaml:"read"`
	Parse       ParseSpec `yaml:"parse"`
	Map         MapSpec   `yaml:"map"`
	List        ListSpec  `yaml:"list"`
}

// ParseDescriptor validates and compiles one YAML descriptor.
func ParseDescriptor(data []byte) (*Descriptor, error) {
	var d Descriptor
	if err := yaml.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("parsing descriptor: %w", err)
	}
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return &d, nil
}

var sourceNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Validate checks the descriptor against the schema and compiles its
// parse artefacts so a broken descriptor fails at load time, not at 3am.
func (d *Descriptor) Validate() error {
	if d.Source == "" {
		return fmt.Errorf("descriptor needs a 'source' name")
	}
	if !sourceNameRe.MatchString(d.Source) {
		return fmt.Errorf("source name %q must match %s", d.Source, sourceNameRe)
	}
	// Push sources are listeners, not host artefacts: there is nothing to
	// detect, so probes are optional for them and mandatory otherwise.
	if len(d.Detect) == 0 && d.Read.Type != ReadPush {
		return fmt.Errorf("source %s: at least one detect probe is required", d.Source)
	}
	for i, p := range d.Detect {
		if err := p.Validate(); err != nil {
			return fmt.Errorf("source %s detect[%d]: %w", d.Source, i, err)
		}
	}
	for i, s := range d.Resolve {
		if err := s.Validate(); err != nil {
			return fmt.Errorf("source %s resolve[%d]: %w", d.Source, i, err)
		}
		if s.Parse != "" {
			if _, err := templateToRegexp(s.Parse); err != nil {
				return fmt.Errorf("source %s resolve[%d]: %w", d.Source, i, err)
			}
		}
	}
	switch d.Read.Type {
	case ReadTail:
		if len(d.Read.Paths) == 0 && len(d.Resolve) == 0 {
			return fmt.Errorf("source %s: tail needs read.paths or resolve steps", d.Source)
		}
	case ReadJournal:
	case ReadExec:
		if d.Read.Cmd == "" {
			return fmt.Errorf("source %s: exec needs read.cmd", d.Source)
		}
	case ReadStream:
		if d.Read.Stream == "" {
			return fmt.Errorf("source %s: stream needs read.stream", d.Source)
		}
	case ReadPush:
		if d.Read.Push == "" {
			return fmt.Errorf("source %s: push needs read.push", d.Source)
		}
	default:
		return fmt.Errorf("source %s: unknown read.type %q", d.Source, d.Read.Type)
	}
	switch d.Parse.Type {
	case ParsePlain, ParseJSON, ParseCLF, ParseSyslog, ParseCRI, ParseKeyValue:
	case ParseLogFmt:
		if d.Parse.Format == "" {
			return fmt.Errorf("source %s: log_format needs parse.format", d.Source)
		}
		if _, err := LogFormatToRegexp(d.Parse.Format); err != nil {
			return fmt.Errorf("source %s: %w", d.Source, err)
		}
	case ParseRegex:
		if d.Parse.Pattern == "" {
			return fmt.Errorf("source %s: regex needs parse.pattern", d.Source)
		}
		if _, err := regexp.Compile(d.Parse.Pattern); err != nil {
			return fmt.Errorf("source %s: bad parse.pattern: %w", d.Source, err)
		}
	case "":
		d.Parse.Type = ParsePlain
	default:
		return fmt.Errorf("source %s: unknown parse.type %q", d.Source, d.Parse.Type)
	}
	if d.Parse.FilePattern != "" {
		if _, err := regexp.Compile(d.Parse.FilePattern); err != nil {
			return fmt.Errorf("source %s: bad parse.file_pattern: %w", d.Source, err)
		}
	}
	if d.Parse.TsBase != "" && d.Parse.TsBase != "boot" {
		return fmt.Errorf("source %s: ts_base must be 'boot', got %q", d.Source, d.Parse.TsBase)
	}
	if d.Map.Source == "" {
		d.Map.Source = d.Source
	}
	if d.Map.Level.From != "" && len(d.Map.Level.Rules) == 0 {
		return fmt.Errorf("source %s: level mapping with 'from' needs rules", d.Source)
	}
	return nil
}

// templateToRegexp compiles a resolve pattern like
// `access_log <path> [<format>]` into a regexp: <name> captures one token,
// <name:rest> captures the rest of the line, [ … ] is an optional segment.
// Whitespace before an optional segment is part of it, so `a <b> [c]` matches
// "a x" as well as "a x c".
func templateToRegexp(tmpl string) (*regexp.Regexp, error) {
	tmpl = moveSpaceIntoOptionals(tmpl)
	var b strings.Builder
	b.WriteString("(?m)")
	i := 0
	for i < len(tmpl) {
		switch {
		case tmpl[i] == '[':
			end := strings.IndexByte(tmpl[i:], ']')
			if end < 0 {
				return nil, fmt.Errorf("unbalanced [ in pattern %q", tmpl)
			}
			b.WriteString("(?:")
			inner, err := templateSegments(tmpl[i+1 : i+end])
			if err != nil {
				return nil, err
			}
			b.WriteString(inner)
			b.WriteString(")?")
			i += end + 1
		default:
			end := strings.IndexByte(tmpl[i:], '[')
			seg := tmpl[i:]
			if end >= 0 {
				seg = tmpl[i : i+end]
			}
			inner, err := templateSegments(seg)
			if err != nil {
				return nil, err
			}
			b.WriteString(inner)
			i += len(seg)
		}
	}
	return regexp.Compile(b.String())
}

// templateSegments compiles the placeholder-bearing part of a template.
// Literal whitespace runs match any whitespace run (\s+): config files vary
// `error_log = x` vs `error_log=x`, and one template should cover both.
func templateSegments(seg string) (string, error) {
	var b strings.Builder
	i := 0
	for i < len(seg) {
		start := strings.IndexByte(seg[i:], '<')
		if start < 0 {
			b.WriteString(quoteConfigLiteral(seg[i:]))
			break
		}
		start += i
		end := strings.IndexByte(seg[start:], '>')
		if end < 0 {
			return "", fmt.Errorf("unbalanced < in pattern %q", seg)
		}
		end += start
		b.WriteString(quoteConfigLiteral(seg[i:start]))
		name := seg[start+1 : end]
		capture := `(\S+)`
		if strings.HasSuffix(name, ":rest") {
			name = strings.TrimSuffix(name, ":rest")
			capture = `(.+)`
		}
		if name == "" {
			return "", fmt.Errorf("empty <> placeholder in pattern %q", seg)
		}
		b.WriteString("(?P<" + name + ">" + capture + ")")
		i = end + 1
	}
	return b.String(), nil
}

// moveSpaceIntoOptionals pulls a whitespace run preceding an optional segment
// into the segment, so the whitespace is optional along with it.
func moveSpaceIntoOptionals(tmpl string) string {
	var b strings.Builder
	for i := 0; i < len(tmpl); i++ {
		if tmpl[i] != '[' {
			b.WriteByte(tmpl[i])
			continue
		}
		s := b.String()
		j := len(s)
		for j > 0 && (s[j-1] == ' ' || s[j-1] == '\t') {
			j--
		}
		b.Reset()
		b.WriteString(s[:j])
		b.WriteByte('[')
		b.WriteString(s[j:])
	}
	return b.String()
}

// quoteConfigLiteral regex-quotes a literal segment, turning whitespace runs
// into horizontal-whitespace runs ([^\S\n]*, never crossing lines) so
// `key = value`, `key =value` and `key=value` match the same template while a
// match can never span two config lines — an optional [<format>] segment must
// not swallow the next line's keyword and lose that line's path.
func quoteConfigLiteral(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if r == ' ' || r == '\t' {
			space = true
			continue
		}
		if space {
			b.WriteString(`[^\S\n]*`)
			space = false
		}
		b.WriteString(regexp.QuoteMeta(string(r)))
	}
	if space {
		b.WriteString(`[^\S\n]*`)
	}
	return b.String()
}

// SortedSources returns descriptor names in a stable order.
func SortedSources(descs []*Descriptor) []string {
	names := make([]string, 0, len(descs))
	for _, d := range descs {
		names = append(names, d.Source)
	}
	sort.Strings(names)
	return names
}
