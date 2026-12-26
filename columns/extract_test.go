package columns

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func msgWithJSON(t *testing.T, body string) models.Message {
	t.Helper()
	require.True(t, json.Valid([]byte(body)), "test fixture must be valid json")
	return models.Message{Content: body, JsonContent: json.RawMessage(body)}
}

func TestExtractTypedValues(t *testing.T) {
	msg := msgWithJSON(t, `{
		"message": "updateOne",
		"context": {"operationName": "insertMany", "duration": 12, "ok": true},
		"items": [{"id": "first"}, {"id": "second"}],
		"timestamp": "2026-12-11T20:42:05.311Z"
	}`)

	cases := []struct {
		from, kind, dateFormat, want string
	}{
		{"message", "string", "", "updateOne"},
		{"context.operationName", "string", "", "insertMany"},
		{"context.duration", "number", "", "12"},
		{"context.ok", "bool", "", "true"},
		{"items.1.id", "string", "", "second"},
		{"timestamp", "timestamp", "", "2026-12-11 20:42:05"},
		{"context.missing", "string", "", ""},
	}
	for _, c := range cases {
		spec, err := compileExtract(c.from, c.kind, c.dateFormat)
		require.NoError(t, err, c.from)
		assert.Equal(t, c.want, spec.cell(msg).Text, c.from)
	}
}

func TestExtractNumberFromStrings(t *testing.T) {
	msg := msgWithJSON(t, `{"duration": "42.5", "bad": "abc"}`)

	spec, err := compileExtract("duration", "number", "")
	require.NoError(t, err)
	assert.Equal(t, "42.5", spec.cell(msg).Text)

	spec, err = compileExtract("bad", "number", "")
	require.NoError(t, err)
	assert.NotEmpty(t, spec.cell(msg).Error, "a non-numeric value says so")
}

func TestExtractTimestampLayouts(t *testing.T) {
	// explicit layouts cover shapes detection cannot guess
	msg := msgWithJSON(t, `{"when": "11/Dec/2026:20:42:05 +0000"}`)
	spec, err := compileExtract("when", "timestamp", "02/Jan/2006:15:04:05 -0700")
	require.NoError(t, err)
	assert.Equal(t, "2026-12-11 20:42:05", spec.cell(msg).Text)

	// unix milliseconds are detected by magnitude
	msg = msgWithJSON(t, `{"when": 1797022925000}`)
	spec, err = compileExtract("when", "timestamp", "")
	require.NoError(t, err)
	assert.Equal(t, time.UnixMilli(1797022925000).Format("2006-01-02 15:04:05"), spec.cell(msg).Text)

	// an unknown shape is an error, not a wrong guess
	msg = msgWithJSON(t, `{"when": "yesterday-ish"}`)
	spec, err = compileExtract("when", "timestamp", "")
	require.NoError(t, err)
	assert.NotEmpty(t, spec.cell(msg).Error)

	// "auto" means auto-detection, the same as leaving dateFormat out — the
	// docs called it the default, and configs written from them use it
	msg = msgWithJSON(t, `{"when": "2026-12-11T20:42:05.311Z"}`)
	for _, auto := range []string{"auto", "AUTO", " auto "} {
		spec, err = compileExtract("when", "timestamp", auto)
		require.NoError(t, err)
		assert.Equal(t, "2026-12-11 20:42:05", spec.cell(msg).Text, auto)
	}

	// a numeric offset without a colon is not RFC 3339, so no auto layout
	// matches it: the shape has to be pinned with a layout. The rendered cell
	// is seconds, in the value's own offset.
	msg = msgWithJSON(t, `{"when": "2026-10-22T00:12:48.939+0200"}`)
	spec, err = compileExtract("when", "timestamp", "")
	require.NoError(t, err)
	assert.NotEmpty(t, spec.cell(msg).Error)
	spec, err = compileExtract("when", "timestamp", "2006-01-02T15:04:05.999-0700")
	require.NoError(t, err)
	cell := spec.cell(msg)
	require.Empty(t, cell.Error)
	assert.Equal(t, "2026-10-22 00:12:48", cell.Text)
}

func TestCompileExtractRejectsNonsense(t *testing.T) {
	_, err := compileExtract("", "string", "")
	require.Error(t, err)

	_, err = compileExtract("x", "float", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown type")
}

// A declarative column compiles without JavaScript and renders + facets
// through the fast path.
func TestDeclarativeColumnInASet(t *testing.T) {
	set, err := Compile([]byte(`{
		"name": "test",
		"columns": [
			{"id": "op", "name": "Operation", "from": "context.operationName", "type": "string", "faceted": true},
			{"id": "dur", "name": "Duration", "from": "context.duration", "type": "number"}
		]
	}`))
	require.NoError(t, err)
	require.NotNil(t, set)
	assert.False(t, set.hasJS, "no JavaScript for a declarative layout")

	msg := msgWithJSON(t, `{"context": {"operationName": "insertMany", "duration": 12}}`)
	cells, err := set.Evaluate(msg)
	require.NoError(t, err)
	assert.Equal(t, "insertMany", cells["op"].Text)
	assert.Equal(t, "12", cells["dur"].Text)

	facets, err := set.EvaluateFacets(msg)
	require.NoError(t, err)
	assert.Contains(t, facets, models.Facet{Name: "Operation", Value: "insertMany"},
		"a declarative column indexes its facet value too")
}
