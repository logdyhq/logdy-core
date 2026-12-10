package columns

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func layoutWith(columns ...map[string]any) []byte {
	body, _ := json.Marshal(map[string]any{
		"name":    "test layout",
		"columns": columns,
	})

	return body
}

func column(id, name, code string, faceted bool) map[string]any {
	return map[string]any{
		"id":            id,
		"name":          name,
		"handlerTsCode": code,
		"faceted":       faceted,
	}
}

func jsonMessage(line string) models.Message {
	return models.Message{
		Id:          "msg-1",
		Seq:         7,
		Mtype:       models.MessageTypeStdout,
		Content:     line,
		JsonContent: json.RawMessage(line),
		IsJson:      true,
		Ts:          1700000000000,
		Origin:      &models.MessageOrigin{File: "/var/log/app.log"},
	}
}

func TestCompileRunsTypeScriptHandler(t *testing.T) {
	set, err := Compile(layoutWith(column("level", "Level",
		`(line: Message): CellHandler => ({ text: line.json_content.level.toUpperCase() })`, false)))
	require.NoError(t, err)
	require.NotNil(t, set)

	cells, err := set.Evaluate(jsonMessage(`{"level":"warn"}`))
	require.NoError(t, err)

	assert.Equal(t, "WARN", cells["level"].Text)
}

func TestLineObjectExposesTheMessageShape(t *testing.T) {
	code := `(line: Message): CellHandler => ({
		text: [line.content, line.json_content.n, line.ts, line.log_type, line.origin.file, line.seq].join("|")
	})`

	set, err := Compile(layoutWith(column("all", "All", code, false)))
	require.NoError(t, err)

	msg := jsonMessage(`{"n":42}`)
	cells, err := set.Evaluate(msg)
	require.NoError(t, err)

	assert.Equal(t,
		fmt.Sprintf(`{"n":42}|42|1700000000000|1|/var/log/app.log|7`),
		cells["all"].Text)
}

func TestNonStringTextIsStringified(t *testing.T) {
	set, err := Compile(layoutWith(column("obj", "Obj", `(line: Message): CellHandler => ({ text: { a: 1 } })`, false)))
	require.NoError(t, err)

	cells, err := set.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)

	assert.JSONEq(t, `{"a":1}`, cells["obj"].Text)
}

func TestThrowingHandlerBecomesAnErrorCell(t *testing.T) {
	set, err := Compile(layoutWith(column("boom", "Boom", `(line: Message): CellHandler => { throw new Error("nope") }`, false)))
	require.NoError(t, err)

	cells, err := set.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)

	assert.Contains(t, cells["boom"].Error, "nope")
}

func TestFacetedColumnAddsAFacet(t *testing.T) {
	set, err := Compile(layoutWith(column("level", "Level",
		`(line: Message): CellHandler => ({ text: line.json_content.level })`, true)))
	require.NoError(t, err)

	cells, err := set.Evaluate(jsonMessage(`{"level":"error"}`))
	require.NoError(t, err)

	require.Len(t, cells["level"].Facets, 1)
	assert.Equal(t, Facet{Name: "Level", Value: "error"}, cells["level"].Facets[0])
}

func TestRunawayHandlerTimesOut(t *testing.T) {
	set, err := Compile(layoutWith(column("spin", "Spin", `(line: Message): CellHandler => { while (true) {} }`, false)))
	require.NoError(t, err)
	set.SetTimeout(50 * time.Millisecond)

	start := time.Now()
	cells, err := set.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)

	assert.Less(t, time.Since(start), time.Second, "the handler should have been interrupted")
	assert.NotEmpty(t, cells["spin"].Error)
}

func TestLayoutWithoutHandlersYieldsNoSet(t *testing.T) {
	set, err := Compile(layoutWith(map[string]any{"id": "raw", "name": "Raw"}))
	require.NoError(t, err)
	assert.Nil(t, set, "columns without handlers should not spin up a runtime")
}

