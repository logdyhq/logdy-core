package columns

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfigFileIn(t *testing.T) {
	assert.Equal(t, filepath.Join("/tmp/x", DEFAULT_CONFIG_FILE), ConfigFileIn("/tmp/x"))
}

func TestLoaderPath(t *testing.T) {
	var missing *Loader
	assert.Empty(t, missing.Path())
	assert.Empty(t, missing.Current())
	assert.NoError(t, missing.LastError())

	loader := NewLoader("/tmp/custom.json")
	assert.Equal(t, "/tmp/custom.json", loader.Path())
}

func TestNewLoaderFindsTheLocalFile(t *testing.T) {
	dir := t.TempDir()
	previous, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(previous) })

	require.NoError(t, os.WriteFile(DEFAULT_CONFIG_FILE, layoutWith(
		column("c", "C", `(line: Message): CellHandler => ({ text: "local" })`, false)), 0o644))

	loader := NewLoader("")
	assert.Equal(t, DEFAULT_CONFIG_FILE, loader.Path())

	set := loader.Current()
	require.NotNil(t, set)

	cells, err := set.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, "local", cells["c"].Text)
}

func TestLoaderWithoutTheLocalFile(t *testing.T) {
	dir := t.TempDir()
	previous, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(previous) })

	loader := NewLoader("")
	// the default path is watched even before the file exists: the UI's first
	// save creates it and must not need a restart
	assert.Equal(t, DEFAULT_CONFIG_FILE, loader.Path())
	assert.Nil(t, loader.Current(), "no file yet: no layout, the built-in fallback stands in")
}

func TestLoaderDropsTheSetWhenTheFileDisappears(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, DEFAULT_CONFIG_FILE)
	require.NoError(t, os.WriteFile(path, layoutWith(
		column("c", "C", `(line: Message): CellHandler => ({ text: "x" })`, false)), 0o644))

	loader := NewLoader(path)
	require.NotNil(t, loader.Current())

	require.NoError(t, os.Remove(path))

	assert.Nil(t, loader.Current())
	assert.Error(t, loader.LastError())
}

func TestSetTimeout(t *testing.T) {
	var missing *Set
	missing.SetTimeout(time.Second) // must not panic

	set, err := Compile(layoutWith(column("c", "C", `(line: Message): CellHandler => ({ text: "x" })`, false)))
	require.NoError(t, err)

	set.SetTimeout(0)
	set.SetTimeout(-5)

	before := set.timeout
	set.SetTimeout(25 * time.Millisecond)
	assert.NotEqual(t, before, set.timeout)
}

func TestNilSetIsSafe(t *testing.T) {
	var set *Set

	assert.Nil(t, set.Columns())
	assert.False(t, set.HasMiddlewares())

	cells, err := set.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)
	assert.Nil(t, cells)

	many, err := set.EvaluateMany([]models.Message{jsonMessage(`{}`)})
	require.NoError(t, err)
	assert.Nil(t, many)

	msg := jsonMessage(`{}`)
	out, keep, err := set.Apply(msg)
	require.NoError(t, err)
	assert.True(t, keep)
	assert.Equal(t, msg.Content, out.Content)
}

func TestMiddlewareCanRewriteEveryField(t *testing.T) {
	set, err := Compile(layoutWithMiddlewares(middlewareSpec("all", "All", `
		(line: Message): Message => {
			line.content = "rewritten"
			line.ts = 42
			line.log_type = 2
			line.is_json = false
			line.origin = { file: "/tmp/a.log", port: "9000", api_source: "api" }
			return line
		}`)))
	require.NoError(t, err)

	out, keep, err := set.Apply(jsonMessage(`{"a":1}`))
	require.NoError(t, err)
	require.True(t, keep)

	assert.Equal(t, "rewritten", out.Content)
	assert.Equal(t, int64(42), out.Ts)
	assert.Equal(t, models.MessageTypeStderr, out.Mtype)
	assert.False(t, out.IsJson)
	require.NotNil(t, out.Origin)
	assert.Equal(t, "/tmp/a.log", out.Origin.File)
	assert.Equal(t, "9000", out.Origin.Port)
	assert.Equal(t, "api", out.Origin.ApiSource)
}

