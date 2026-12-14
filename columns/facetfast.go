package columns

import (
	"bytes"
	"strconv"
	"unsafe"

	"github.com/buger/jsonparser"
	"github.com/logdyhq/logdy-core/models"
)

// facetData views the record's content as bytes; the unsafe import is that
// one read-only view.

// The ingest facet evaluation reads the faceted columns straight out of the
// record's JSON bytes in one pass (jsonparser.EachKeyErr): the values come
// back as byte views, only the handful of strings the arena needs are ever
// created, and repeated facet values are shared through a per-set table. A
// layout that does not qualify (a faceted JavaScript column, a timestamp or an
// array-path facet) keeps the decoded path, row for row as before.

// facetInternMax / facetInternLen bound the per-set value table, like the
// funnel's own facet interning: only short repeated values are worth sharing.
const (
	facetInternMax = 50_000
	facetInternLen = 32
)

// facetFastCol is one faceted declarative column compiled for the byte pass.
type facetFastCol struct {
	name    string
	kind    string
	pathIdx int
}

// facetFastVal is one matched value of the byte pass: the view into the line
// and the JSON type jsonparser saw.
type facetFastVal struct {
	present bool
	value   []byte
	vt      jsonparser.ValueType
}

// addFacetFast records a faceted declarative column for the byte pass, or
// reports that the layout cannot use it.
//
// Array-index paths ("items.1.id") and timestamp columns stay on the decoded
// path: the first because jsonparser indexes arrays by "[N]" (a numeric key in
// an object would differ), the second because a timestamp facet renders a
// parsed date, not a value.
func (s *Set) addFacetFast(name string, extract *extractSpec) bool {
	if extract == nil || extract.kind == "timestamp" {
		return false
	}
	for _, segment := range extract.segments {
		if isNumericSegment(segment) {
			return false
		}
	}

	// one unique path per value slot: EachKey reports a path once, even when
	// two columns read the same one
	pathIdx := -1
	for i, path := range s.facetFastPaths {
		if samePath(path, extract.segments) {
			pathIdx = i
			break
		}
	}
	if pathIdx < 0 {
		pathIdx = len(s.facetFastPaths)
		s.facetFastPaths = append(s.facetFastPaths, extract.segments)
	}

	s.facetFast = append(s.facetFast, facetFastCol{name: name, kind: extract.kind, pathIdx: pathIdx})
	return true
}

func isNumericSegment(segment string) bool {
	if segment == "" {
		return false
	}
	for i := 0; i < len(segment); i++ {
		if segment[i] < '0' || segment[i] > '9' {
			return false
		}
	}
	return true
}

func samePath(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// facetData returns the record's JSON bytes: the payload when it differs from
// the content, otherwise the content itself as a read-only view. The view is
// only used for the duration of the extraction: the values kept (the facets)
// are interned strings, never slices of the line.
func facetData(msg models.Message) []byte {
	if len(msg.JsonContent) > 0 {
		return msg.JsonContent
	}
	if msg.IsJson && len(msg.Content) > 0 {
		return unsafe.Slice(unsafe.StringData(msg.Content), len(msg.Content))
	}
	return nil
}

// facetsFastLocked runs the one-pass extraction. Callers hold s.mu. It reports
// false when the value shapes need the decoded path (an object or array read
// as a string: the decoded rendering prints the Go value).
func (s *Set) facetsFastLocked(data []byte) ([]models.Facet, bool) {
	// EachKeyErr is permissive: a truncated or padded document still yields
	// the fields it walked past. The decoded path validates through
	// json.Unmarshal, so the byte pass only takes whole objects.
	if !looksLikeJSONObject(data) {
		return nil, false
	}

	vals := s.facetVals
	for i := range vals {
		vals[i] = facetFastVal{}
	}

	failed := false
	err := jsonparser.EachKeyErr(data, func(idx int, value []byte, vt jsonparser.ValueType, err error) error {
		if err != nil {
			failed = true
			return err
		}
		if idx >= 0 && idx < len(vals) {
			vals[idx] = facetFastVal{present: true, value: value, vt: vt}
		}
		return nil
	}, s.facetFastPaths...)
	if err != nil || failed {
		return nil, false
	}

	out := s.facetOut[:0]
	for i := range s.facetFast {
		col := &s.facetFast[i]
		v := vals[col.pathIdx]
		if !v.present {
			continue
		}
		text, ok := s.renderFacetFast(col, v)
		if !ok {
			return nil, false
		}
		if text == "" {
			continue
		}
		out = append(out, models.Facet{Name: col.name, Value: text})
	}
	s.facetOut = out
	if len(out) == 0 {
		// the decoded path returns a nil slice when nothing matched
		return nil, true
	}
	return out, true
}

// looksLikeJSONObject reports whether the trimmed data starts with '{' and
// ends with '}': the whole-object shape the byte pass assumes.
func looksLikeJSONObject(data []byte) bool {
	trimmed := bytes.TrimSpace(data)

	return len(trimmed) >= 2 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}'
}

