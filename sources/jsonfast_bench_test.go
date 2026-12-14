package sources

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/models"
	"github.com/valyala/fastjson"
)

var (
	sinkTime   time.Time
	sinkLabels Labels
	sinkOrigin *models.MessageOrigin
	sinkValid  bool
)

// benchJSONLine is a trader-style JSON line: the per-line ingestion work the
// sources manager does before the funnel sees the record.
const benchJSONLine = `{"ts":"2026-12-14T10:04:30.123Z","diff_ms":30012,"level":"debug","msg":"Binance request","data":{"n":1,"price":1.25}}`

// The JSON ingest path per line: the wanted-fields scan, the timestamp, the
// labels and the origin (the line's validation is gone: the sources are
// trusted).
func BenchmarkJSONLineFast(b *testing.B) {
	d, err := ParseDescriptor([]byte(pm2JSONDescriptor))
	if err != nil {
		b.Fatal(err)
	}
	jf := newJSONFast(d)
	path := "/var/log/trader-out.log"

	b.ReportAllocs()
	b.SetBytes(int64(len(benchJSONLine)))
	for i := 0; i < b.N; i++ {
		jf.scan(benchJSONLine)
		ts, _ := jf.timestamp()
		file := jf.fileFieldsFor(path)
		labs := jf.labels(file)
		origin := jf.origin(path, file, labs)
		sinkTime = ts
		sinkLabels = labs
		_ = origin
	}
}

// The same line through the field-map parser (the full flattened fields, the
// labels over that map): the path this replaced.
func BenchmarkJSONLineFullParse(b *testing.B) {
	d, err := ParseDescriptor([]byte(pm2JSONDescriptor))
	if err != nil {
		b.Fatal(err)
	}
	parser, err := ParseWith(d.Parse)
	if err != nil {
		b.Fatal(err)
	}
	labeler := NewLabeler(d.Map)
	path := "/var/log/trader-out.log"

	b.ReportAllocs()
	b.SetBytes(int64(len(benchJSONLine)))
	for i := 0; i < b.N; i++ {
		parsed := parser(benchJSONLine)
		fields := parsed.Fields
		fields["app"] = "trader"
		fields["stream"] = "out"
		labs := labeler.Labels(fields)
		origin := labs.Origin(path)
		sinkLabels = labs
		_ = origin
		if parsed.Free != nil {
			parsed.Free(fields)
		}
	}
}

func BenchmarkParseTsBytes(b *testing.B) {
	values := map[string]string{
		"rfc3339":  "2026-12-14T10:04:30.123Z",
		"nodate":   "2026-12-14 10:04:30",
		"epochs":   "1734213870",
		"epochms":  "1734213870123",
		"offset":   "2026-12-14T10:04:30+02:00",
		"fallback": "14/Dec/2026:10:04:30 +0000",
	}
	for name, value := range values {
		b.Run(name, func(b *testing.B) {
			raw := []byte(value)
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				t, _ := parseTsBytes(raw, "")
				sinkTime = t
			}
		})
	}
}

func BenchmarkParseTsValue(b *testing.B) {
	values := map[string]string{
		"rfc3339": "2026-12-14T10:04:30.123Z",
		"nodate":  "2026-12-14 10:04:30",
		"epochs":  "1734213870",
		"epochms": "1734213870123",
		"offset":  "2026-12-14T10:04:30+02:00",
	}
	for name, value := range values {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				t, _ := parseTsValue(value, "")
				sinkTime = t
			}
		})
	}
}

// Where the per-line JSON ingest time goes, stage by stage. The validation
// stages are not on the path: they are measured for the record.
func BenchmarkJSONLineStages(b *testing.B) {
	d, err := ParseDescriptor([]byte(pm2JSONDescriptor))
	if err != nil {
		b.Fatal(err)
	}
	jf := newJSONFast(d)
	path := "/var/log/trader-out.log"
	raw := []byte(benchJSONLine)

	// the validation this ingest used to pay for, for comparison: the sources
	// are trusted and the ingest no longer runs it
	b.Run("validate-fastjson-removed", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			sinkValid = fastjson.Validate(benchJSONLine) == nil
		}
	})
	b.Run("validate-encoding-json-removed", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			sinkValid = json.Valid(raw)
		}
	})
	jf.scan(benchJSONLine)
	file := jf.fileFieldsFor(path)
	b.Run("scan", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			jf.scan(benchJSONLine)
		}
	})
	b.Run("timestamp", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			t, _ := jf.timestamp()
			sinkTime = t
		}
	})
	b.Run("labels", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			sinkLabels = jf.labels(file)
		}
	})
	b.Run("origin", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			sinkOrigin = jf.origin(path, file, sinkLabels)
		}
	})
}
