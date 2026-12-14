package sources

import (
	"sort"
	"strconv"
	"strings"
	"sync"
)

// FieldStat describes one parsed field across the records of a source item:
// how present it is, what kind of values it carries and what they look like.
// It is the inventory behind "pull this JSON field out as a column" — and
// the answer to "what is in this file?" before anything is loaded.
type FieldStat struct {
	Path string `json:"path"`
	// Count is how many records carried the field (Records is the denominator).
	Count int64 `json:"count"`
	// Kind is what a column for this field would render: text, number, bool,
	// json (object/array) or mixed when the values disagree.
	Kind string `json:"kind"`
	// Samples are a few example values (capped), enough to recognise the field.
	Samples []string `json:"samples,omitempty"`
	// Distinct is a capped count of different values: high means an
	// identifier (a poor facet), low means a category (a good one).
	Distinct int64 `json:"distinct"`
}

// FieldStats is one inventory snapshot: the record denominator plus the
// fields seen in it.
type FieldStats struct {
	Records int64       `json:"records"`
	Fields  []FieldStat `json:"fields"`
}

// fieldIndex accumulates field statistics for one (source, item) key. The
// caps keep a pathological line (a field per record) from growing the
// inventory without bound.
const (
	fieldIndexCap    = 512
	fieldSampleCap   = 3
	fieldDistinctCap = 1000
)

type fieldIndex struct {
	mu      sync.Mutex
	records int64
	fields  map[string]*fieldEntry
	// distinct tracks per-field distinct values up to fieldDistinctCap, then
	// stops counting exactly and just marks "many".
	distinct map[string]map[string]bool
}

type fieldEntry struct {
	count   int64
	kind    string
	samples []string
}

func newFieldIndex() *fieldIndex {
	return &fieldIndex{
		fields:   map[string]*fieldEntry{},
		distinct: map[string]map[string]bool{},
	}
}

// observe records one parsed record's fields (dotted paths, string values —
// the parser output shape).
func (fi *fieldIndex) observe(fields map[string]string) {
	fi.mu.Lock()
	defer fi.mu.Unlock()

	fi.records++
	for path, value := range fields {
		entry, ok := fi.fields[path]
		if !ok {
			if len(fi.fields) >= fieldIndexCap {
				continue
			}
			entry = &fieldEntry{}
			fi.fields[path] = entry
			fi.distinct[path] = map[string]bool{}
		}

		entry.count++
		kind := valueKind(value)
		if entry.kind == "" {
			entry.kind = kind
		} else if entry.kind != kind {
			entry.kind = "mixed"
		}
		if len(entry.samples) < fieldSampleCap && !containsString(entry.samples, value) {
			entry.samples = append(entry.samples, value)
		}

		seen := fi.distinct[path]
		if seen != nil {
			if len(seen) < fieldDistinctCap {
				seen[value] = true
			} else if !seen[value] {
				// over the cap: collapse to "many" and stop tracking
				fi.distinct[path] = nil
			}
		}
	}
}

// snapshot returns the inventory sorted by presence (fields of every record
// first), then by name for stability.
func (fi *fieldIndex) snapshot() FieldStats {
	fi.mu.Lock()
	defer fi.mu.Unlock()

	out := FieldStats{Records: fi.records, Fields: make([]FieldStat, 0, len(fi.fields))}
	for path, entry := range fi.fields {
		distinct := int64(len(fi.distinct[path]))
		if fi.distinct[path] == nil {
			distinct = int64(fieldDistinctCap + 1)
		}
		out.Fields = append(out.Fields, FieldStat{
			Path:     path,
			Count:    entry.count,
			Kind:     entry.kind,
			Samples:  append([]string(nil), entry.samples...),
			Distinct: distinct,
		})
	}

	sort.Slice(out.Fields, func(i, j int) bool {
		if out.Fields[i].Count != out.Fields[j].Count {
			return out.Fields[i].Count > out.Fields[j].Count
		}
		return out.Fields[i].Path < out.Fields[j].Path
	})
	return out
}

// valueKind classifies a stringified value the way a column would render it.
func valueKind(value string) string {
	v := strings.TrimSpace(value)
	switch v {
	case "":
		return "text"
	case "true", "false":
		return "bool"
	case "null":
		return "null"
	}
	if looksNumeric(v) {
		if _, err := strconv.ParseFloat(v, 64); err == nil {
			return "number"
		}
	}
	if strings.HasPrefix(v, "{") || strings.HasPrefix(v, "[") {
		return "json"
	}
	if len(v) >= 11 && v[0] >= '0' && v[0] <= '9' && v[4] == '-' && v[7] == '-' &&
		(v[10] == 'T' || v[10] == ' ') {
		return "timestamp"
	}
	return "text"
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// looksNumeric gates the ParseFloat probe: a failed parse allocates its error,
// and the inventory runs over thousands of text values (messages, routes).
func looksNumeric(v string) bool {
	i := 0
	if i < len(v) && (v[i] == '-' || v[i] == '+') {
		i++
	}
	if i == len(v) {
		return false
	}
	digits := false
	for ; i < len(v); i++ {
		c := v[i]
		if c >= '0' && c <= '9' {
			digits = true
			continue
		}
		if c == '.' || c == 'e' || c == 'E' || c == '+' || c == '-' {
			continue
		}
		return false
	}
	return digits
}
