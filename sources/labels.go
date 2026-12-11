package sources

import (
	"strconv"
	"strings"

	"github.com/logdyhq/logdy-core/models"
)

// Labels are the source labels stamped on every record of an attachment, the
// fields facets and per-source ring limits key on. The plan's fourth pitfall:
// mixing every source into one ring without these dilutes it — a chatty
// container evicts the auth log you needed.
type Labels struct {
	Source  string
	Service string
	Unit    string
	Level   string
}

// Labeler computes Labels from parsed fields according to a descriptor's map.
type Labeler struct {
	spec MapSpec
}

// NewLabeler builds a Labeler for a descriptor's map section.
func NewLabeler(m MapSpec) *Labeler {
	return &Labeler{spec: m}
}

// Labels computes the labels for one parsed line. Missing fields produce an
// empty label (omitted from the record) rather than a literal placeholder.
func (l *Labeler) Labels(fields map[string]string) Labels {
	labs := Labels{
		Source:  renderTemplate(l.spec.Source, fields),
		Service: renderTemplate(l.spec.Service, fields),
		Unit:    renderTemplate(l.spec.Unit, fields),
		Level:   l.level(fields),
	}
	if labs.Source == "" {
		labs.Source = l.spec.Source
	}
	return labs
}

// level applies the level spec: a template over fields, or a rule mapping
// over one field's value. `from` may name several fields in priority order
// ("level,stream": a JSON line's own level first, then the file-name hint).
func (l *Labeler) level(fields map[string]string) string {
	lv := l.spec.Level
	if lv.From != "" {
		for _, name := range strings.Split(lv.From, ",") {
			if v := fields[strings.TrimSpace(name)]; v != "" {
				return mapLevel(lv, v)
			}
		}
		return mapLevel(lv, "")
	}
	return renderTemplate(lv.Value, fields)
}

// mapLevel matches a field value against the rule keys: exact match first,
// then digit classes ("5xx"), then ranges ("400-499"), then default. Keys and
// values are compared case-insensitively so "WARNING" matches "warning".
// A Modulo on the spec reduces the value first (kernel pri % 8 = severity).
func mapLevel(lv LevelSpec, value string) string {
	if value == "" {
		return lv.Default
	}
	v := strings.ToLower(strings.TrimSpace(value))
	if lv.Modulo > 0 {
		if n, err := strconv.Atoi(v); err == nil {
			v = strconv.Itoa(((n % lv.Modulo) + lv.Modulo) % lv.Modulo)
		}
	}

	if rule, ok := lv.Rules[v]; ok {
		return rule
	}
	if len(v) > 0 {
		if rule, ok := lv.Rules[string(v[0])+"xx"]; ok && isDigits(v) {
			return rule
		}
	}
	for key, rule := range lv.Rules {
		if lo, hi, ok := parseRange(key); ok {
			if n, err := strconv.Atoi(v); err == nil && n >= lo && n <= hi {
				return rule
			}
		}
	}
	return lv.Default
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return len(s) > 0
}

func parseRange(key string) (lo, hi int, ok bool) {
	i := strings.IndexByte(key, '-')
	if i <= 0 {
		return 0, 0, false
	}
	lo, err1 := strconv.Atoi(key[:i])
	hi, err2 := strconv.Atoi(key[i+1:])
	if err1 != nil || err2 != nil || lo > hi {
		return 0, 0, false
	}
	return lo, hi, true
}

// renderTemplate substitutes {field} placeholders from parsed fields.
func renderTemplate(tmpl string, fields map[string]string) string {
	if tmpl == "" || !strings.ContainsRune(tmpl, '{') {
		return tmpl
	}
	var b strings.Builder
	rest := tmpl
	for {
		start := strings.IndexByte(rest, '{')
		if start < 0 {
			b.WriteString(rest)
			break
		}
		end := strings.IndexByte(rest[start:], '}')
		if end < 0 {
			b.WriteString(rest)
			break
		}
		end += start
		b.WriteString(rest[:start])
		name := rest[start+1 : end]
		b.WriteString(fields[name])
		rest = rest[end+1:]
	}
	return b.String()
}

// severityLevels are syslog severity names in order; used to route records to
// stderr (the red stream in the UI) when the level says something is wrong.
var errorLevels = map[string]bool{
	"emerg": true, "emergency": true, "alert": true, "crit": true, "critical": true,
	"err": true, "error": true, "fatal": true, "panic": true, "severe": true,
}

// LogType routes a labelled record to stdout or stderr in the UI.
func LogType(level string) models.LogType {
	if errorLevels[strings.ToLower(level)] {
		return models.MessageTypeStderr
	}
	return models.MessageTypeStdout
}

// Origin builds the message origin for a record of an attachment. File and
// Container are filled by the caller when the reader knows them.
func (l *Labels) Origin(file string) *models.MessageOrigin {
	return &models.MessageOrigin{
		File:    file,
		Source:  l.Source,
		Service: l.Service,
		Unit:    l.Unit,
		Level:   l.Level,
	}
}
