package http

import (
	"net/url"
	"testing"

	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A query's verdicts are remembered per record: the records read, the facet
// count and the histogram all evaluate the same expression once.
func TestQueryMemoCachesVerdicts(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	filter, err := f.clients.queryFilter(`level == "error"`)
	require.NoError(t, err)
	require.NotNil(t, filter)

	msg := Message{Seq: 7, Content: `{"level":"error"}`, JsonContent: []byte(`{"level":"error"}`), IsJson: true}
	ok, err := filter(msg)
	require.NoError(t, err)
	assert.True(t, ok)

	memo := f.clients.queryMemoFor(`level == "error"`)
	verdict, found := memo.get(7)
	assert.True(t, found, "the verdict is remembered")
	assert.True(t, verdict)

	// another query has its own memo
	other := f.clients.queryMemoFor(`level == "info"`)
	_, found = other.get(7)
	assert.False(t, found)

	// the evicted front is dropped: the sequences are contiguous
	memo.prune(8)
	_, found = memo.get(7)
	assert.False(t, found, "a pruned record has no verdict")
}

// The three readings of one query agree: all of them describe the whole
// buffer — a scan budget on the count or the chart made the table disagree
// with them on a large buffer.
func TestQueryReadingsAgreeOverTheWholeBuffer(t *testing.T) {
	f := facetFixture(t, 300)

	_, records := f.records(t, `limit=500&scan=all&q=level == "error"`)
	_, facets := f.facetsOf(t, url.Values{"q": {`level == "error"`}, "scan": {"0"}})
	_, hist := f.histogram(t, `buckets=10&scan=0&q=level == "error"`)

	require.Len(t, records.Items, 150)
	assert.Equal(t, 150, facets.FacetRecords)
	assert.Equal(t, 150, hist.Matched)
}
