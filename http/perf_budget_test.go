package http

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"github.com/logdyhq/logdy-core/contentstore"
	. "github.com/logdyhq/logdy-core/models"
)

// Performance budgets. The allocation counts are deterministic, so a
// regression fails the ordinary test run; timings live in the benchmark
// baseline (scripts/bench.sh). Together they cover the paths the UI polls and
// the ingest pays per record, so a change that costs memory or allocations is
// visible before it ships.

func TestPerfStructSizes(t *testing.T) {
	// histMatch is the per-match memory of a full-buffer chart question:
	// adding a field multiplies across every match (a 56-byte entry was
	// measured at 17.8 MB per question, 40 bytes at 13.8 MB)
	if n := unsafe.Sizeof(histMatch{}); n != 40 {
		t.Fatalf("histMatch is %d bytes, want 40; a full-buffer question keeps one per match", n)
	}
	// Row is the buffer's per-record storage: the ring's mapped arena and
	// every read copy it
	if n := unsafe.Sizeof(Row{}); n != 56 {
		t.Fatalf("Row is %d bytes, want 56", n)
	}
}

func TestPerfIncrementalFacetCountsAllocations(t *testing.T) {
	f := facetFixture(t, 2000)
	req := ReadWindowRequest{Facets: f.clients.FacetsFor, LayoutFacets: true, SelfExclude: true, CacheKey: "budget"}
	if _, err := f.clients.FacetCounts(req); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(5, func() {
		if _, err := f.clients.FacetCounts(req); err != nil {
			t.Fatal(err)
		}
	})
	// the result is a copy of the counts (one map per facet name plus the
	// origins); measured 12
	if allocs > 16 {
		t.Fatalf("the incremental facet read allocated %.0f objects, want <= 16", allocs)
	}
}

func TestPerfIncrementalHistogramAllocations(t *testing.T) {
	f := facetFixture(t, 2000)
	req := HistogramRequest{Buckets: 12, Group: "Level", CacheKey: "budget"}
	if _, err := f.clients.Histogram(req); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(5, func() {
		if _, err := f.clients.Histogram(req); err != nil {
			t.Fatal(err)
		}
	})
	// the bucketing result; measured 10 (a per-match allocation would be
	// thousands at a full buffer)
	if allocs > 14 {
		t.Fatalf("the incremental grouped histogram allocated %.0f objects, want <= 14", allocs)
	}
}

func TestPerfGroupValueIsAllocationFree(t *testing.T) {
	f := facetFixture(t, 200)
	epoch := f.clients.currentSet().Epoch()
	f.clients.ringMu.RLock()
	row, _ := f.clients.ring.At(f.clients.ring.Len() - 1)
	f.clients.ringMu.RUnlock()

	allocs := testing.AllocsPerRun(5, func() {
		first, extra, ok := f.clients.groupValueOfRow(row, "Level", epoch)
		if !ok || first == "" || extra != nil {
			t.Fatal("the arena should answer a single layout facet value without a slice")
		}
	})
	if allocs != 0 {
		t.Fatalf("the group value extraction allocated %.0f objects, want 0", allocs)
	}
}

func TestPerfMaterializeCacheIsAllocationFree(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.log")
	line := `{"level":"info","msg":"cached"}`
	if err := os.WriteFile(path, []byte(line+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	f := facetFixture(t, 10)
	id, ok := contentstore.DefaultSources.Pin(path, info)
	if !ok {
		t.Fatal("pin failed")
	}
	defer contentstore.DefaultSources.Release(id)

	msg := Message{ContentRef: ContentRef{Seg: -int32(id), Off: 0, Len: int32(len(line))}, Mtype: MessageTypeStdout}
	if got := f.clients.materialize(msg); got.Content != line {
		t.Fatalf("the first materialize read %q", got.Content)
	}
	allocs := testing.AllocsPerRun(5, func() {
		if got := f.clients.materialize(msg); got.Content != line {
			t.Fatal("the cached body went missing")
		}
	})
	if allocs != 0 {
		t.Fatalf("the cached materialize allocated %.0f objects, want 0 (a pread or a copy came back)", allocs)
	}
}
