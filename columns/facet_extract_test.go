package columns

import (
	"testing"

	"github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// facetCase is one line through a layout's faceted columns: the expected
// facets, in column order.
type facetCase struct {
	name   string
	layout string
	line   string
	want   []models.Facet
}

// The declarative facet extraction, locked case by case: these are the values
// the ingest index has always held, whatever path computes them.
func declarativeFacetCases() []facetCase {
	two := `{"name":"t","columns":[
		{"id":"level","name":"Level","from":"level","type":"string","faceted":true},
		{"id":"msg","name":"Msg","from":"msg","type":"string","faceted":true}]}`

	return []facetCase{
		{
			name: "fields in column order", layout: two, line: `{"msg":"hello","level":"debug"}`,
			want: []models.Facet{{Name: "Level", Value: "debug"}, {Name: "Msg", Value: "hello"}},
		},
		{
			name: "the fields repeat", layout: two, line: `{"level":"info","msg":"bye"}`,
			want: []models.Facet{{Name: "Level", Value: "info"}, {Name: "Msg", Value: "bye"}},
		},
		{
			name: "missing and empty fields are skipped", layout: two, line: `{"level":"","msg":"x"}`,
			want: []models.Facet{{Name: "Msg", Value: "x"}},
		},
		{
			name: "null is skipped", layout: two, line: `{"level":null,"msg":"x"}`,
			want: []models.Facet{{Name: "Msg", Value: "x"}},
		},
		{
			name: "a nested path", layout: `{"name":"t","columns":[
				{"id":"op","name":"Op","from":"context.operationName","type":"string","faceted":true}]}`,
			line: `{"context":{"operationName":"insertMany"}}`,
			want: []models.Facet{{Name: "Op", Value: "insertMany"}},
		},
		{
			name: "an escaped string is unescaped", layout: two, line: `{"level":"deb\"ug","msg":"a\nb"}`,
			want: []models.Facet{{Name: "Level", Value: `deb"ug`}, {Name: "Msg", Value: "a\nb"}},
		},
		{
			name: "a number in a string column", layout: two, line: `{"level":3,"msg":"x"}`,
			want: []models.Facet{{Name: "Level", Value: "3"}, {Name: "Msg", Value: "x"}},
		},
		{
			name: "a decimal in a string column keeps the decoded shape", layout: two, line: `{"level":1.50,"msg":"x"}`,
			want: []models.Facet{{Name: "Level", Value: "1.5"}, {Name: "Msg", Value: "x"}},
		},
		{
			name: "an exponent in a string column", layout: two, line: `{"level":1e3,"msg":"x"}`,
			want: []models.Facet{{Name: "Level", Value: "1000"}, {Name: "Msg", Value: "x"}},
		},
		{
			name: "a bool in a string column", layout: two, line: `{"level":true,"msg":"x"}`,
			want: []models.Facet{{Name: "Level", Value: "true"}, {Name: "Msg", Value: "x"}},
		},
		{
			name: "a number past the float64 round trip", layout: two,
			line: `{"level":10000000000000001,"msg":"x"}`,
			want: []models.Facet{{Name: "Level", Value: "10000000000000000"}, {Name: "Msg", Value: "x"}},
		},
		{
			name: "a number column", layout: `{"name":"t","columns":[
				{"id":"d","name":"Duration","from":"duration","type":"number","faceted":true}]}`,
			line: `{"duration":12}`,
			want: []models.Facet{{Name: "Duration", Value: "12"}},
		},
		{
			name: "a number column from a string", layout: `{"name":"t","columns":[
				{"id":"d","name":"Duration","from":"duration","type":"number","faceted":true}]}`,
			line: `{"duration":"42.5"}`,
			want: []models.Facet{{Name: "Duration", Value: "42.5"}},
		},
		{
			name: "a number column rejects text", layout: `{"name":"t","columns":[
				{"id":"d","name":"Duration","from":"duration","type":"number","faceted":true},
				{"id":"l","name":"Level","from":"level","type":"string","faceted":true}]}`,
			line: `{"duration":"abc","level":"x"}`,
			want: []models.Facet{{Name: "Level", Value: "x"}},
		},
		{
			name: "a bool column", layout: `{"name":"t","columns":[
				{"id":"b","name":"Ok","from":"ok","type":"bool","faceted":true}]}`,
			line: `{"ok":true}`,
			want: []models.Facet{{Name: "Ok", Value: "true"}},
		},
		{
			name: "a bool column from a string", layout: `{"name":"t","columns":[
				{"id":"b","name":"Ok","from":"ok","type":"bool","faceted":true}]}`,
			line: `{"ok":"TRUE"}`,
			want: []models.Facet{{Name: "Ok", Value: "true"}},
		},
		{
			name: "a timestamp column renders at second precision", layout: `{"name":"t","columns":[
				{"id":"ts","name":"Time","from":"ts","type":"timestamp","faceted":true}]}`,
			line: `{"ts":"2026-12-11T20:42:05.311Z"}`,
			want: []models.Facet{{Name: "Time", Value: "2026-12-11 20:42:05"}},
		},
		{
			name: "array index paths", layout: `{"name":"t","columns":[
				{"id":"i","name":"Item","from":"items.1.id","type":"string","faceted":true}]}`,
			line: `{"items":[{"id":"first"},{"id":"second"}]}`,
			want: []models.Facet{{Name: "Item", Value: "second"}},
		},
		{
			name: "a non-faceted column does not become a facet", layout: `{"name":"t","columns":[
				{"id":"level","name":"Level","from":"level","type":"string","faceted":true},
				{"id":"other","name":"Other","from":"other","type":"string"}]}`,
			line: `{"level":"x","other":"y"}`,
			want: []models.Facet{{Name: "Level", Value: "x"}},
		},
		{
			name: "a non-faceted js column does not disturb the facets", layout: `{"name":"t","columns":[
				{"id":"level","name":"Level","from":"level","type":"string","faceted":true},
				{"id":"raw","name":"raw","handlerTsCode":"(line: Message): CellHandler => ({ text: line.content })"}]}`,
			line: `{"level":"x"}`,
			want: []models.Facet{{Name: "Level", Value: "x"}},
		},
		{
			name: "a line that is not json has no facets", layout: two, line: `level=debug msg=x`,
			want: nil,
		},
		{
			// the ingest trusts its sources: no pass proves the line valid, so
			// a broken line yields the fields its prefix carries
			name: "a broken line yields its prefix", layout: two, line: `{"level":"x",`,
			want: []models.Facet{{Name: "Level", Value: "x"}},
		},
		{
			name: "a layout without faceted columns has none", layout: `{"name":"t","columns":[
				{"id":"level","name":"Level","from":"level","type":"string"}]}`,
			line: `{"level":"x"}`,
			want: nil,
		},
	}
}

func TestDeclarativeFacets(t *testing.T) {
	for _, c := range declarativeFacetCases() {
		t.Run(c.name, func(t *testing.T) {
			set := compileLayout(t, c.layout)

			facets, err := set.EvaluateFacets(models.Message{
				Content:     c.line,
				JsonContent: []byte(c.line),
				IsJson:      c.line != "" && c.line[0] == '{',
			})
			require.NoError(t, err)
			assert.Equal(t, c.want, facets)
		})
	}
}
