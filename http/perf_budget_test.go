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
	// adding a field multiplies across every match. It carries the selection
	// context (the facet range and origin) so a facet click filters the
	// remembered matches instead of re-walking the buffer.
	if n := unsafe.Sizeof(histMatch{}); n != histMatchSize {
		t.Fatalf("histMatch is %d bytes, want %d; a full-buffer question keeps one per match", n, histMatchSize)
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

// The budget formula: the 2x buffer allowance is capped in bytes.
func TestHistogramBudgetIsCappedInBytes(t *testing.T) {
	for _, tc := range []struct {
		buffer int
		want   int
	}{
		{100_000, histEntryCap},                 // the floor: the pair fits under it
		{357_000, 714_000},                      // the box's buffer: still the pair
		{1_000_000, (64 << 20) / histMatchSize}, // the 1M limit: the byte cap, not 2M entries
		{2_000_000, 2_000_000},                  // one full-buffer question always fits
	} {
		if got := histBudgetEntries(tc.buffer); got != tc.want {
			t.Errorf("histBudgetEntries(%d) = %d, want %d", tc.buffer, got, tc.want)
		}
	}
}

// A facet selection is a view of the question's matches: the repeat read
// allocates only the bucketing result (a re-walk would allocate the matches).
func TestPerfHistogramSelectionViewAllocations(t *testing.T) {
	f := facetFixture(t, 2000)
	warm := HistogramRequest{Buckets: 12, Group: "Level", CacheKey: "budget"}
	if _, err := f.clients.Histogram(warm); err != nil {
		t.Fatal(err)
	}
	req := warm
	req.FacetMatch = f.clients.compileFacetMatch(map[string]map[string]bool{"Level": {"error": true}})
	req.FacetKey = "Level:error"
	if _, err := f.clients.Histogram(req); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(5, func() {
		if _, err := f.clients.Histogram(req); err != nil {
			t.Fatal(err)
		}
	})
	if allocs > 8 {
		t.Fatalf("the repeated selection read allocated %.0f objects, want <= 8", allocs)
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
