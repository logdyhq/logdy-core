package columns

import (
	"strconv"
	"testing"

	"github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompileRejectsMalformedLayoutCode(t *testing.T) {
	cases := []struct {
		name   string
		layout []byte
		want   string
	}{
		{"parser that does not parse", []byte(`{"name":"p","parser":{"tsCode":"((("},"columns":[]}`), "parser"},
		{"parser that is not a function", []byte(`{"name":"p","parser":{"tsCode":"123"},"columns":[]}`), "must be a function"},
		{"column handler that does not parse", layoutWith(column("a", "A", "(((", false)), "column \"A\""},
		{"middleware that does not parse", layoutWithMiddlewares(map[string]any{"id": "m", "name": "M", "handlerTsCode": "((("}), "middleware \"M\""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Compile(tc.layout)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func layoutWithParser(code string) []byte {
	return []byte(`{"name":"p","parser":{"tsCode":` + strconv.Quote(code) + `},"columns":[{"id":"raw","name":"raw","handlerTsCode":"(line) => ({ text: line.content })"}]}`)
}

func TestParseLineHandlesOddParserResults(t *testing.T) {
	for name, code := range map[string]string{
		"undefined": "() => undefined",
		"null":      "() => null",
		"primitive": "() => 42",
		"empty":     "() => ({})",
	} {
		t.Run(name, func(t *testing.T) {
			set, err := Compile(layoutWithParser(code))
			require.NoError(t, err)
			require.True(t, set.HasParser())
			payload, ts := set.ParseLine("line")
			assert.Nil(t, payload)
			assert.Equal(t, int64(0), ts)
		})
	}
}

func TestApplyKeepsTheLineWhenAMiddlewareThrows(t *testing.T) {
	set, err := Compile(layoutWithMiddlewares(map[string]any{
		"id": "m", "name": "boom", "handlerTsCode": "(line: Message): Message => { throw new Error('nope') }",
	}))
	require.NoError(t, err)
	require.True(t, set.HasMiddlewares())

	// the wrapper catches a throw and hands the line back unchanged, like the
	// browser does: one bad middleware must not stop the ingest
	msg, keep, err := set.Apply(models.Message{Content: "x"})
	require.NoError(t, err)
	assert.True(t, keep)
	assert.Equal(t, "x", msg.Content)
}

func TestApplyMiddlewareThatDropsTheLineAndOddReturns(t *testing.T) {
	drop, err := Compile(layoutWithMiddlewares(map[string]any{"id": "m", "handlerTsCode": "(line: Message): undefined => undefined"}))
	require.NoError(t, err)
	_, keep, err := drop.Apply(models.Message{Content: "x"})
	require.NoError(t, err)
	assert.False(t, keep, "a middleware returning undefined drops the line")

	odd, err := Compile(layoutWithMiddlewares(map[string]any{"id": "m", "handlerTsCode": "(line: Message): any => [1, 2, 3]"}))
	require.NoError(t, err)
	msg, keep, err := odd.Apply(models.Message{Content: "x"})
	require.NoError(t, err)
	assert.True(t, keep)
	assert.Equal(t, "x", msg.Content, "a non-object return leaves the message alone")
}

func TestFacetedHandlerThatThrowsIsSkipped(t *testing.T) {
	set, err := Compile(layoutWith(column("a", "A", `(line: Message): CellHandler => { throw new Error("nope") }`, true)))
	require.NoError(t, err)
	require.True(t, set.HasFaceted())

	facets, err := set.EvaluateFacets(jsonMessage(`{"level":"warn"}`))
	require.NoError(t, err)
	assert.Empty(t, facets)
}
