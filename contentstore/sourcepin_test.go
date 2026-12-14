package contentstore

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A pinned source reads its bytes in place; the descriptor stays open while
// the tailer or a buffered row holds a reference.
func TestPinnedSourceReadsInPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(path, []byte("alpha\nbravo\ncharlie\n"), 0644))

	src := NewSources()
	info, err := os.Stat(path)
	require.NoError(t, err)

	id, ok := src.Pin(path, info)
	require.True(t, ok)

	got, err := src.Get(id, 6, 5)
	require.NoError(t, err)
	assert.Equal(t, "bravo", string(got))

	// a row takes a reference; then the tailer lets go and the row still reads
	src.Acquire(id)
	src.ReleaseReader(id)
	got, err = src.Get(id, 6, 5)
	require.NoError(t, err)
	assert.Equal(t, "bravo", string(got))

	// the last reference closes it
	src.Release(id)
	assert.Equal(t, 0, src.Pins())
	_, err = src.Get(id, 6, 5)
	assert.Error(t, err)
}

// A path that already points at a different inode (a rotation raced the
// open) refuses the pin: the caller falls back to the body store.
func TestPinRefusesAnotherInode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(path, []byte("one\n"), 0644))
	info, err := os.Stat(path)
	require.NoError(t, err)

	// rotate: the path now names a new inode
	require.NoError(t, os.WriteFile(path+".1", []byte("one\n"), 0644))
	require.NoError(t, os.Rename(path, path+".2"))
	require.NoError(t, os.WriteFile(path, []byte("two\n"), 0644))

	src := NewSources()
	_, ok := src.Pin(path, info)
	assert.False(t, ok, "the expected inode is gone; no pin")
}

// Truncation in place changes what the old offsets mean: the pins of that
// path go stale and reads fail instead of returning rewritten bytes.
func TestInvalidateStalesPins(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(path, []byte("alpha\nbravo\n"), 0644))

	src := NewSources()
	info, _ := os.Stat(path)
	id, ok := src.Pin(path, info)
	require.True(t, ok)
	src.Acquire(id) // a row holds it

	src.Invalidate(path)
	_, err := src.Get(id, 0, 5)
	assert.Error(t, err, "the rewritten bytes must not be served")

	// a fresh pin after the rewrite reads the new content
	info2, _ := os.Stat(path)
	id2, ok := src.Pin(path, info2)
	require.True(t, ok)
	got, err := src.Get(id2, 0, 3)
	require.NoError(t, err)
	assert.Equal(t, "alp", string(got))
}
