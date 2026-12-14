package http

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/columns"
	"github.com/logdyhq/logdy-core/contentstore"
	"github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/sources"
	"github.com/valyala/fastjson"
)

func line(i int) string {
	return fmt.Sprintf(`{"timestamp":"2026-12-11T20:%02d:%02d.311Z","level":"debug","message":"updateOne","context":{"operationName":"insertMany","duration":%d},"prefix":"main","ctxId":"","ctx":{}}`, i%60, i%60, i%50)
}

// What one line of a file load costs, stage by stage. The parse-json stage
// is the full field-map parse the field inventory samples and the public
// parser API still offers; the per-line ingest reads only the wanted fields
// (sources.BenchmarkJSONLineStages).
func BenchmarkLoadStages(b *testing.B) {
	body := line(1)
	b.Run("parse-json", func(b *testing.B) {
		parser, _ := sources.ParseWith(sources.ParseSpec{Type: sources.ParseJSON})
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out := parser(body)
			if out.Free != nil {
				out.Free(out.Fields)
			}
		}
	})
	b.Run("fastjson-validate", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = fastjson.Validate(body)
		}
	})
	b.Run("goja-facets-x4", func(b *testing.B) {
		layout := `{"name":"bench","columns":[
			{"id":"a","name":"Message","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.message })"},
			{"id":"b","name":"Level","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.level })"},
			{"id":"c","name":"Prefix","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.prefix })"},
			{"id":"d","name":"Op","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.context.operationName })"}]}`
		set, _ := columns.Compile([]byte(layout))
		msg := models.Message{Content: body, JsonContent: []byte(body), IsJson: true}
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, _ = set.EvaluateFacets(msg)
		}
	})
	b.Run("declarative-facets-x4", func(b *testing.B) {
		layout := `{"name":"bench","columns":[
			{"id":"a","name":"Message","faceted":true,"from":"message","type":"string"},
			{"id":"b","name":"Level","faceted":true,"from":"level","type":"string"},
			{"id":"c","name":"Prefix","faceted":true,"from":"prefix","type":"string"},
			{"id":"d","name":"Op","faceted":true,"from":"context.operationName","type":"string"}]}`
		set, _ := columns.Compile([]byte(layout))
		msg := models.Message{Content: body, JsonContent: []byte(body), IsJson: true}
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, _ = set.EvaluateFacets(msg)
		}
	})
	b.Run("content-put", func(b *testing.B) {
		store, _ := contentstore.Open(b.TempDir(), 1<<26, 0)
		defer store.Close()
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, _ = store.Put([]byte(body))
		}
	})
	_ = filepath.Join(os.TempDir(), strings.TrimSpace("x"))
}

// The full load path as a real deploy runs it: sources manager parsing JSON,
// labels, the http funnel (dedup + intern + content store + the source pins)
// and the ingest facet evaluation of a layout with four faceted goja columns.
// The per-line JSON field work is benchmarked in sources (BenchmarkJSONLine*).
func BenchmarkFullLoadDeclarative(b *testing.B) {
	benchmarkFullLoad(b, `{"name":"bench","columns":[
		{"id":"a","name":"Message","faceted":true,"from":"message","type":"string"},
		{"id":"b","name":"Level","faceted":true,"from":"level","type":"string"},
		{"id":"c","name":"Prefix","faceted":true,"from":"prefix","type":"string"},
		{"id":"d","name":"Op","faceted":true,"from":"context.operationName","type":"string"}]}`)
}

func BenchmarkFullLoad(b *testing.B) {
	benchmarkFullLoad(b, `{"name":"bench","columns":[
		{"id":"a","name":"Message","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.message })"},
		{"id":"b","name":"Level","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.level })"},
		{"id":"c","name":"Prefix","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.prefix })"},
		{"id":"d","name":"Op","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.context.operationName })"}]}`)
}

func benchmarkFullLoad(b *testing.B, layout string) {
	dir := b.TempDir()

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		file := filepath.Join(dir, fmt.Sprintf("bench-%d.log", i))
		lines := 20000
		payload := make([]string, lines)
		for j := range payload {
			payload[j] = line(j)
		}
		_ = os.WriteFile(file, []byte(strings.Join(payload, "\n")+"\n"), 0644)

		ch := make(chan models.Message, 1024)
		store, _ := contentstore.Open(dir, 1<<26, 0)
		clients := NewClientsWithBufferShare(ch, 40000, 1<<28, 0.5)
		clients.SetContentStore(store)
		// a real config path: production's loader stats the file (throttled)
		// where an empty path takes the built-in branch that never checks
		layoutFile := filepath.Join(dir, "logdy.config.json")
		_ = os.WriteFile(layoutFile, []byte(layout), 0644)
		loader := columns.NewLoader(layoutFile)
		clients.SetColumnsLoader(loader)

		d, _ := sources.ParseDescriptor([]byte(`
source: bench
detect: [{dir: ` + dir + `}]
read:
  type: tail
  full_read: true
  paths: ["` + file + `"]
parse: {type: json}
`))
		reg := &sources.Registry{}
		reg.Register(d)
		mgr := sources.NewManager(ch, reg)
		b.StartTimer()

		if _, err := mgr.AttachItems("bench", []string{file}, true); err != nil {
			b.Fatal(err)
		}
		// the wait sleeps between checks: polling Window() in a tight loop
		// takes the ring's read lock at full speed against the ingest's write
		// lock and inflates the measured load
		for clients.Window().Count < lines {
			time.Sleep(500 * time.Microsecond)
		}

		b.StopTimer()
		mgr.Close()
		store.Close()
		b.StartTimer()
	}
}
