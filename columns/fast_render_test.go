package columns

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/buger/jsonparser"
	"github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCanonicalNumber(t *testing.T) {
	cases := []struct {
		in   string
		ok   bool
		want string
	}{
		{"0", true, "0"},
		{"-0", true, "-0"},
		{"12", true, "12"},
		{"-12", true, "-12"},
		{"100000000000000", true, "100000000000000"}, // 15 digits survive float64
		{"1000000000000000", false, ""},              // 16 digits do not
		{"0.5", true, "0.5"},
		{"-0.5", true, "-0.5"},
		{"12.345", true, "12.345"},
		{"0.0001", true, "0.0001"},
		{"123456789012345.5", false, ""}, // 16 significant digits
		{"1.0", false, ""},
		{"0.10", false, ""},
		{"01", false, ""},
		{"1e3", false, ""},
		{"1.", false, ""},
		{".5", false, ""},
		{"", false, ""},
		{"-", false, ""},
		{"abc", false, ""},
	}

	for _, c := range cases {
		got, ok := canonicalNumber([]byte(c.in))
		assert.Equal(t, c.ok, ok, c.in)
		if c.ok {
			assert.Equal(t, c.want, string(got), c.in)
		}
	}
}

func TestRenderFacetFastValues(t *testing.T) {
	s := &Set{}
	cases := []struct {
		name  string
		kind  string
		vt    jsonparser.ValueType
		value string
		want  string
		ok    bool
	}{
		{"string from string", "string", jsonparser.String, "hello", "hello", true},
		{"string from escaped string", "string", jsonparser.String, `a\"b`, `a"b`, true},
		{"string from invalid escape", "string", jsonparser.String, `bad\q`, "", false},
		{"string from number", "string", jsonparser.Number, "12", "12", true},
		{"string from decimal", "string", jsonparser.Number, "1.50", "1.5", true},
		{"string from exponent", "string", jsonparser.Number, "1e3", "1000", true},
		{"string from bad number", "string", jsonparser.Number, "1e999", "", false},
		{"string from bool", "string", jsonparser.Boolean, "true", "true", true},
		{"string from null", "string", jsonparser.Null, "null", "", true},
		{"string from object", "string", jsonparser.Object, `{"a":1}`, "", false},
		{"string from array", "string", jsonparser.Array, `[1,2]`, "", false},

		{"number from number", "number", jsonparser.Number, "12", "12", true},
		{"number from decimal", "number", jsonparser.Number, "1.50", "1.5", true},
		{"number from exponent", "number", jsonparser.Number, "1e3", "1000", true},
		{"number from bad number", "number", jsonparser.Number, "1e999", "", true},
		{"number from string", "number", jsonparser.String, "42.5", "42.5", true},
		{"number from padded string", "number", jsonparser.String, " 42 ", "42", true},
		{"number rejects text", "number", jsonparser.String, "abc", "", true},
		{"number from null", "number", jsonparser.Null, "null", "", true},
		{"number from bool", "number", jsonparser.Boolean, "true", "", true},
		{"number from object", "number", jsonparser.Object, `{"a":1}`, "", true},
		{"number from array", "number", jsonparser.Array, `[1]`, "", true},

		{"bool from bool", "bool", jsonparser.Boolean, "true", "true", true},
		{"bool from false", "bool", jsonparser.Boolean, "false", "false", true},
		{"bool from string", "bool", jsonparser.String, "TRUE", "true", true},
		{"bool rejects text", "bool", jsonparser.String, "nope", "", true},
		{"bool from null", "bool", jsonparser.Null, "null", "", true},
		{"bool from number", "bool", jsonparser.Number, "1", "", true},
		{"bool from object", "bool", jsonparser.Object, `{"a":1}`, "", true},
		{"bool from array", "bool", jsonparser.Array, `[1]`, "", true},

		{"unknown kind", "bogus", jsonparser.String, "x", "", false},
		{"timestamp kind is not a facet kind", "timestamp", jsonparser.String, "x", "", false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			col := &facetFastCol{name: "n", kind: c.kind}
			got, ok := s.renderFacetFast(col, facetFastVal{present: true, value: []byte(c.value), vt: c.vt})
			assert.Equal(t, c.ok, ok)
			assert.Equal(t, c.want, got)
		})
	}
}

