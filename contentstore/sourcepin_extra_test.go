package contentstore

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPinErrorsAndZeroValueRegistry(t *testing.T) {
	src := NewSources()
	id, ok := src.Pin(filepath.Join(t.TempDir(), "missing.log"), nil)
	assert.False(t, ok)
	assert.Zero(t, id)

	// zero ids are no-ops
	src.Acquire(0)
	src.Release(0)

	path := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(path, []byte("alpha\nbravo\n"), 0o644))

	// a zero-value registry initialises its maps on the first pin
	zero := &Sources{}
	id, ok = zero.Pin(path, nil)
	require.True(t, ok)
	assert.Equal(t, 1, zero.Pins())

	got, err := zero.Get(id, 0, 3)
	require.NoError(t, err)
	assert.Equal(t, "alp", string(got))

	_, err = zero.Get(id, 0, 100)
	require.Error(t, err, "reading past the pinned file is an error")
	assert.Contains(t, err.Error(), "source pin")

	zero.Close()
	assert.Equal(t, 0, zero.Pins())
	_, err = zero.Get(id, 0, 3)
	assert.ErrorIs(t, err, ErrDropped)
}
