package http

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/logdyhq/logdy-core/contentstore"
	"github.com/logdyhq/logdy-core/models"
)

// materialize of a pinned record: the pread vs the cached body.
func BenchmarkMaterializePinned(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "a.log")
	line := `{"ts":"2026-12-14T10:04:30.123Z","diff_ms":30012,"level":"debug","msg":"Binance request","data":{"n":1,"price":1.25}}`
	if err := os.WriteFile(path, []byte(line+"\n"), 0644); err != nil {
		b.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		b.Fatal(err)
	}
	c := NewClientsWithBuffer(make(chan models.Message), 100, 0)
	id, ok := contentstore.DefaultSources.Pin(path, info)
	if !ok {
		b.Fatal("pin failed")
	}
	defer contentstore.DefaultSources.Release(id)
	msg := models.Message{ContentRef: models.ContentRef{Seg: -int32(id), Off: 0, Len: int32(len(line))}, Mtype: models.MessageTypeStdout}

	b.Run("pread", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			c.bodies.reset()
			if got := c.materialize(msg); got.Content == "" {
				b.Fatal("empty")
			}
		}
	})
	b.Run("cached", func(b *testing.B) {
		_ = c.materialize(msg)
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if got := c.materialize(msg); got.Content == "" {
				b.Fatal("empty")
			}
		}
	})
}
