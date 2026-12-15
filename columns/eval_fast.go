package columns

import (
	"bytes"
	"strconv"

	"github.com/buger/jsonparser"
	"github.com/logdyhq/logdy-core/models"
)

// The read-side column rendering (Evaluate) reads declarative columns straight
// from the record's JSON bytes in one pass, the way the facet index does: no
// decode into a map, no per-value strings beyond the cells themselves. A set
// with a JavaScript column keeps the goja path, and a value shape the byte pass
// cannot render exactly (an object printed by fmt) falls back to the decode.

type evalFastCol struct {
	id      string
	name    string
	faceted bool
	kind    string
	pathIdx int
	// extract is kept for the timestamp kind: its layouts and its error strings
	// are the decoded path's.
	extract *extractSpec
}

// addEvalFast records one declarative column for the byte pass. It reports
// whether the column qualifies: an array-index path ("items.1.id") stays on the
// decoded path, where a numeric segment indexes an array (the byte pass reads
// object keys).
func (s *Set) addEvalFast(id, name string, faceted bool, extract *extractSpec) bool {
	for _, segment := range extract.segments {
		if isNumericSegment(segment) {
			return false
		}
	}
	pathIdx := -1
	for i, path := range s.evalFastPaths {
		if samePath(path, extract.segments) {
			pathIdx = i
			break
		}
	}
	if pathIdx < 0 {
		pathIdx = len(s.evalFastPaths)
		s.evalFastPaths = append(s.evalFastPaths, extract.segments)
	}
	s.evalFastCols = append(s.evalFastCols, evalFastCol{
		id: id, name: name, faceted: faceted, kind: extract.kind,
		pathIdx: pathIdx, extract: extract,
	})
	return true
}

// evalFastLocked renders every column from the record's JSON bytes. It reports
// false when a value needs the decoded rendering; the caller then takes the
// general path for this record.
func (s *Set) evalFastLocked(data []byte) (map[string]models.Cell, bool) {
	vals := s.evalVals
	for i := range vals {
		vals[i] = facetFastVal{}
	}
	if len(data) > 0 {
		_ = jsonparser.EachKeyErr(data, func(idx int, value []byte, vt jsonparser.ValueType, err error) error {
			if err != nil {
				return err
			}
			if idx >= 0 && idx < len(vals) {
				vals[idx] = facetFastVal{present: true, value: value, vt: vt}
			}
			return nil
		}, s.evalFastPaths...)
	}

	cells := make(map[string]models.Cell, len(s.evalFastCols))
	for i := range s.evalFastCols {
		col := &s.evalFastCols[i]
		v := vals[col.pathIdx]
		if !v.present {
			cells[col.id] = models.Cell{}
			continue
		}
		text, cellErr, ok := s.renderEvalFast(col, v)
		if !ok {
			return nil, false
		}
		cell := models.Cell{Text: text, Error: cellErr}
		if col.faceted && cell.Error == "" && cell.Text != "" {
			cell.Facets = append(cell.Facets, models.Facet{Name: col.name, Value: cell.Text})
		}
		cells[col.id] = cell
	}
	return cells, true
}

// renderEvalFast renders one value exactly as the decoded extract does: the
// same text, the same error strings, the same null handling. ok=false means the
// value's decoded rendering differs (an object or array printed by fmt).
func (s *Set) renderEvalFast(col *evalFastCol, v facetFastVal) (string, string, bool) {
	switch col.kind {
	case "string":
		switch v.vt {
		case jsonparser.String:
			value, ok := s.unescapeIfNeeded(v.value)
			if !ok {
				return "", "", false
			}
			return s.internBytes(value), "", true
		case jsonparser.Number:
			if text, ok := canonicalNumber(v.value); ok {
				return s.internBytes(text), "", true
			}
			f, err := jsonparser.ParseFloat(v.value)
			if err != nil {
				return "", "", false
			}
			return s.internString(strconv.FormatFloat(f, 'f', -1, 64)), "", true
		case jsonparser.Boolean:
			return s.internBytes(v.value), "", true
		case jsonparser.Null:
			return "", "", true
		default:
			return "", "", false
		}

	case "number":
		switch v.vt {
		case jsonparser.Number:
			if text, ok := canonicalNumber(v.value); ok {
				return s.internBytes(text), "", true
			}
			f, err := jsonparser.ParseFloat(v.value)
			if err != nil {
				return "", "", false
			}
			return s.internString(strconv.FormatFloat(f, 'f', -1, 64)), "", true
		case jsonparser.String:
			text, ok := s.unescapeIfNeeded(v.value)
			if !ok {
				return "", "", false
			}
			value := string(text)
			f, err := strconv.ParseFloat(string(bytes.TrimSpace(text)), 64)
			if err != nil {
				return "", `not a number: ` + quoteGo(value), true
			}
			return s.internString(strconv.FormatFloat(f, 'f', -1, 64)), "", true
		case jsonparser.Null:
			return "", "", true
		case jsonparser.Boolean:
			return "", "not a number: " + goBool(string(v.value)), true
		default:
			return "", "", false
		}

	case "bool":
		switch v.vt {
		case jsonparser.Boolean:
			return s.internBytes(v.value), "", true
		case jsonparser.String:
			text, ok := s.unescapeIfNeeded(v.value)
			if !ok {
				return "", "", false
			}
			b, err := strconv.ParseBool(string(bytes.TrimSpace(text)))
			if err != nil {
				return "", `not a bool: ` + quoteGo(string(text)), true
			}
			return s.internString(strconv.FormatBool(b)), "", true
		case jsonparser.Null:
			return "", "", true
		case jsonparser.Number:
			if text, ok := canonicalNumber(v.value); ok {
				return "", "not a bool: " + string(text), true
			}
			f, err := jsonparser.ParseFloat(v.value)
			if err != nil {
				return "", "", false
			}
			return "", "not a bool: " + strconv.FormatFloat(f, 'g', -1, 64), true
		default:
			return "", "", false
		}

	case "timestamp":
		switch v.vt {
		case jsonparser.String:
			text, ok := s.unescapeIfNeeded(v.value)
			if !ok {
				return "", "", false
			}
			t, err := col.extract.parseTime(string(text))
			if err != nil {
				return "", err.Error(), true
			}
			return t.Format("2006-01-02 15:04:05"), "", true
		case jsonparser.Number:
			f, err := jsonparser.ParseFloat(v.value)
			if err != nil {
				return "", "", false
			}
			t, err := col.extract.parseTime(f)
			if err != nil {
				return "", err.Error(), true
			}
			return t.Format("2006-01-02 15:04:05"), "", true
		case jsonparser.Null:
			return "", "not a date: <nil>", true
		case jsonparser.Boolean:
			return "", "not a date: " + string(v.value), true
		default:
			return "", "", false
		}
	}
	return "", "", false
}

// quoteGo is fmt's %q for a string.
func quoteGo(s string) string { return strconv.Quote(s) }

// goBool is %v for a JSON boolean's literal.
func goBool(lit string) string {
	if lit == "true" {
		return "true"
	}
	return "false"
}