func TestRenderEvalFastValues(t *testing.T) {
	s := &Set{}
	unixText := time.Unix(1765725870, 0).Format("2006-01-02 15:04:05")
	cases := []struct {
		name     string
		kind     string
		vt       jsonparser.ValueType
		value    string
		wantText string
		wantErr  string
		ok       bool
	}{
		{"string from string", "string", jsonparser.String, "hello", "hello", "", true},
		{"string from escaped string", "string", jsonparser.String, `a\"b`, `a"b`, "", true},
		{"string from invalid escape", "string", jsonparser.String, `bad\q`, "", "", false},
		{"string from integer", "string", jsonparser.Number, "12", "12", "", true},
		{"string from number", "string", jsonparser.Number, "1.50", "1.5", "", true},
		{"string from exponent", "string", jsonparser.Number, "1e3", "1000", "", true},
		{"string from bad number", "string", jsonparser.Number, "1e999", "", "", false},
		{"string from bool", "string", jsonparser.Boolean, "false", "false", "", true},
		{"string from null", "string", jsonparser.Null, "null", "", "", true},
		{"string from object", "string", jsonparser.Object, `{"a":1}`, "", "", false},
		{"string from array", "string", jsonparser.Array, `[1]`, "", "", false},

		{"number from number", "number", jsonparser.Number, "1.50", "1.5", "", true},
		{"number from bad number", "number", jsonparser.Number, "1e999", "", "", false},
		{"number from string", "number", jsonparser.String, " 42.5 ", "42.5", "", true},
		{"number rejects text", "number", jsonparser.String, "abc", "", `not a number: "abc"`, true},
		{"number from invalid escape", "number", jsonparser.String, `bad\q`, "", "", false},
		{"number from null", "number", jsonparser.Null, "null", "", "", true},
		{"number from bool", "number", jsonparser.Boolean, "true", "", "not a number: true", true},
		{"number from false", "number", jsonparser.Boolean, "false", "", "not a number: false", true},
		{"number from object", "number", jsonparser.Object, `{"a":1}`, "", "", false},
		{"number from array", "number", jsonparser.Array, `[1]`, "", "", false},

		{"bool from bool", "bool", jsonparser.Boolean, "true", "true", "", true},
		{"bool from false", "bool", jsonparser.Boolean, "false", "false", "", true},
		{"bool from string", "bool", jsonparser.String, "TRUE", "true", "", true},
		{"bool rejects text", "bool", jsonparser.String, "nope", "", `not a bool: "nope"`, true},
		{"bool from invalid escape", "bool", jsonparser.String, `bad\q`, "", "", false},
		{"bool from null", "bool", jsonparser.Null, "null", "", "", true},
		{"bool rejects number", "bool", jsonparser.Number, "1", "", "not a bool: 1", true},
		{"bool rejects decimal", "bool", jsonparser.Number, "1.50", "", "not a bool: 1.5", true},
		{"bool from bad number", "bool", jsonparser.Number, "1e999", "", "", false},
		{"bool from object", "bool", jsonparser.Object, `{"a":1}`, "", "", false},
		{"bool from array", "bool", jsonparser.Array, `[1]`, "", "", false},

		{"timestamp from string", "timestamp", jsonparser.String, "2026-12-11T20:42:05.311Z", "2026-12-11 20:42:05", "", true},
		{"timestamp rejects text", "timestamp", jsonparser.String, "nonsense", "", `unrecognised date "nonsense" (set the column's dateFormat to a Go layout, such as 2006-01-02T15:04:05.999-0700)`, true},
		{"timestamp from invalid escape", "timestamp", jsonparser.String, `bad\q`, "", "", false},
		{"timestamp from seconds", "timestamp", jsonparser.Number, "1765725870", unixText, "", true},
		{"timestamp from bad number", "timestamp", jsonparser.Number, "1e999", "", "", false},
		{"timestamp from null", "timestamp", jsonparser.Null, "null", "", "not a date: <nil>", true},
		{"timestamp from bool", "timestamp", jsonparser.Boolean, "true", "", "not a date: true", true},
		{"timestamp from object", "timestamp", jsonparser.Object, `{"a":1}`, "", "", false},
		{"timestamp from array", "timestamp", jsonparser.Array, `[1]`, "", "", false},

		{"unknown kind", "bogus", jsonparser.String, "x", "", "", false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			col := &evalFastCol{name: "n", kind: c.kind, extract: &extractSpec{kind: c.kind}}
			text, cellErr, ok := s.renderEvalFast(col, facetFastVal{present: true, value: []byte(c.value), vt: c.vt})
			assert.Equal(t, c.ok, ok)
			assert.Equal(t, c.wantText, text)
			assert.Equal(t, c.wantErr, cellErr)
		})
	}
}

func TestFastRenderInternsLongValues(t *testing.T) {
	s := &Set{}
	long := strings.Repeat("x", 40)

	got, ok := s.renderFacetFast(&facetFastCol{name: "n", kind: "string"},
		facetFastVal{present: true, value: []byte(long), vt: jsonparser.String})
	require.True(t, ok)
	assert.Equal(t, long, got)

	number := "123456789012345678901234567890123"
	f, err := strconv.ParseFloat(number, 64)
	require.NoError(t, err)
	want := strconv.FormatFloat(f, 'f', -1, 64)
	require.Greater(t, len(want), facetInternLen)

	got, ok = s.renderFacetFast(&facetFastCol{name: "n", kind: "number"},
		facetFastVal{present: true, value: []byte(number), vt: jsonparser.String})
	require.True(t, ok)
	assert.Equal(t, want, got)

	text, cellErr, ok := s.renderEvalFast(&evalFastCol{name: "n", kind: "number"},
		facetFastVal{present: true, value: []byte(number), vt: jsonparser.String})
	require.True(t, ok)
	assert.Empty(t, cellErr)
	assert.Equal(t, want, text)
}

