package utils

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"a":1}`), 0o644))

	assert.Equal(t, `{"a":1}`, LoadFile(path))
	assert.Panics(t, func() { LoadFile(filepath.Join(dir, "missing.json")) })
}

func TestFileExists(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")

	assert.False(t, FileExists(path))

	require.NoError(t, os.WriteFile(path, []byte("x"), 0o644))
	assert.True(t, FileExists(path))
}

func TestRandStringRunes(t *testing.T) {
	got := RandStringRunes(12)

	assert.Len(t, got, 12)
	for _, r := range got {
		assert.Contains(t, letterRunes, r)
	}

	assert.NotEqual(t, RandStringRunes(12), RandStringRunes(12))
	assert.Empty(t, RandStringRunes(0))
}

func TestTrunc(t *testing.T) {
	assert.Equal(t, "abc", Trunc("abc", 5))
	assert.Equal(t, "abc", Trunc("abc", 3))
	assert.Equal(t, "abc...", Trunc("abcdef", 3))
	assert.Equal(t, "...", Trunc("abcdef", 0))
}

func TestPickRandom(t *testing.T) {
	values := []string{"a", "b", "c"}

	for i := 0; i < 20; i++ {
		assert.Contains(t, values, PickRandom(values))
	}

	assert.Panics(t, func() { PickRandom([]string{}) })
}

func TestArgumentHelpers(t *testing.T) {
	args := []string{"first", "42", "true"}

	assert.Equal(t, "first", AString(args, 0, "def"))
	assert.Equal(t, "def", AString(args, 9, "def"))
	assert.Equal(t, "def", AString(args, -1, "def"))

	assert.Equal(t, 42, AInt(args, 1, 0))
	assert.Equal(t, 7, AInt(args, 0, 7), "unparseable values fall back")
	assert.Equal(t, 7, AInt(args, 5, 7))

	assert.True(t, ABool(args, 2, false))
	assert.False(t, ABool(args, 0, false))
	assert.False(t, ABool(args, 0, true), "a present but lowercase value is not true")
	assert.True(t, ABool([]string{}, 0, true), "out of range falls back to the default")
}

func TestLoadFilePanicsOnReadErrors(t *testing.T) {
	// a directory can be opened but not read
	assert.Panics(t, func() { LoadFile(t.TempDir()) })
}

func TestAIntAndABoolEdgeValues(t *testing.T) {
	assert.Equal(t, 0, AInt([]string{""}, 0, 0))
	assert.True(t, ABool([]string{"true"}, 0, false))
	assert.False(t, ABool([]string{"TRUE"}, 0, false))
}
