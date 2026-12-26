package columns

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/logdyhq/logdy-core/models"
)

// Declarative column extraction: a column that names a path and a type needs
// no JavaScript — the common case for JSON lines is a lookup plus a format.
// goja stays for computed columns (the handlerTsCode escape hatch).
type extractSpec struct {
	segments   []string
	kind       string // string | number | bool | timestamp
	dateFormat string // "" = auto-detect
}

// compileExtract parses a declarative column spec: "from" is a dotted path
// into the record (context.operationName, data.items.0.id), "type" is one of
// string/number/bool/timestamp, and dateFormat is a Go layout for timestamps
// whose shape detection cannot guess (auto when empty).
func compileExtract(from, kind, dateFormat string) (*extractSpec, error) {
	from = strings.TrimSpace(from)
	if from == "" {
		return nil, fmt.Errorf("empty path")
	}

	kind = strings.ToLower(strings.TrimSpace(kind))
	switch kind {
	case "":
		kind = "string"
	case "string", "number", "bool", "timestamp":
	default:
		return nil, fmt.Errorf("unknown type %q (want string, number, bool or timestamp)", kind)
	}

	// "auto" is what the docs used to call the default: the same as leaving
	// dateFormat out, which is the only thing auto-detection keys on. A
	// layout of the literal word "auto" would fail on every value, so configs
	// written from those docs keep working instead.
	dateFormat = strings.TrimSpace(dateFormat)
	if strings.EqualFold(dateFormat, "auto") {
		dateFormat = ""
	}

	return &extractSpec{
		segments:   strings.Split(from, "."),
		kind:       kind,
		dateFormat: dateFormat,
	}, nil
}

// cell resolves the spec against one record. The JSON payload is walked by
// segments so numbers and bools keep their type. (Non-JSON lines keep using
// handlerTsCode for now: their parsed fields are not retained on the record.)
func (e *extractSpec) cell(msg models.Message) Cell {
	var payload any
	if msg.IsJson || len(msg.JsonContent) > 0 {
		_ = msg.DecodeJSON(&payload)
	}
	return e.cellFrom(payload)
}

// cellFrom resolves against an already-decoded payload: a set of columns
// decodes the record once and shares it, instead of parsing the JSON per
// column (four columns meant four Unmarshals per line).
func (e *extractSpec) cellFrom(payload any) Cell {
	value, ok := walkSegments(payload, e.segments)
	if !ok {
		return Cell{}
	}

	text, err := e.render(value)
	if err != nil {
		return Cell{Error: err.Error()}
	}
	return Cell{Text: text}
}

// decodeJSON decodes a record payload once per lookup.
func decodeJSON(raw []byte) (any, error) {
	var parsed any
	err := json.Unmarshal(raw, &parsed)
	return parsed, err
}

// walkSegments walks a decoded JSON value by path segments; a numeric
// segment indexes arrays.
func walkSegments(value any, segments []string) (any, bool) {
	current := value
	for _, segment := range segments {
		switch node := current.(type) {
		case map[string]any:
			v, ok := node[segment]
			if !ok {
				return nil, false
			}
			current = v
		case []any:
			index, err := strconv.Atoi(segment)
			if err != nil || index < 0 || index >= len(node) {
				return nil, false
			}
			current = node[index]
		default:
			return nil, false
		}
	}
	return current, true
}

// render formats one extracted value as the declared type.
func (e *extractSpec) render(value any) (string, error) {
	switch e.kind {
	case "string":
		return renderString(value)
	case "number":
		return renderNumber(value)
	case "bool":
		return renderBool(value)
	case "timestamp":
		return e.renderTime(value)
	default:
		return "", fmt.Errorf("unknown type %q", e.kind)
	}
}

func renderString(value any) (string, error) {
	switch v := value.(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	case bool:
		return strconv.FormatBool(v), nil
	default:
		return fmt.Sprint(v), nil
	}
}

func renderNumber(value any) (string, error) {
	switch v := value.(type) {
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return "", fmt.Errorf("not a number: %q", v)
		}
		return strconv.FormatFloat(f, 'f', -1, 64), nil
	case nil:
		return "", nil
	default:
		return "", fmt.Errorf("not a number: %v", v)
	}
}

func renderBool(value any) (string, error) {
	switch v := value.(type) {
	case bool:
		return strconv.FormatBool(v), nil
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return "", fmt.Errorf("not a bool: %q", v)
		}
		return strconv.FormatBool(b), nil
	case nil:
		return "", nil
	default:
		return "", fmt.Errorf("not a bool: %v", v)
	}
}

// renderTime parses the declared timestamp (auto-detecting the common shapes
// unless a layout is configured) and renders it at second precision.
func (e *extractSpec) renderTime(value any) (string, error) {
	parsed, err := e.parseTime(value)
	if err != nil {
		return "", err
	}
	return parsed.Format("2006-01-02 15:04:05"), nil
}

func (e *extractSpec) parseTime(value any) (time.Time, error) {
	switch v := value.(type) {
	case float64:
		// unix seconds or milliseconds, judged by magnitude
		if v > 1e12 {
			return time.UnixMilli(int64(v)), nil
		}
		return time.Unix(int64(v), 0), nil
	case string:
		text := strings.TrimSpace(v)
		if e.dateFormat != "" {
			parsed, err := time.Parse(e.dateFormat, text)
			if err != nil {
				return time.Time{}, fmt.Errorf("date %q does not match %q", text, e.dateFormat)
			}
			return parsed, nil
		}
		for _, layout := range autoTimeLayouts {
			if parsed, err := time.Parse(layout, text); err == nil {
				return parsed, nil
			}
		}
		return time.Time{}, fmt.Errorf("unrecognised date %q (set the column's dateFormat to a Go layout, such as 2006-01-02T15:04:05.999-0700)", text)
	default:
		return time.Time{}, fmt.Errorf("not a date: %v", value)
	}
}

// autoTimeLayouts are the shapes the default (no dateFormat, or "auto")
// recognises, newest first. RFC3339 covers most JSON logging; the rest are
// common legacy forms.
var autoTimeLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02 15:04:05",
	"2006-01-02 15:04",
	"2006-01-02",
	"02/Jan/2006:15:04:05 -0700", // CLF
	"Jan  2 15:04:05",            // syslog
}
