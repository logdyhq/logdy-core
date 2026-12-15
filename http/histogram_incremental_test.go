package http

import (
	"fmt"
	"net/url"
	"strconv"
	"testing"

	. "github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fullHistogramScan answers the question through the walking path (no cache
// key): the answer the incremental state must equal exactly.
func fullHistogramScan(t *testing.T, f *readApiFixture, params url.Values) HistogramResult {
	t.Helper()

	req := HistogramRequest{Buckets: DEFAULT_HISTOGRAM_BUCKETS}
	if raw := params.Get("buckets"); raw != "" {
		n, err := strconv.Atoi(raw)
		require.NoError(t, err)
		req.Buckets = n
	}
	if raw := params.Get("from"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		require.NoError(t, err)
		req.FromTs = n
	}
	if raw := params.Get("to"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		require.NoError(t, err)
		req.ToTs = n
	}
	req.Group = params.Get("group")
	req.FacetMatch = f.clients.compileFacetMatch(parseFacetSelection(params["facet"]))
	filter, err := f.clients.queryFilter(params.Get("q"))
	require.NoError(t, err)
	req.Filter = filter

	res, err := f.clients.Histogram(req)
	require.NoError(t, err)
	return res
}

// pushHistogramRows appends n facet-fixture rows (the fixture indexes the
// Level facet): levels alternate, timestamps continue its one-ms cadence.
func pushHistogramRows(t *testing.T, f *readApiFixture, from, n int) {
	t.Helper()
	for i := from; i < from+n; i++ {
		level := "info"
		if i%2 == 0 {
			level = "error"
		}
		line := fmt.Sprintf(`{"level":%q,"service":"api","n":%d}`, level, i)
		f.ch <- Message{
			Id: fmt.Sprint(i), Content: line, JsonContent: []byte(line), IsJson: true,
			Mtype: MessageTypeStdout, Ts: 1700000000000 + int64(i),
		}
	}
	waitForTotal(t, f.clients, uint64(from+n))
}

// The incremental histogram equals a fresh walk: more rows for the same
// question (the whole buffer, a zoomed window, a facet selection, a group).
func TestHistogramIncrementalMatchesTheFullScan(t *testing.T) {
	const base = int64(1700000000000)
	for name, params := range map[string]url.Values{
		"whole buffer":     {"buckets": {"12"}},
		"zoomed window":    {"buckets": {"12"}, "from": {"1700000000010"}, "to": {"1700000000050"}},
		"facet selection":  {"buckets": {"12"}, "facet": {"Level:error"}},
		"grouped by level": {"buckets": {"12"}, "group": {"Level"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := facetFixture(t, 100)

			_, first := f.histogram(t, params.Encode())
			fullFirst := fullHistogramScan(t, f, params)
			assert.Equal(t, fullFirst.Counts, first.Counts, "the first read is the walk")
			assert.Equal(t, fullFirst.Matched, first.Matched)

			pushHistogramRows(t, f, 100, 25)
			_, inc := f.histogram(t, params.Encode())
			full := fullHistogramScan(t, f, params)
			assert.Equal(t, full.Counts, inc.Counts)
			assert.Equal(t, full.Matched, inc.Matched)
			assert.Equal(t, full.FirstTs, inc.FirstTs)
			assert.Equal(t, full.LastTs, inc.LastTs)
			assert.Equal(t, full.BucketMs, inc.BucketMs)
			assert.Equal(t, full.Groups, inc.Groups)

			// the chart grows with the data: the axis covers the newest record
			if params.Get("from") == "" && params.Get("to") == "" {
				assert.GreaterOrEqual(t, inc.LastTs, base+124)
			}
		})
	}
}

// An eviction prunes the remembered matches and re-derives the axis range.
func TestHistogramIncrementalAfterEviction(t *testing.T) {
	f := facetFixture(t, 100)
	params := url.Values{"buckets": {"12"}}

	_, _ = f.histogram(t, params.Encode())
	f.clients.SetBufferLimits(30, 0)

	_, inc := f.histogram(t, params.Encode())
	full := fullHistogramScan(t, f, params)
	assert.Equal(t, full.Counts, inc.Counts)
	assert.Equal(t, full.Matched, inc.Matched)
	assert.Equal(t, full.FirstTs, inc.FirstTs)
	assert.Equal(t, full.LastTs, inc.LastTs)
}