func TestMiddlewareCanReplaceJSONContent(t *testing.T) {
	set, err := Compile(layoutWithMiddlewares(middlewareSpec("json", "JSON", `
		(line: Message): Message => {
			line.json_content = { replaced: true }
			return line
		}`)))
	require.NoError(t, err)

	out, keep, err := set.Apply(jsonMessage(`{"original":true}`))
	require.NoError(t, err)
	require.True(t, keep)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal(out.JsonContent, &parsed))
	assert.Equal(t, true, parsed["replaced"])
}

func TestParseCellHandlesOddResults(t *testing.T) {
	rt, fn := buildRuntime(t, `(line) => "plain string"`)
	value, err := fn(gojaUndefined(rt))
	require.NoError(t, err)
	assert.Equal(t, "plain string", parseCell(value).Text)

	value2, err := fn(gojaUndefined(rt))
	require.NoError(t, err)
	assert.NotNil(t, value2)
}

func TestStringValue(t *testing.T) {
	assert.Equal(t, "x", stringValue("x"))
	assert.Equal(t, "", stringValue(42))
	assert.Equal(t, "", stringValue(nil))
}

func TestParseCellFallsBackToTextForNonObjectResults(t *testing.T) {
	rt, fn := buildRuntime(t, `(line) => ["a", "b"]`)
	value, err := fn(gojaUndefined(rt))
	require.NoError(t, err)

	cell := parseCell(value)
	assert.Equal(t, "a,b", cell.Text)
}

func TestSameJSON(t *testing.T) {
	assert.True(t, sameJSON([]byte(`{"a":1}`), []byte(`{ "a" : 1 }`)))
	assert.False(t, sameJSON([]byte(`{"a":1}`), []byte(`{"a":2}`)))
	assert.True(t, sameJSON(nil, nil))
	assert.False(t, sameJSON([]byte(`{"a":1}`), nil))
	assert.False(t, sameJSON([]byte(`not json`), []byte(`{"a":1}`)))
}

func TestNumberValue(t *testing.T) {
	value, ok := numberValue(int(3))
	assert.True(t, ok)
	assert.Equal(t, int64(3), value)

	value, ok = numberValue(float64(4.9))
	assert.True(t, ok)
	assert.Equal(t, int64(4), value)

	value, ok = numberValue(json.Number("5"))
	assert.True(t, ok)
	assert.Equal(t, int64(5), value)

	_, ok = numberValue(json.Number("nope"))
	assert.False(t, ok)

	_, ok = numberValue("nope")
	assert.False(t, ok)
}

func TestLoaderServesABuiltInLayoutWhenThereIsNoFile(t *testing.T) {
	dir := t.TempDir()
	previous, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(previous) })

	loader := NewLoader("")
	assert.Nil(t, loader.Current(), "without a fallback there is nothing to render")

	loader.SetFallback(layoutWith(column("built-in", "Built in", `(line: Message): CellHandler => ({ text: "default" })`, true)))

	set := loader.Current()
	require.NotNil(t, set)

	cells, err := set.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, "default", cells["built-in"].Text)
	assert.True(t, set.HasFaceted(), "the built-in layout brings its facets with it")
}

func TestLoaderPrefersTheFileOverTheBuiltInLayout(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, DEFAULT_CONFIG_FILE)
	require.NoError(t, os.WriteFile(path, layoutWith(
		column("c", "C", `(line: Message): CellHandler => ({ text: "file" })`, false)), 0o644))

	loader := NewLoader(path)
	loader.SetFallback(layoutWith(column("c", "C", `(line: Message): CellHandler => ({ text: "built-in" })`, false)))

	set := loader.Current()
	require.NotNil(t, set)

	cells, err := set.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, "file", cells["c"].Text)
}

func TestLoaderIgnoresABrokenBuiltInLayout(t *testing.T) {
	dir := t.TempDir()
	previous, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(previous) })

	loader := NewLoader("")
	// a handler that is not even valid TypeScript
	loader.SetFallback([]byte(`{"columns":[{"name":"broken","handlerTsCode":"((("}]}`))

	assert.Nil(t, loader.Current(), "a layout that does not compile must not take the UI down")
}
