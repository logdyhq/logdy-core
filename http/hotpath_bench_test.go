package http

import (
	"fmt"
	"testing"

	. "github.com/logdyhq/logdy-core/models"
)

// The sidebar's facet counts: the full scan for a question vs the incremental
// answer with the state warm.
func BenchmarkFacetCounts(b *testing.B) {
	f := facetFixtureCapped(b, 50000, 50000)
	req := ReadWindowRequest{Facets: f.clients.FacetsFor, LayoutFacets: true, SelfExclude: true}

	b.Run("full", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := f.clients.FacetCounts(req); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("incremental", func(b *testing.B) {
		warm := req
		warm.CacheKey = "bench"
		if _, err := f.clients.FacetCounts(warm); err != nil {
			b.Fatal(err)
		}
		b.ResetTimer()
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := f.clients.FacetCounts(warm); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// The chart: a new question (a facet selection or a group change) vs the
// incremental answer with the state warm.
func BenchmarkHistogram(b *testing.B) {
	f := facetFixtureCapped(b, 50000, 50000)

	b.Run("new-question-grouped", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			req := HistogramRequest{Buckets: 12, Group: "Level", CacheKey: fmt.Sprintf("bench-%d", i)}
			if _, err := f.clients.Histogram(req); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("incremental-grouped", func(b *testing.B) {
		req := HistogramRequest{Buckets: 12, Group: "Level", CacheKey: "bench-inc"}
		if _, err := f.clients.Histogram(req); err != nil {
			b.Fatal(err)
		}
		b.ResetTimer()
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := f.clients.Histogram(req); err != nil {
				b.Fatal(err)
			}
		}
	})
	// A facet click: the question (no selection) is warm; the selection is a
	// view of its matches. Before the views this was a new question and a
	// full walk (~the new-question cost above).
	b.Run("selection-view-grouped", func(b *testing.B) {
		warm := HistogramRequest{Buckets: 12, Group: "Level", CacheKey: "bench-inc"}
		if _, err := f.clients.Histogram(warm); err != nil {
			b.Fatal(err)
		}
		req := warm
		req.FacetMatch = f.clients.compileFacetMatch(parseFacetSelection([]string{"Level:error"}))
		req.FacetKey = "Level:error"
		b.ResetTimer()
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := f.clients.Histogram(req); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// The row followers' shared pipeline: one batch marshaled once, the same
// bytes handed to four followers.
func BenchmarkHubFanout(b *testing.B) {
	ch := make(chan Message)
	clients := NewClients(ch, 1000)
	followers := make([]*Client, 4)
	for i := range followers {
		followers[i] = clients.Join(0, true)
	}
	batch := make([]Message, 400)
	for i := range batch {
		batch[i] = Message{Content: `{"level":"debug","msg":"update"}`, Seq: uint64(i + 1), Ts: 1700000000000 + int64(i)}
	}

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		for _, cl := range followers {
			for len(cl.payloadCh) > 0 {
				<-cl.payloadCh
			}
		}
		clients.hubMu.Lock()
		clients.hubBuf = append(clients.hubBuf[:0], batch...)
		clients.hubMu.Unlock()
		clients.flushHub()
	}
}

// The UI's facet-selection page read: scan=all (a rare value must not be
// hidden by a scan budget) with a selection that matches half the buffer. The
// read stops at the page.
func BenchmarkFacetSelectionTailRead(b *testing.B) {
	f := facetFixtureCapped(b, 50000, 50000)
	sel := f.clients.compileFacetMatch(parseFacetSelection([]string{"Level:error"}))
	req := ReadWindowRequest{Limit: 500, Scan: -1, FacetMatch: sel}

	// the fixture's 50k JS-facet ingestion allocates heavily; the measured
	// loop is the read only
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		res, err := f.clients.ReadWindow(req)
		if err != nil {
			b.Fatal(err)
		}
		if len(res.Items) != 500 {
			b.Fatalf("page has %d items", len(res.Items))
		}
	}
}