func TestInvalidTypeScriptFailsToCompile(t *testing.T) {
	_, err := Compile(layoutWith(column("bad", "Bad", `(line: Message) => {`, false)))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Bad")
}

func TestMultipleColumnsKeepLayoutOrder(t *testing.T) {
	set, err := Compile(layoutWith(
		column("a", "A", `(line: Message): CellHandler => ({ text: "first" })`, false),
		column("b", "B", `(line: Message): CellHandler => ({ text: "second" })`, false),
	))
	require.NoError(t, err)

	assert.Equal(t, []Column{{ID: "a", Name: "A"}, {ID: "b", Name: "B"}}, set.Columns())

	cells, err := set.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, "first", cells["a"].Text)
	assert.Equal(t, "second", cells["b"].Text)
}

func TestEvaluateManyKeepsInputOrder(t *testing.T) {
	set, err := Compile(layoutWith(column("n", "N", `(line: Message): CellHandler => ({ text: String(line.json_content.n) })`, false)))
	require.NoError(t, err)

	msgs := []models.Message{
		jsonMessage(`{"n":1}`),
		jsonMessage(`{"n":2}`),
		jsonMessage(`{"n":3}`),
	}

	rendered, err := set.EvaluateMany(msgs)
	require.NoError(t, err)
	require.Len(t, rendered, 3)

	for i, want := range []string{"1", "2", "3"} {
		assert.Equal(t, want, rendered[i]["n"].Text)
	}
}

func TestLoaderReadsAndReloadsTheLayout(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, DEFAULT_CONFIG_FILE)

	write := func(code string) {
		body := layoutWith(column("c", "C", code, false))
		require.NoError(t, os.WriteFile(path, body, 0o644))
	}

	write(`(line: Message): CellHandler => ({ text: "one" })`)

	loader := NewLoader(path)
	set := loader.Current()
	require.NotNil(t, set)

	cells, err := set.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, "one", cells["c"].Text)

	// A different handler (and a different file size, so the change is seen even
	// on filesystems with coarse timestamps) must be picked up.
	write(`(line: Message): CellHandler => ({ text: "one and two" })`)

	set = loader.Current()
	require.NotNil(t, set)

	cells, err = set.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, "one and two", cells["c"].Text)
}

func TestLoaderWithoutFileReturnsNil(t *testing.T) {
	loader := NewLoader(filepath.Join(t.TempDir(), "missing.json"))
	assert.Nil(t, loader.Current())
}

func TestLoaderKeepsLastGoodSetOnBrokenEdit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, DEFAULT_CONFIG_FILE)

	require.NoError(t, os.WriteFile(path, layoutWith(
		column("c", "C", `(line: Message): CellHandler => ({ text: "ok" })`, false)), 0o644))

	loader := NewLoader(path)
	require.NotNil(t, loader.Current())

	require.NoError(t, os.WriteFile(path, []byte(`{"columns": [`), 0o644))

	set := loader.Current()
	require.NotNil(t, set, "a broken file should not disable already compiled columns")
	assert.Error(t, loader.LastError())

	cells, err := set.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, "ok", cells["c"].Text)
}

func TestCellJSONShapeMatchesTheUI(t *testing.T) {
	set, err := Compile(layoutWith(column("c", "C",
		`(line: Message): CellHandler => ({ text: "x", isJson: true, style: { color: "red" }, allowHtmlInText: true })`, false)))
	require.NoError(t, err)

	cells, err := set.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)

	encoded, err := json.Marshal(cells["c"])
	require.NoError(t, err)

	assert.Contains(t, string(encoded), `"isJson":true`)
	assert.Contains(t, string(encoded), `"style":{"color":"red"}`)
	assert.Contains(t, string(encoded), `"allowHtmlInText":true`)
	assert.False(t, strings.Contains(string(encoded), `"error"`))
}