// renderFacetFast renders one matched value the way the decoded path does:
// the same text for strings (unescaped), numbers (the decoded float printed
// with the shortest form), bools and null. ok=false means the value needs the
// decoded rendering; an empty text with ok=true is the decoded path's
// "skipped" (a null, or a value the declared type rejects).
func (s *Set) renderFacetFast(col *facetFastCol, v facetFastVal) (string, bool) {
	switch col.kind {
	case "string":
		switch v.vt {
		case jsonparser.String:
			value, ok := s.unescapeIfNeeded(v.value)
			if !ok {
				return "", false
			}
			return s.internBytes(value), true
		case jsonparser.Number:
			if text, ok := canonicalNumber(v.value); ok {
				return s.internBytes(text), true
			}
			f, err := jsonparser.ParseFloat(v.value)
			if err != nil {
				return "", false
			}
			return s.internString(strconv.FormatFloat(f, 'f', -1, 64)), true
		case jsonparser.Boolean:
			return s.internBytes(v.value), true
		case jsonparser.Null:
			// the decoded path renders nil as empty and the facet is skipped
			return "", true
		default:
			// an object or array read as a string prints the decoded Go value
			return "", false
		}

	case "number":
		switch v.vt {
		case jsonparser.Number:
			if text, ok := canonicalNumber(v.value); ok {
				return s.internBytes(text), true
			}
			f, err := jsonparser.ParseFloat(v.value)
			if err != nil {
				return "", true
			}
			return s.internString(strconv.FormatFloat(f, 'f', -1, 64)), true
		case jsonparser.String:
			f, err := strconv.ParseFloat(string(bytes.TrimSpace(v.value)), 64)
			if err != nil {
				return "", true
			}
			return s.internString(strconv.FormatFloat(f, 'f', -1, 64)), true
		default:
			return "", true
		}

	case "bool":
		switch v.vt {
		case jsonparser.Boolean:
			return s.internBytes(v.value), true
		case jsonparser.String:
			b, err := strconv.ParseBool(string(bytes.TrimSpace(v.value)))
			if err != nil {
				return "", true
			}
			return s.internString(strconv.FormatBool(b)), true
		default:
			return "", true
		}
	}

	return "", false
}

// canonicalNumber reports whether the JSON number literal is already the
// shortest decimal form the decoded path prints (strconv's 'f' with -1):
// "12", "-0.5" are; "1.50", "1e3", "01" are not and get parsed and reprinted.
// The literal is returned as the bytes it already is.
func canonicalNumber(b []byte) ([]byte, bool) {
	i := 0
	if i < len(b) && b[i] == '-' {
		i++
	}
	if i >= len(b) {
		return nil, false
	}
	if b[i] == '0' {
		i++
	} else if b[i] >= '1' && b[i] <= '9' {
		for i < len(b) && b[i] >= '0' && b[i] <= '9' {
			i++
		}
	} else {
		return nil, false
	}
	if i == len(b) {
		return b, true
	}
	if b[i] != '.' {
		return nil, false
	}
	i++
	runs := 0
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		i++
		runs++
	}
	if i != len(b) || runs == 0 || b[len(b)-1] == '0' {
		return nil, false
	}
	return b, true
}

// unescapeIfNeeded resolves the JSON escapes of a string value. The common
// case has none: the bytes are the value.
func (s *Set) unescapeIfNeeded(b []byte) ([]byte, bool) {
	if bytes.IndexByte(b, '\\') < 0 {
		return b, true
	}
	out, err := jsonparser.Unescape(b, s.unescapeBuf[:0])
	if err != nil {
		return nil, false
	}
	s.unescapeBuf = out
	return out, true
}

// internBytes shares repeated short facet values: a lookup by the bytes, the
// one string copy only when a value is new.
func (s *Set) internBytes(b []byte) string {
	if len(b) > facetInternLen {
		return string(b)
	}
	if v, ok := s.facetIntern[string(b)]; ok {
		return v
	}
	v := string(b)
	if s.facetIntern == nil {
		s.facetIntern = make(map[string]string, 64)
	}
	if len(s.facetIntern) < facetInternMax {
		s.facetIntern[v] = v
	}
	return v
}

// internString is internBytes for a string already built.
func (s *Set) internString(v string) string {
	if len(v) > facetInternLen {
		return v
	}
	if shared, ok := s.facetIntern[v]; ok {
		return shared
	}
	if s.facetIntern == nil {
		s.facetIntern = make(map[string]string, 64)
	}
	if len(s.facetIntern) < facetInternMax {
		s.facetIntern[v] = v
	}
	return v
}
