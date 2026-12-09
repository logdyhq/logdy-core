package columns

import (
	"fmt"
	"testing"

	"github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompileReportsMiddlewareErrors(t *testing.T) {
	_, err := Compile(layoutWithMiddlewares(middlewareSpec("bad", "Bad", `(line: Message) => {`)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Bad")
}

func TestApplyRejectsBrokenJSON(t *testing.T) {
	set, err := Compile(layoutWithMiddlewares(middlewareSpec("m", "M",
		`(line: Message): Message => { return line }`)))
	require.NoError(t, err)

	msg := models.Message{Seq: 3, Content: "{broken", JsonContent: []byte("{broken")}

	out, keep, err := set.Apply(msg)
	require.Error(t, err)
	assert.True(t, keep)
	assert.Equal(t, msg.Content, out.Content)
}

func TestEvaluateManyRejectsBrokenJSON(t *testing.T) {
	set, err := Compile(layoutWith(column("c", "C", `(line: Message): CellHandler => ({ text: "x" })`, false)))
	require.NoError(t, err)

	_, err = set.EvaluateMany([]models.Message{{Seq: 1, JsonContent: []byte("{broken")}})
	require.Error(t, err)
}

func TestParseCellDropsUnmarshalableStyle(t *testing.T) {
	rt, fn := buildRuntime(t, `(line) => ({ text: "x", style: () => 1 })`)
	value, err := fn(gojaUndefined(rt))
	require.NoError(t, err)

	cell := parseCell(value)
	assert.Equal(t, "x", cell.Text)
	assert.Nil(t, cell.Style, "an unmarshalable style is dropped rather than failing the cell")
}

func TestParseCellDropsUnmarshalableFacets(t *testing.T) {
	rt, fn := buildRuntime(t, `(line) => ({ text: "x", facets: () => 1 })`)
	value, err := fn(gojaUndefined(rt))
	require.NoError(t, err)

	cell := parseCell(value)
	assert.Equal(t, "x", cell.Text)
	assert.Nil(t, cell.Facets)
}

func TestMiddlewareSeesTheRecordShape(t *testing.T) {
	set, err := Compile(layoutWithMiddlewares(middlewareSpec("m", "M", `
		(line: Message): Message => {
			line.content = line.content + "|" + line.seq + "|" + String(line.ts)
			return line
		}`)))
	require.NoError(t, err)

	out, keep, err := set.Apply(jsonMessage(`{"a":1}`))
	require.NoError(t, err)
	require.True(t, keep)

	assert.Contains(t, out.Content, "|7|1700000000000")
}

func TestMiddlewareThatReturnsAValueKeepsTheLine(t *testing.T) {
	set, err := Compile(layoutWithMiddlewares(middlewareSpec("m", "M",
		`(line: Message): Message => { return line }`)))
	require.NoError(t, err)

	out, keep, err := set.Apply(jsonMessage(`{"a":1}`))
	require.NoError(t, err)
	require.True(t, keep)

	assert.JSONEq(t, `{"a":1}`, string(out.JsonContent))
}

func TestMultipleMiddlewaresRunInOrder(t *testing.T) {
	set, err := Compile(layoutWithMiddlewares(
		middlewareSpec("a", "A", `(line: Message): Message => { line.content = line.content + "-a"; return line }`),
		middlewareSpec("b", "B", `(line: Message): Message => { line.content = line.content + "-b"; return line }`),
	))
	require.NoError(t, err)

	out, keep, err := set.Apply(models.Message{Content: "start"})
	require.NoError(t, err)
	require.True(t, keep)

	assert.Equal(t, "start-a-b", out.Content)
}

func TestColumnAndMiddlewareTogether(t *testing.T) {
	body := fmt.Sprintf(`{"name":"both","columns":[{"id":"c","name":"C","handlerTsCode":%q}],
		"settings":{"middlewares":[{"id":"m","name":"M","handlerTsCode":%q}]}}`,
		`(line: Message): CellHandler => ({ text: "seen: " + line.content })`,
		`(line: Message): Message => { line.content = "mw"; return line }`)

	set, err := Compile([]byte(body))
	require.NoError(t, err)
	require.True(t, set.HasMiddlewares())

	out, keep, err := set.Apply(models.Message{Content: "original"})
	require.NoError(t, err)
	require.True(t, keep)

	cells, err := set.Evaluate(out)
	require.NoError(t, err)
	assert.Equal(t, "seen: mw", cells["c"].Text)
}

func TestCompileEmptyAndInvalidLayouts(t *testing.T) {
	set, err := Compile(nil)
	require.NoError(t, err)
	assert.Nil(t, set)

	set, err = Compile([]byte("   "))
	require.NoError(t, err)
	assert.Nil(t, set)

	set, err = Compile([]byte(`{"columns":[]}`))
	require.NoError(t, err)
	assert.Nil(t, set)

	_, err = Compile([]byte(`{"columns":`))
	assert.Error(t, err)
}

func TestParseCellHandlesEmptyValues(t *testing.T) {
	assert.Empty(t, parseCell(nil))
	assert.Empty(t, parseCell(gojaNull()))
	assert.Empty(t, parseCell(gojaUndefinedValue()))
}

func TestCompileHelperRejectsInvalidJavaScript(t *testing.T) {
	_, err := compileHandler(gojaRuntime(), "(")
	assert.Error(t, err)

	_, err = compileMiddleware(gojaRuntime(), "(")
	assert.Error(t, err)
}

func TestMiddlewareReturningANonObjectKeepsTheLine(t *testing.T) {
	set, err := Compile(layoutWithMiddlewares(middlewareSpec("m", "M",
		`(line: Message): Message => "not a line"`)))
	require.NoError(t, err)

	msg := models.Message{Content: "original", Ts: 5}
	out, keep, err := set.Apply(msg)
	require.NoError(t, err)
	require.True(t, keep)
	assert.Equal(t, "original", out.Content)
	assert.Equal(t, int64(5), out.Ts)
}

func TestParseCellStringifiesNumericText(t *testing.T) {
	rt, fn := buildRuntime(t, `(line) => ({ text: 42 })`)
	value, err := fn(gojaUndefined(rt))
	require.NoError(t, err)

	cell := parseCell(value)
	assert.Equal(t, "42", cell.Text)
}

func TestCompileFallsBackBetweenIdsAndNames(t *testing.T) {
	body := []byte(`{"name":"fallbacks","columns":[
		{"name":"NoId","handlerTsCode":"(line: Message): CellHandler => ({ text: \"by name\" })"},
		{"id":"with-id","handlerTsCode":"(line: Message): CellHandler => ({ text: \"by id\" })"}
	],"settings":{"middlewares":[{"handlerTsCode":"(line: Message): Message => { return line }"}]}}`)

	set, err := Compile(body)
	require.NoError(t, err)

	columns := set.Columns()
	require.Len(t, columns, 2)
	assert.Equal(t, "NoId", columns[0].ID, "a column without an id falls back to its name")
	assert.Equal(t, "with-id", columns[1].ID)
	assert.True(t, set.HasMiddlewares())
}
