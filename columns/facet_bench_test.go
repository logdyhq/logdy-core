package columns

import (
	"testing"

	"github.com/logdyhq/logdy-core/models"
)

// benchLine is a trader-style JSON line: the shape the ingest facet
// evaluation sees on every record.
const benchLine = `{"timestamp":"2026-12-11T20:12:12.311Z","level":"debug","message":"updateOne","context":{"operationName":"insertMany","duration":3},"prefix":"main","ctxId":"","ctx":{}}`

const layoutFaced4Declarative = `{"name":"bench","columns":[
	{"id":"a","name":"Message","faceted":true,"from":"message","type":"string"},
	{"id":"b","name":"Level","faceted":true,"from":"level","type":"string"},
	{"id":"c","name":"Prefix","faceted":true,"from":"prefix","type":"string"},
	{"id":"d","name":"Op","faceted":true,"from":"context.operationName","type":"string"}]}`

const layoutFaced4Goja = `{"name":"bench","columns":[
	{"id":"a","name":"Message","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.message })"},
	{"id":"b","name":"Level","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.level })"},
	{"id":"c","name":"Prefix","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.prefix })"},
	{"id":"d","name":"Op","faceted":true,"handlerTsCode":"(line: Message): CellHandler => ({ text: line.json_content.context.operationName })"}]}`

// The trader layout: two faceted string columns, everything declarative.
const layoutTrader = `{"name":"trader","columns":[
	{"id":"level","name":"level","from":"level","type":"string","faceted":true},
	{"id":"msg","name":"msg","from":"msg","type":"string","faceted":true},
	{"id":"ts","name":"ts","from":"ts","type":"timestamp"}]}`

func benchFacets(b *testing.B, layout, line string) {
	set, err := Compile([]byte(layout))
	if err != nil {
		b.Fatal(err)
	}
	msg := models.Message{Content: line, JsonContent: []byte(line), IsJson: true}
	b.ReportAllocs()
	b.SetBytes(int64(len(line)))
	for i := 0; i < b.N; i++ {
		facets, err := set.EvaluateFacets(msg)
		if err != nil {
			b.Fatal(err)
		}
		if len(facets) == 0 {
			b.Fatal("no facets")
		}
	}
}

func BenchmarkFacetsTrader(b *testing.B) {
	line := `{"ts":"2026-12-14T10:04:30.123Z","diff_ms":30012,"level":"debug","msg":"Binance request","data":{"n":1}}`
	benchFacets(b, layoutTrader, line)
}

func BenchmarkFacetsDeclarative4(b *testing.B) {
	benchFacets(b, layoutFaced4Declarative, benchLine)
}

func BenchmarkFacetsGoja4(b *testing.B) {
	benchFacets(b, layoutFaced4Goja, benchLine)
}
