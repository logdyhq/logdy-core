package http

import (
	"fmt"
	"testing"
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
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := f.clients.Histogram(req); err != nil {
				b.Fatal(err)
			}
		}
	})
}
