package http

import (
	"fmt"
	"testing"

	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// After a layout change every row's indexed facets are stale and recomputed
// through the facet memo. Its ceiling must cover the scanned window: below
// the row count the memo filled, reset and refilled on every request, which
// made every facet count take seconds.
func TestFacetCacheCeilingFollowsTheScannedWindow(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	base := int64(1700000000000)
	for i := 0; i < 20; i++ {
		f.ch <- Message{Id: fmt.Sprint(i), Content: `{"level":"info"}`, JsonContent: []byte(`{"level":"info"}`),
			IsJson: true, Ts: base + int64(i)*1000}
	}
	waitForTotal(t, f.clients, 20)

	// a scan records its budget as the memo's ceiling
	_, err := f.clients.FacetCounts(ReadWindowRequest{Scan: 5})
	require.NoError(t, err)
	assert.Equal(t, int64(5), f.clients.facetCacheLimit.Load())
	// a ceiling below the static cap stays at the cap
	assert.Equal(t, facetCacheCap, f.clients.facetCacheCeiling())

	// a window bigger than the cap raises the ceiling to it: the memo holds
	// the whole stale window instead of filling, resetting and refilling
	f.clients.facetCacheLimit.Store(500_000)
	assert.Equal(t, 500_000, f.clients.facetCacheCeiling())
}
