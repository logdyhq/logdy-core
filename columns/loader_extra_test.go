package columns

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoaderCachedThrottlesUntilRefresh(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, DEFAULT_CONFIG_FILE)
	firstBody := layoutWith(column("c", "C", `(line: Message): CellHandler => ({ text: "first" })`, false))
	secondBody := layoutWith(column("c", "C", `(line: Message): CellHandler => ({ text: "second and longer" })`, false))
	require.NoError(t, os.WriteFile(path, firstBody, 0o644))

	loader := NewLoader(path)
	first := loader.Cached()
	require.NotNil(t, first)
	cells, err := first.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, "first", cells["c"].Text)

	// An edit inside the throttle window is not seen until Refresh.
	loader.mu.Lock()
	loader.checkedAt = time.Now()
	loader.mu.Unlock()
	require.NoError(t, os.WriteFile(path, secondBody, 0o644))
	assert.Same(t, first, loader.Cached(), "the stat is throttled")

	loader.Refresh()
	second := loader.Cached()
	require.NotNil(t, second)
	assert.NotSame(t, first, second)
	cells, err = second.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, "second and longer", cells["c"].Text)

	// Current is authoritative and an unchanged file reuses the compiled set.
	assert.Same(t, second, loader.Current())
	assert.Same(t, second, loader.Current())
}

func TestLoaderCachedWithNilReceiverAndFallback(t *testing.T) {
	var missing *Loader
	assert.Nil(t, missing.Cached())
	assert.Nil(t, missing.Current())
	assert.Nil(t, missing.builtIn())
	missing.Refresh()
	missing.SetFallback([]byte(`{"name":"ignored"}`))
	assert.Empty(t, missing.Path())
	assert.NoError(t, missing.LastError())

	body := layoutWith(column("c", "C", `(line: Message): CellHandler => ({ text: "builtin" })`, false))
	loader := &Loader{}     // no configured file: the fallback is the only layout
	loader.SetFallback(nil) // no body: nothing installed
	loader.SetFallback(body)

	first := loader.Cached()
	require.NotNil(t, first)
	cells, err := first.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, "builtin", cells["c"].Text)
	assert.Same(t, first, loader.Cached(), "the fallback is compiled once")
}

func TestLoaderReportsABadLayoutAndRecovers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "layout.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"columns":[{"id":"x","name":"X","from":"x","type":"nonsense"}]}`), 0o644))

	loader := NewLoader(path)
	assert.Nil(t, loader.Current())
	assert.Error(t, loader.LastError())

	body := layoutWith(column("c", "C", `(line: Message): CellHandler => ({ text: "fixed" })`, false))
	require.NoError(t, os.WriteFile(path, body, 0o644))
	set := loader.Current()
	require.NotNil(t, set)
	assert.NoError(t, loader.LastError())
	cells, err := set.Evaluate(jsonMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, "fixed", cells["c"].Text)
}

func TestLoaderReportsAReadError(t *testing.T) {
	dir := t.TempDir()
	loader := NewLoader(dir) // a directory stats successfully but cannot be read as a file

	assert.Nil(t, loader.Current())
	assert.Error(t, loader.LastError())
}
