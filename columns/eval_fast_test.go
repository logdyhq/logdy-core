package columns

import (
	"testing"

	"github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// evaluateDecoded runs the general path regardless of the byte pass: the
// reference the fast path must equal exactly.
func evaluateDecoded(t *testing.T, set *Set, msg models.Message) map[string]Cell {
	t.Helper()
	set.mu.Lock()
	defer set.mu.Unlock()
	saved := set.evalFastOK
	set.evalFastOK = false
	cells, err := set.evaluateLocked(msg)
	set.evalFastOK = saved
	require.NoError(t, err)
	return cells
}

// The read-side column rendering, locked case by case: the byte pass must
// produce the same cells (texts, error strings, facets) as the decoded path.
func TestEvaluateFastMatchesTheDecodedPath(t *testing.T) {
	trader := layoutTrader

	typed := `{"name":"t","columns":[
		{"id":"n","name":"Number","from":"n","type":"number"},
		{"id":"s","name":"AsNumber","from":"s","type":"number","faceted":true},
		{"id":"b","name":"Bool","from":"b","type":"bool","faceted":true},
		{"id":"bs","name":"AsBool","from":"bs","type":"bool"},
		{"id":"when","name":"When","from":"when","type":"timestamp"},
		{"id":"whenFmt","name":"WhenFmt","from":"when","type":"timestamp","dateFormat":"02/01/2006 15:04:05"}]}`

	nested := `{"name":"t","columns":[
		{"id":"op","name":"Op","from":"context.operationName","type":"string","faceted":true},
		{"id":"d","name":"Duration","from":"context.duration","type":"number"},
		{"id":"idx","name":"Item","from":"items.1.id","type":"string"}]}`

	lines := map[string][]string{
		"trader": {
			`{"level":"debug","msg":"hello","ts":"2026-12-14T10:04:30.123Z"}`,
			`{"level":"info","msg":"a \"quoted\" line\nwith newline","ts":"2026-12-14 10:04:30"}`,
			`{"level":"warn","ts":1765725870123}`,
			`{"level":"","msg":"","ts":""}`,
			`{"level":null,"msg":null,"ts":null}`,
			`{"level":10000000000000001,"msg":"x"}`,
			`{"level":1.50,"msg":"x","ts":"nonsense"}`,
			`{"level":true,"msg":["a", "b"],"ts":"2026-12-14"}`,
			`{"level":{"nested":true},"msg":"x"}`,
			`{"level":1e3,"msg":"x","ts":1765725870}`,
			`{"level":"debug"}`,
		},
		"typed": {
			`{"n":12,"s":"42.5","b":true,"bs":"TRUE","when":"2026-12-14T10:04:30.123Z"}`,
			`{"n":1.50,"s":"abc","b":false,"bs":"nope","when":"nonsense"}`,
			`{"n":"7","s":3,"b":"1","bs":1,"when":1765725870}`,
			`{"n":null,"s":null,"b":null,"bs":null,"when":null}`,
			`{"n":true,"s":true,"b":3,"bs":"maybe","when":true}`,
			`{"n":{"a":1},"s":[1,2],"b":[1],"bs":{"a":1},"when":{"a":1}}`,
			`{"when":"11/12/2026 20:42:05"}`,
		},
		"nested": {
			`{"context":{"operationName":"insertMany","duration":3},"items":[{"id":"a"},{"id":"b"}]}`,
			`{"context":{"operationName":null},"items":[{"id":"a"}]}`,
			`{"context":[]}`,
		},
	}

	bench := compileLayout(t, trader)
	typedSet := compileLayout(t, typed)
	nestedSet := compileLayout(t, nested)

	for name, set := range map[string]*Set{"trader": bench, "typed": typedSet, "nested": nestedSet} {
		for _, line := range lines[name] {
			t.Run(name+"/"+line, func(t *testing.T) {
				msg := models.Message{Content: line, JsonContent: []byte(line), IsJson: true}
				fast, err := set.Evaluate(msg)
				require.NoError(t, err)
				slow := evaluateDecoded(t, set, msg)
				assert.Equal(t, slow, fast)
			})
		}
	}
}

// A layout with a JavaScript column keeps the goja path (no byte pass).
func TestEvaluateFastSkipsSetsWithJavaScript(t *testing.T) {
	set := compileLayout(t, `{"name":"t","columns":[
		{"id":"level","name":"Level","from":"level","type":"string"},
		{"id":"raw","name":"raw","handlerTsCode":"(line: Message): CellHandler => ({ text: line.content })"}]}`)
	assert.False(t, set.evalFastOK)
}

func TestEvaluateFastAppliesToDeclarativeSets(t *testing.T) {
	set := compileLayout(t, layoutTrader)
	assert.True(t, set.evalFastOK)
}