func TestFacetSourcesSharedPathsAndFallbacks(t *testing.T) {
	line := `{"level":"info","msg":"hello"}`
	assert.Equal(t, line, string(facetData(models.Message{JsonContent: []byte(line)})))
	assert.Equal(t, line, string(facetData(models.Message{Content: line, IsJson: true})))
	assert.Nil(t, facetData(models.Message{Content: line}))
	assert.Nil(t, facetData(models.Message{IsJson: true}))

	set := compileLayout(t, `{"name":"t","columns":[
		{"id":"l","name":"Level","from":"level","type":"string","faceted":true},
		{"id":"m","name":"Msg","from":"msg","type":"string","faceted":true}]}`)
	facets, err := set.EvaluateFacets(models.Message{Content: line, IsJson: true})
	require.NoError(t, err)
	assert.Equal(t, []models.Facet{{Name: "Level", Value: "info"}, {Name: "Msg", Value: "hello"}}, facets)

	shared := compileLayout(t, `{"name":"t","columns":[
		{"id":"a","name":"Level","from":"level","type":"string","faceted":true},
		{"id":"b","name":"LevelAgain","from":"level","type":"string","faceted":true}]}`)
	facets, err = shared.EvaluateFacets(models.Message{Content: line, IsJson: true})
	require.NoError(t, err)
	assert.Equal(t, []models.Facet{
		{Name: "Level", Value: "info"},
		{Name: "LevelAgain", Value: "info"},
	}, facets)
	assert.Len(t, shared.facetFastPaths, 1, "the shared path is looked up once")

	fallback := compileLayout(t, `{"name":"t","columns":[
		{"id":"l","name":"Level","from":"level","type":"string","faceted":true}]}`)
	for _, c := range []struct {
		line string
		want string
	}{
		{`{"level":{"a":1}}`, "map[a:1]"},
		{`{"level":[1,2]}`, "[1 2]"},
	} {
		facets, err = fallback.EvaluateFacets(models.Message{Content: c.line, IsJson: true})
		require.NoError(t, err)
		require.Len(t, facets, 1, c.line)
		assert.Equal(t, c.want, facets[0].Value, c.line)
	}

	for _, malformed := range []string{`{"level":`, `{"level":}`, `{"level":"bad\q"}`} {
		facets, err = fallback.EvaluateFacets(models.Message{Content: malformed, IsJson: true})
		require.NoError(t, err)
		assert.Nil(t, facets, malformed)
	}
}

func TestIsNumericSegment(t *testing.T) {
	assert.True(t, isNumericSegment("0"))
	assert.True(t, isNumericSegment("12"))
	assert.False(t, isNumericSegment(""))
	assert.False(t, isNumericSegment("1a"))
	assert.False(t, isNumericSegment("a1"))
	assert.False(t, isNumericSegment(" 1"))
}

func TestEvaluateFastMalformedFallsBackToDecoded(t *testing.T) {
	set := compileLayout(t, `{"name":"t","columns":[
		{"id":"x","name":"X","from":"x","type":"string","faceted":true},
		{"id":"n","name":"N","from":"n","type":"number"}]}`)

	for _, line := range []string{
		`{"x":`,
		`{"x":}`,
		`{"x":"bad\q"}`,
		`{"x":1e999,"n":1e999}`,
		`{"x":true,"n":1.50}`,
		`{"x":[1],"n":true}`,
		`{"x":null,"n":null}`,
		`{"n":"not a number"}`,
	} {
		t.Run(line, func(t *testing.T) {
			msg := models.Message{Content: line, IsJson: true}
			cells, err := set.Evaluate(msg)
			require.NoError(t, err)
			assert.Equal(t, evaluateDecoded(t, set, msg), cells)

			_, err = set.EvaluateFacets(msg)
			require.NoError(t, err)
		})
	}
}

func TestDecodeJSONHelper(t *testing.T) {
	parsed, err := decodeJSON([]byte(`{"a":1}`))
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"a": float64(1)}, parsed)

	_, err = decodeJSON([]byte(`{`))
	assert.Error(t, err)
}

func TestDeclarativeDefaultsAndCompileEdgeCases(t *testing.T) {
	// A column without a type defaults to string.
	set := compileLayout(t, `{"name":"t","columns":[{"id":"x","name":"X","from":"x"}]}`)
	assert.True(t, set.evalFastOK)
	cells, err := set.Evaluate(models.Message{Content: `{"x":"value"}`, IsJson: true})
	require.NoError(t, err)
	assert.Equal(t, "value", cells["x"].Text)

	// Without a parser, ParseLine returns nothing (nil sets included).
	out, ts := set.ParseLine("a line")
	assert.Nil(t, out)
	assert.Zero(t, ts)
	var missing *Set
	out, ts = missing.ParseLine("a line")
	assert.Nil(t, out)
	assert.Zero(t, ts)

	// A handler that does not evaluate to a function turns into an error cell
	// at call time instead of failing the whole layout.
	notAFunction := compileLayout(t, string(layoutWith(column("c", "C", "42", false))))
	cells, err = notAFunction.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)
	assert.NotEmpty(t, cells["c"].Error)

	assert.False(t, sameJSON([]byte(`{"a":1}`), []byte(`{`)))
}
