package columns

import (
	"testing"

	"github.com/logdyhq/logdy-core/models"
)

// Performance budgets for the read-side rendering and the facet index: the
// allocation counts are deterministic, so a change that reintroduces a decode
// (or a per-record map) fails the ordinary test run. Timings are tracked by
// the benchmark baseline (scripts/bench.sh).

func TestPerfEvaluateFastAllocationBudget(t *testing.T) {
	set := compileLayout(t, layoutTrader)
	line := `{"ts":"2026-12-14T10:04:30.123Z","diff_ms":30012,"level":"debug","msg":"Binance request"}`
	msg := models.Message{Content: line, JsonContent: []byte(line), IsJson: true, Ts: 1765725870123}
	if _, err := set.Evaluate(msg); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(5, func() {
		if _, err := set.Evaluate(msg); err != nil {
			t.Fatal(err)
		}
	})
	// the cells map, its entries and the formatted timestamp; the decoded
	// path was 30
	if allocs > 9 {
		t.Fatalf("Evaluate (declarative) allocated %.0f objects, want <= 9", allocs)
	}
}

func TestPerfDeclarativeFacetsAreAllocationFree(t *testing.T) {
	set := compileLayout(t, layoutFaced4Declarative)
	msg := models.Message{Content: benchLine, JsonContent: []byte(benchLine), IsJson: true}
	if facets, err := set.EvaluateFacets(msg); err != nil || len(facets) == 0 {
		t.Fatal("no facets")
	}
	allocs := testing.AllocsPerRun(5, func() {
		facets, err := set.EvaluateFacets(msg)
		if err != nil || len(facets) == 0 {
			t.Fatal("no facets")
		}
	})
	if allocs != 0 {
		t.Fatalf("the declarative facet pass allocated %.0f objects, want 0", allocs)
	}
}
