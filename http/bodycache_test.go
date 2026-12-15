package http

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/logdyhq/logdy-core/contentstore"
	"github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBodyCacheEvictsTheLeastRecentlyUsed(t *testing.T) {
	cache := newBodyCache(10)
	cache.put(bodyKey{pin: 1, off: 0, len: 3}, "abc")
	cache.put(bodyKey{pin: 1, off: 10, len: 4}, "defg")
	require.EqualValues(t, 7, func() int64 { _, b := cache.size(); return b }())

	// touching the first entry makes the second the oldest
	if body, ok := cache.get(bodyKey{pin: 1, off: 0, len: 3}); !ok || body != "abc" {
		t.Fatal("the entry must be cached")
	}
	cache.put(bodyKey{pin: 2, off: 0, len: 5}, "hijkl") // 12 > 10: evicts the LRU (defg)

	if _, ok := cache.get(bodyKey{pin: 1, off: 10, len: 4}); ok {
		t.Fatal("the least recently used entry must be evicted")
	}
	if body, ok := cache.get(bodyKey{pin: 1, off: 0, len: 3}); !ok || body != "abc" {
		t.Fatal("the touched entry must stay")
	}
	if body, ok := cache.get(bodyKey{pin: 2, off: 0, len: 5}); !ok || body != "hijkl" {
		t.Fatal("the newest entry must be cached")
	}
	entries, bytes := cache.size()
	assert.Equal(t, 2, entries)
	assert.EqualValues(t, 8, bytes)

	// one entry larger than the whole cache is refused
	cache.put(bodyKey{pin: 3, off: 0, len: 99}, strings.Repeat("x", 99))
	if _, ok := cache.get(bodyKey{pin: 3, off: 0, len: 99}); ok {
		t.Fatal("an oversized body must not be cached")
	}

	cache.reset()
	entries, bytes = cache.size()
	assert.Equal(t, 0, entries)
	assert.EqualValues(t, 0, bytes)
}

// The pinned body is read once; the repeat is a cache hit even after the pin
// was invalidated (its file truncated), and the cache dies with the buffer.
func TestMaterializeServesPinnedBodiesFromCache(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.log")
	line := `{"level":"info","msg":"cached"}`
	require.NoError(t, os.WriteFile(path, []byte(line+"\n"), 0644))
	info, err := os.Stat(path)
	require.NoError(t, err)

	c := NewClientsWithBuffer(make(chan models.Message), 100, 0)

	id, ok := contentstore.DefaultSources.Pin(path, info)
	require.True(t, ok)
	defer contentstore.DefaultSources.Release(id)

	ref := models.ContentRef{Seg: -int32(id), Off: 0, Len: int32(len(line))}
	msg := models.Message{ContentRef: ref, Mtype: models.MessageTypeStdout}

	first := c.materialize(msg)
	require.Equal(t, line, first.Content)
	entries, bytes := c.bodies.size()
	require.Equal(t, 1, entries)
	require.EqualValues(t, len(line), bytes)

	// the pin is gone (a truncate invalidates it): the cached body is still
	// what the record was loaded from, and the read is served from the cache
	contentstore.DefaultSources.Invalidate(path)
	second := c.materialize(msg)
	assert.Equal(t, line, second.Content, "served from the cache")
	entries, _ = c.bodies.size()
	assert.Equal(t, 1, entries, "no second entry for the same ref")

	c.Reset()
	entries, bytes = c.bodies.size()
	assert.Equal(t, 0, entries, "the buffer reset drops the cached bodies")
	assert.EqualValues(t, 0, bytes)

	third := c.materialize(msg)
	assert.Empty(t, third.Content, "the invalidated pin no longer resolves and the cache is empty")
}
