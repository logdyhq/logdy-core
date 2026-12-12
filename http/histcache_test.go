package http

import (
	"fmt"
	"testing"
	"time"

	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The chart asks the same question every tick: the cached answer evaluates
// only records that arrived since, and agrees with the walking path.
func TestHistogramCacheEvaluatesOnlyNewRecords(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	base := time.Now().Add(-time.Hour).UnixMilli()
	for i := 0; i < 10; i++ {
		f.ch <- Message{
			Id:      fmt.Sprint(i),
			Content: `{"level":"error"}`,
			Mtype:   MessageTypeStdout,
			Ts:      base + int64(i)*1000,
			Origin:  &MessageOrigin{Source: "pm2"},
		}
	}
	waitForTotal(t, f.clients, 10)

	calls := 0
	filter := func(Message) (bool, error) {
		calls++
		return true, nil
	}

	req := HistogramRequest{Buckets: 5, Filter: filter, CacheKey: "q1"}
	first, err := f.clients.Histogram(req)
	require.NoError(t, err)
	assert.Equal(t, 10, first.Matched)
	assert.Equal(t, 10, calls, "the first call evaluates every record")

	// the same question again: nothing new to evaluate
	second, err := f.clients.Histogram(req)
	require.NoError(t, err)
	assert.Equal(t, 10, second.Matched)
	assert.Equal(t, 10, calls, "the second call evaluates nothing")
	assert.Equal(t, first.Counts, second.Counts)

	// one record arrives: only it is evaluated
	f.ch <- Message{Id: "11", Content: "x", Mtype: MessageTypeStdout, Ts: base + 11*1000, Origin: &MessageOrigin{Source: "pm2"}}
	waitForTotal(t, f.clients, 11)

	third, err := f.clients.Histogram(req)
	require.NoError(t, err)
	assert.Equal(t, 11, third.Matched)
	assert.Equal(t, 11, calls, "only the new record was evaluated")

	// the cached answer agrees with the uncached walk
	walk, err := f.clients.Histogram(HistogramRequest{Buckets: 5, Filter: filter})
	require.NoError(t, err)
	assert.Equal(t, walk.Counts, third.Counts)
	assert.Equal(t, walk.Matched, third.Matched)
}

// Grouped questions cache too: the series come from remembered matches.
func TestHistogramCacheAgreesOnGroups(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	base := time.Now().Add(-time.Hour).UnixMilli()
	for i, team := range []string{"red", "blue", "red"} {
		f.ch <- Message{
			Id:      fmt.Sprint(i),
			Content: "x",
			Mtype:   MessageTypeStdout,
			Ts:      base + int64(i)*1000,
			Facets:  []Facet{{Name: "team", Value: team}},
		}
	}
	waitForTotal(t, f.clients, 3)

	cached, err := f.clients.Histogram(HistogramRequest{Buckets: 2, Group: "team", CacheKey: "g1"})
	require.NoError(t, err)
	walk, err := f.clients.Histogram(HistogramRequest{Buckets: 2, Group: "team"})
	require.NoError(t, err)

	totals := map[string]int{}
	for _, g := range cached.Groups {
		totals[g.Value] = g.Total
	}
	assert.Equal(t, 2, totals["red"])
	assert.Equal(t, 1, totals["blue"])

	assert.Len(t, cached.Groups, len(walk.Groups))
	for i := range walk.Groups {
		assert.Equal(t, walk.Groups[i].Value, cached.Groups[i].Value)
		assert.Equal(t, walk.Groups[i].Total, cached.Groups[i].Total)
	}
}

// A zoomed read must not evaluate the query outside its window even when
// out-of-order timestamps disabled the binary-search bounds: the window is a
// hard, comparison-cheap skip before any evaluation.
func TestWindowedReadSkipsEvaluationOutsideTheWindow(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	base := time.Now().Add(-time.Hour).UnixMilli()
	// out-of-order timestamps on purpose: loading several files does this,
	// and it disables the sorted-buffer fast path
	for i := 0; i < 20; i++ {
		f.ch <- Message{
			Id:      fmt.Sprint(i),
			Content: "x",
			Mtype:   MessageTypeStdout,
			Ts:      base + int64((i*7)%20)*1000, // shuffled
		}
	}
	waitForTotal(t, f.clients, 20)

	calls := 0
	filter := func(Message) (bool, error) {
		calls++
		return true, nil
	}

	window := ReadWindowRequest{
		FromTs: base + 5*1000,
		ToTs:   base + 9*1000,
		Filter: filter,
	}
	result, err := f.clients.ReadWindow(window)
	require.NoError(t, err)

	assert.Equal(t, 5, calls, "only records inside the window were evaluated")
	assert.Equal(t, 5, result.Scanned)
	assert.Equal(t, 5, len(result.Items))
}

// The scan budget counts WINDOW rows. On an unsorted buffer the newest
// records can sit far away from the zoom window; spending the budget on them
// made a zoom come back empty (the real-host report this fixes).
func TestBudgetedWindowedReadKeepsTheWindowRows(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	base := time.Now().Add(-6 * time.Hour).UnixMilli()
	// 30 old records in the window, then 100 newer ones outside it
	for i := 0; i < 30; i++ {
		f.ch <- Message{Id: fmt.Sprint(i), Content: "old", Mtype: MessageTypeStdout, Ts: base + int64(i)*1000}
	}
	for i := 0; i < 100; i++ {
		f.ch <- Message{Id: fmt.Sprint(100 + i), Content: "new", Mtype: MessageTypeStdout, Ts: base + int64(3600+i)*1000}
	}
	waitForTotal(t, f.clients, 130)

	// a budget far smaller than the buffer, like the UI's default read
	result, err := f.clients.ReadWindow(ReadWindowRequest{
		Scan:   50,
		Limit:  500,
		FromTs: base,
		ToTs:   base + 29*1000,
	})
	require.NoError(t, err)

	assert.Equal(t, 30, len(result.Items), "the window rows come back, not the newest slice")
	assert.Equal(t, 30, result.Scanned, "the budget spent on the window")
}

// A zoomed read with NO query — the common zoom — must show the window's
// rows, not the buffer's newest rows minus whatever the window rejects.
func TestUnfilteredWindowedReadShowsTheWindow(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	base := time.Now().Add(-6 * time.Hour).UnixMilli()
	for i := 0; i < 30; i++ {
		f.ch <- Message{Id: fmt.Sprint(i), Content: "in window", Mtype: MessageTypeStdout, Ts: base + int64(i)*1000}
	}
	for i := 0; i < 200; i++ {
		f.ch <- Message{Id: fmt.Sprint(100 + i), Content: "after", Mtype: MessageTypeStdout, Ts: base + int64(3600+i)*1000}
	}
	waitForTotal(t, f.clients, 230)

	// no Filter, no Facets, a limit smaller than the window: the page holds
	// the newest rows OF THE WINDOW
	result, err := f.clients.ReadWindow(ReadWindowRequest{
		Limit:  10,
		FromTs: base,
		ToTs:   base + 29*1000,
	})
	require.NoError(t, err)

	require.NotEmpty(t, result.Items, "the zoom shows rows")
	for _, msg := range result.Items {
		assert.LessOrEqual(t, msg.Ts, base+29*1000, "only window rows")
		assert.Equal(t, "in window", msg.Content)
	}
	assert.Equal(t, int64(20*1000), result.Items[0].Ts-base, "the newest rows of the window, oldest first")
}
