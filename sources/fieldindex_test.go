package sources

import (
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

func TestFieldIndexStats(t *testing.T) {
	fi := newFieldIndex()
	fi.observe(map[string]string{"message": "hello", "count": "3", "ok": "true", "payload": `{"a":1}`})
	fi.observe(map[string]string{"message": "world", "count": "4", "payload": `{"a":1}`})
	fi.observe(map[string]string{"message": "again", "weird": "x"})

	snap := fi.snapshot()
	assert.Equal(t, int64(3), snap.Records)

	byPath := map[string]FieldStat{}
	for _, f := range snap.Fields {
		byPath[f.Path] = f
	}

	assert.Equal(t, int64(3), byPath["message"].Count)
	assert.Equal(t, "text", byPath["message"].Kind)
	assert.Equal(t, []string{"hello", "world", "again"}, byPath["message"].Samples)

	assert.Equal(t, int64(2), byPath["count"].Count)
	assert.Equal(t, "number", byPath["count"].Kind)
	assert.Equal(t, int64(2), byPath["count"].Distinct)

	assert.Equal(t, "bool", byPath["ok"].Kind)
	assert.Equal(t, "json", byPath["payload"].Kind)
	assert.Equal(t, "text", byPath["weird"].Kind)
	assert.Equal(t, int64(1), byPath["weird"].Count, "presence is measured, not assumed")

	// sorted by presence: message first
	assert.Equal(t, "message", snap.Fields[0].Path)
}

func TestFieldIndexCaps(t *testing.T) {
	fi := newFieldIndex()
	for i := 0; i < 5; i++ {
		fi.observe(map[string]string{"same": fmt.Sprint(i), "a": "1", "b": "2"})
	}
	for i := 0; i < fieldDistinctCap+50; i++ {
		fi.observe(map[string]string{"id": fmt.Sprint(i)})
	}

	snap := fi.snapshot()
	byPath := map[string]FieldStat{}
	for _, f := range snap.Fields {
		byPath[f.Path] = f
	}

	assert.Len(t, byPath["same"].Samples, fieldSampleCap, "samples are capped")
	assert.Greater(t, byPath["id"].Distinct, int64(fieldDistinctCap), "a high-cardinality field reports 'many'")
}

// The inventory is per (source, item): two files of the same source keep
// separate field maps, and the source view merges them.
func TestManagerFieldStatsPerItem(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.log")
	b := filepath.Join(dir, "b.log")
	require.NoError(t, os.WriteFile(a, []byte(`{"only_a":"x","shared":"1"}`+"\n"), 0644))
	require.NoError(t, os.WriteFile(b, []byte(`{"only_b":"y","shared":"2"}`+"\n"), 0644))

	d, err := ParseDescriptor([]byte(`
source: custom
detect: [{dir: ` + dir + `}]
read:
  type: tail
  full_read: true
  paths: ["` + filepath.Join(dir, "*.log") + `"]
parse: {type: json}
`))
	require.NoError(t, err)

	reg := &Registry{byName: map[string]*Descriptor{"custom": d}, order: []string{"custom"}, overridden: map[string]string{}}
	ch := make(chan models.Message, 8)
	mgr := NewManager(ch, reg)
	defer mgr.Close()

	_, err = mgr.AttachItems("custom", []string{a, b}, true)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return mgr.FieldStats("custom", a).Records == 1
	}, 5*time.Second, 10*time.Millisecond)

	onlyA := mgr.FieldStats("custom", a)
	paths := []string{}
	for _, f := range onlyA.Fields {
		paths = append(paths, f.Path)
	}
	assert.Contains(t, strings.Join(paths, ","), "only_a")
	assert.NotContains(t, strings.Join(paths, ","), "only_b", "one file's fields do not leak into another's")

	all := mgr.FieldStats("custom", "")
	allPaths := []string{}
	for _, f := range all.Fields {
		allPaths = append(allPaths, f.Path)
	}
	joined := strings.Join(allPaths, ",")
	assert.Contains(t, joined, "only_a")
	assert.Contains(t, joined, "only_b", "the source view merges its items")
	assert.Equal(t, int64(2), all.Records)
}