func BenchmarkEvaluateMany(b *testing.B) {
	set, err := Compile(layoutWith(column("level", "Level",
		`(line: Message): CellHandler => ({ text: line.json_content.level.toUpperCase() })`, false)))
	if err != nil {
		b.Fatal(err)
	}

	msgs := make([]models.Message, 50)
	for i := range msgs {
		msgs[i] = jsonMessage(`{"level":"warn","n":1,"msg":"request finished"}`)
	}

	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		if _, err := set.EvaluateMany(msgs); err != nil {
			b.Fatal(err)
		}
	}
}

func layoutWithMiddlewares(middlewares ...map[string]any) []byte {
	body, _ := json.Marshal(map[string]any{
		"name":     "test layout",
		"columns":  []map[string]any{},
		"settings": map[string]any{"middlewares": middlewares},
	})

	return body
}

func middlewareSpec(id, name, code string) map[string]any {
	return map[string]any{"id": id, "name": name, "handlerTsCode": code}
}

func TestMiddlewareTransformsContent(t *testing.T) {
	set, err := Compile(layoutWithMiddlewares(middlewareSpec("up", "Upper",
		`(line: Message): Message => { line.content = line.content.toUpperCase(); return line }`)))
	require.NoError(t, err)
	require.True(t, set.HasMiddlewares())

	out, keep, err := set.Apply(jsonMessage(`{"level":"warn"}`))
	require.NoError(t, err)
	require.True(t, keep)

	assert.Equal(t, `{"LEVEL":"WARN"}`, out.Content)
}

func TestMiddlewareCanDropTheLine(t *testing.T) {
	set, err := Compile(layoutWithMiddlewares(middlewareSpec("drop", "Drop",
		`(line: Message): Message | void => { return }`)))
	require.NoError(t, err)

	_, keep, err := set.Apply(jsonMessage(`{}`))
	require.NoError(t, err)
	assert.False(t, keep)
}

func TestMiddlewareCanBuildJSONContent(t *testing.T) {
	set, err := Compile(layoutWithMiddlewares(middlewareSpec("parse", "Parse",
		`(line: Message): Message => {
			line.is_json = true
			line.json_content = { level: "info", n: 1 }
			return line
		}`)))
	require.NoError(t, err)

	out, keep, err := set.Apply(models.Message{Content: "plain text line"})
	require.NoError(t, err)
	require.True(t, keep)

	assert.True(t, out.IsJson)
	assert.JSONEq(t, `{"level":"info","n":1}`, string(out.JsonContent))
}

func TestMiddlewareKeepsOriginalJSONBytesWhenItDoesNotTouchThem(t *testing.T) {
	original := `{"b": 2, "a": 1}`
	set, err := Compile(layoutWithMiddlewares(middlewareSpec("trim", "Trim",
		`(line: Message): Message => { line.content = line.content.trim(); return line }`)))
	require.NoError(t, err)

	out, keep, err := set.Apply(jsonMessage(original))
	require.NoError(t, err)
	require.True(t, keep)

	assert.Equal(t, original, string(out.JsonContent), "key order and spacing must survive")
}

func TestMiddlewareThatThrowsLeavesTheMessageAlone(t *testing.T) {
	set, err := Compile(layoutWithMiddlewares(middlewareSpec("boom", "Boom",
		`(line: Message): Message => { throw new Error("nope") }`)))
	require.NoError(t, err)

	msg := jsonMessage(`{"level":"warn"}`)
	out, keep, err := set.Apply(msg)
	require.NoError(t, err)
	assert.True(t, keep)
	assert.Equal(t, msg.Content, out.Content)
}

func TestLineObjectExposesTheContainerOrigin(t *testing.T) {
	code := `(line: Message): CellHandler => ({ text: [line.origin.container, line.origin.container_id].join("/") })`

	set, err := Compile(layoutWith(column("from", "From", code, false)))
	require.NoError(t, err)

	msg := jsonMessage(`{"n":1}`)
	msg.Origin = &models.MessageOrigin{Container: "api", ContainerId: "3f5c1a"}

	cells, err := set.Evaluate(msg)
	require.NoError(t, err)

	assert.Equal(t, "api/3f5c1a", cells["from"].Text)
}
