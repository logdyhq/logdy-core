package http

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readWindowFixture(t *testing.T, total int) *ClientsStruct {
	t.Helper()

	ch := make(chan Message, total+1)
	clients := NewClientsWithBuffer(ch, 1000, 0)

	for i := 0; i < total; i++ {
		line := fmt.Sprintf(`{"n":%d}`, i)
		ch <- Message{
			Id:          fmt.Sprint(i + 1),
			Content:     line,
			JsonContent: []byte(line),
			IsJson:      true,
			Mtype:       MessageTypeStdout,
			Ts:          1700000000000 + int64(i),
		}
	}

	waitForTotal(t, clients, uint64(total))

	return clients
}

func TestReadWindowAfterSeqStartsAfterTheCursor(t *testing.T) {
	clients := readWindowFixture(t, 10)

	after := uint64(4)
	result, err := clients.ReadWindow(ReadWindowRequest{After: &after, Limit: 3})
	require.NoError(t, err)

	require.Len(t, result.Items, 3)
	assert.Equal(t, uint64(5), result.Items[0].Seq)
	assert.Equal(t, uint64(7), result.Items[2].Seq)
	assert.Equal(t, uint64(7), result.NextSeq)
	assert.True(t, result.Truncated, "more records remained after the page")
	assert.Equal(t, uint64(0), result.Dropped)
}

func TestReadWindowReachedTheEndIsNotTruncated(t *testing.T) {
	clients := readWindowFixture(t, 10)

	after := uint64(7)
	result, err := clients.ReadWindow(ReadWindowRequest{After: &after, Limit: 10})
	require.NoError(t, err)

	require.Len(t, result.Items, 3)
	assert.False(t, result.Truncated)
	assert.Equal(t, uint64(10), result.NextSeq)
}

func TestReadWindowFilterErrorPropagates(t *testing.T) {
	clients := readWindowFixture(t, 5)

	boom := errors.New("boom")
	_, err := clients.ReadWindow(ReadWindowRequest{
		Limit: 5,
		Filter: func(Message) (bool, error) {
			return false, boom
		},
	})

	require.Error(t, err)
	assert.ErrorIs(t, err, boom)
}

func TestReadWindowTailWithFilterReturnsNewestMatches(t *testing.T) {
	clients := readWindowFixture(t, 20)

	result, err := clients.ReadWindow(ReadWindowRequest{
		Limit: 3,
		Filter: func(m Message) (bool, error) {
			// keep every record whose seq is even
			return m.Seq%2 == 0, nil
		},
	})
	require.NoError(t, err)

	// the three newest even seqs, handed back oldest first
	require.Len(t, result.Items, 3)
	assert.Equal(t, []uint64{16, 18, 20}, []uint64{result.Items[0].Seq, result.Items[1].Seq, result.Items[2].Seq})
	assert.Equal(t, 20, result.Scanned)
}

func TestReadWindowScanCapBoundsTheWork(t *testing.T) {
	clients := readWindowFixture(t, 100)

	after := uint64(0)
	result, err := clients.ReadWindow(ReadWindowRequest{
		After: &after,
		Scan:  10,
		Filter: func(Message) (bool, error) {
			return false, nil
		},
	})
	require.NoError(t, err)

	assert.Empty(t, result.Items)
	assert.Equal(t, 10, result.Scanned)
	assert.Equal(t, uint64(10), result.NextSeq, "the cursor must advance over scanned records")
	assert.True(t, result.Truncated)
}

// One record larger than the whole byte budget still has to come back, otherwise
// a client could never fetch it.
func TestReadWindowByteCapKeepsAtLeastOneRecord(t *testing.T) {
	clients := readWindowFixture(t, 3)

	result, err := clients.ReadWindow(ReadWindowRequest{Limit: 3, Bytes: 1})
	require.NoError(t, err)

	require.Len(t, result.Items, 1)
	assert.True(t, result.Truncated)
}

func TestReadWindowGapIsReportedRelativeToTheCursor(t *testing.T) {
	clients := readWindowFixture(t, 10)

	// simulate eviction by reading a cursor that is older than the window
	after := uint64(0)
	result, err := clients.ReadWindow(ReadWindowRequest{After: &after, Limit: 1})
	require.NoError(t, err)

	assert.Equal(t, uint64(0), result.Dropped)
	assert.Equal(t, uint64(1), result.Items[0].Seq)
}

func TestReadWindowAroundSeqCentresTheWindow(t *testing.T) {
	clients := readWindowFixture(t, 20)

	around := uint64(10)
	result, err := clients.ReadWindow(ReadWindowRequest{Around: &around, Before: 2, AfterCount: 2})
	require.NoError(t, err)

	require.Len(t, result.Items, 5)
	assert.Equal(t, uint64(8), result.Items[0].Seq)
	assert.Equal(t, uint64(12), result.Items[4].Seq)
}

// sortedFixture builds a client whose records are a day apart, so a time window
// maps to a contiguous slice.
func sortedFixture(t *testing.T, count int) *ClientsStruct {
	t.Helper()

	ch := make(chan Message, count+1)
	clients := NewClientsWithBuffer(ch, 10_000, 0)

	for i := 0; i < count; i++ {
		ch <- Message{
			Id:          fmt.Sprint(i),
			Content:     fmt.Sprintf(`{"n":%d}`, i),
			JsonContent: []byte(fmt.Sprintf(`{"n":%d}`, i)),
			IsJson:      true,
			Ts:          1700000000000 + int64(i)*86_400_000,
			Mtype:       MessageTypeStdout,
		}
	}

	waitForTotal(t, clients, uint64(count))

	return clients
}

func TestReadWindowScansOnlyTheTimeWindow(t *testing.T) {
	clients := sortedFixture(t, 100)

	// ten days in the middle: ten records out of a hundred
	from := int64(1700000000000) + 40*86_400_000
	to := from + 9*86_400_000

	result, err := clients.ReadWindow(ReadWindowRequest{
		Limit:  10,
		Scan:   200_000,
		FromTs: from,
		ToTs:   to,
		Filter: func(Message) (bool, error) { return true, nil },
	})
	require.NoError(t, err)

	assert.Equal(t, 10, result.Scanned, "only the records in the window are examined")
	require.Len(t, result.Items, 10)
	assert.Equal(t, from, result.Items[0].Ts)
	assert.Equal(t, to, result.Items[len(result.Items)-1].Ts)
}

func TestReadWindowFallsBackWhenTimeIsNotSorted(t *testing.T) {
	ch := make(chan Message, 51)
	clients := NewClientsWithBuffer(ch, 10_000, 0)

	// a backdated record at the end: the buffer is no longer sorted by time
	for i := 0; i < 50; i++ {
		ts := int64(1700000000000) + int64(i)*1000
		if i == 49 {
			ts = 1600000000000
		}
		ch <- Message{Id: fmt.Sprint(i), Content: `{}`, Ts: ts, Mtype: MessageTypeStdout}
	}
	waitForTotal(t, clients, 50)

	from, to := int64(1700000000000), int64(1700000000000)+48_000

	result, err := clients.ReadWindow(ReadWindowRequest{
		Scan:   200_000,
		FromTs: from,
		ToTs:   to,
		// the time window is a hard bound now: records outside it are
		// skipped with a comparison and never reach the filter
		Filter: func(msg Message) (bool, error) { return true, nil },
	})
	require.NoError(t, err)

	// the fallback walk covered the buffer but the window still excluded
	// the backdated record before any evaluation
	assert.Equal(t, 49, result.Scanned)
	assert.Len(t, result.Items, 49, "the backdated record is outside the window")
}

func TestFacetCountsScanOnlyTheTimeWindow(t *testing.T) {
	clients := sortedFixture(t, 100)

	from := int64(1700000000000) + 90*86_400_000

	result, err := clients.FacetCounts(ReadWindowRequest{
		Scan:   200_000,
		FromTs: from,
	})
	require.NoError(t, err)

	assert.Equal(t, 10, result.Scanned)
	assert.Equal(t, 10, result.FacetRecords)
}

func covCMessageSeqs(items []Message) []uint64 {
	out := make([]uint64, len(items))
	for i, item := range items {
		out[i] = item.Seq
	}

	return out
}

func covCRowSeqs(rows []Row) []uint64 {
	out := make([]uint64, len(rows))
	for i, row := range rows {
		out[i] = row.Seq
	}

	return out
}

// A time window narrows an After page too: the cursor's start is clamped to
// the window, and a window before the cursor leaves nothing to read.
func TestReadWindowAfterClampsToTheTimeWindow(t *testing.T) {
	clients := readWindowFixture(t, 10)
	base := int64(1700000000000)

	after := uint64(3)
	result, err := clients.ReadWindow(ReadWindowRequest{
		After: &after, Limit: 100, FromTs: base + 5, ToTs: base + 8,
	})
	require.NoError(t, err)
	assert.Equal(t, []uint64{6, 7, 8, 9}, covCMessageSeqs(result.Items))
	assert.False(t, result.Truncated)
	assert.Equal(t, uint64(0), result.Dropped)

	// the cursor is past the end of the window
	after = uint64(9)
	result, err = clients.ReadWindow(ReadWindowRequest{
		After: &after, Limit: 100, ToTs: base + 3,
	})
	require.NoError(t, err)
	assert.Empty(t, result.Items)
	assert.False(t, result.Truncated)
}

func TestReadWindowAroundClampsNegativeCounts(t *testing.T) {
	clients := readWindowFixture(t, 10)

	around := uint64(5)
	result, err := clients.ReadWindow(ReadWindowRequest{
		Around: &around, Before: -3, AfterCount: -2,
	})
	require.NoError(t, err)

	require.Len(t, result.Items, 1)
	assert.Equal(t, uint64(5), result.Items[0].Seq)
}

// BeforeSeq reads backwards through the expression filter as well: the newest
// matching records below the cursor.
func TestReadWindowBeforeSeqAppliesTheFilter(t *testing.T) {
	clients := readWindowFixture(t, 10)

	before := uint64(9)
	result, err := clients.ReadWindow(ReadWindowRequest{
		BeforeSeq: &before,
		Limit:     3,
		Filter: func(m Message) (bool, error) {
			return m.Seq%2 == 0, nil
		},
	})
	require.NoError(t, err)

	// candidates are seq 1..8; the three newest even ones, oldest first
	assert.Equal(t, []uint64{4, 6, 8}, covCMessageSeqs(result.Items))
	assert.Equal(t, 8, result.Scanned)
	assert.Equal(t, uint64(8), result.NextSeq)
	assert.True(t, result.Truncated)
}

func TestReadWindowBeforeSeqClampsToTheTimeWindow(t *testing.T) {
	clients := readWindowFixture(t, 10)
	base := int64(1700000000000)

	before := uint64(100)
	result, err := clients.ReadWindow(ReadWindowRequest{
		BeforeSeq: &before, Limit: -1, Tail: -1,
		FromTs: base + 5, ToTs: base + 8,
	})
	require.NoError(t, err)

	// seq 10 passes the cursor, the time window clamps it to 6..9
	assert.Equal(t, []uint64{6, 7, 8, 9}, covCMessageSeqs(result.Items))
	assert.False(t, result.Truncated)
}

func TestReadWindowNegativeTailLimitReturnsNothing(t *testing.T) {
	clients := readWindowFixture(t, 3)

	result, err := clients.ReadWindow(ReadWindowRequest{Limit: -1, Tail: -1})
	require.NoError(t, err)

	assert.Empty(t, result.Items)
	assert.False(t, result.Truncated)
}

func TestReadWindowInvertedTimeWindowIsEmpty(t *testing.T) {
	clients := readWindowFixture(t, 10)
	base := int64(1700000000000)

	result, err := clients.ReadWindow(ReadWindowRequest{
		Limit: 5, FromTs: base + 8, ToTs: base + 3,
	})
	require.NoError(t, err)

	assert.Empty(t, result.Items)
	assert.Equal(t, 0, result.Scanned)
}

// The facet counts describe the whole scanned window even when the page is
// capped, and the page itself advances after the last returned record.
func TestReadWindowAfterCountsFacetsAcrossTheScanWindow(t *testing.T) {
	f := facetFixture(t, 20)

	after := uint64(0)
	result, err := f.clients.ReadWindow(ReadWindowRequest{
		After: &after, Limit: 2, Scan: 5, Facets: f.clients.FacetsFor,
	})
	require.NoError(t, err)

	assert.Equal(t, []uint64{1, 2}, covCMessageSeqs(result.Items))
	assert.True(t, result.Truncated)
	assert.Equal(t, 5, result.Scanned)
	assert.Equal(t, uint64(2), result.NextSeq)
	assert.Equal(t, map[string]map[string]int{
		"Level":   {"error": 3, "info": 2},
		"Service": {"api": 3, "web": 2},
	}, result.Facets)
}

func TestReadWindowAfterAppliesTheFacetSelection(t *testing.T) {
	f := facetFixture(t, 20)

	sel := f.clients.compileFacetMatch(map[string]map[string]bool{"Level": {"error": true}})
	after := uint64(0)
	result, err := f.clients.ReadWindow(ReadWindowRequest{
		After: &after, Limit: 100, FacetMatch: sel,
	})
	require.NoError(t, err)

	assert.Equal(t, []uint64{1, 3, 5, 7, 9, 11, 13, 15, 17, 19}, covCMessageSeqs(result.Items))
	assert.Equal(t, 20, result.Scanned)
	assert.False(t, result.Truncated)
}

// After a layout change the rows' indexed facets are stale: the After page
// recomputes them (and counts them), whether or not the memo is warm.
func TestReadWindowAfterRecomputesStaleFacets(t *testing.T) {
	for _, memoized := range []bool{false, true} {
		t.Run(fmt.Sprintf("memoized=%v", memoized), func(t *testing.T) {
			f := facetFixture(t, 10)
			reloadUppercaseLevelLayout(t, f)
			if memoized {
				f.facetsOf(t, url.Values{})
			}

			after := uint64(0)
			result, err := f.clients.ReadWindow(ReadWindowRequest{
				After: &after, Limit: 100, Facets: f.clients.FacetsFor,
			})
			require.NoError(t, err)

			require.Len(t, result.Items, 10)
			assert.Equal(t, map[string]map[string]int{
				"Level": {"ERROR": 5, "INFO": 5},
			}, result.Facets)
		})
	}
}

func TestReadWindowAfterByteCapBoundsThePage(t *testing.T) {
	ch := make(chan Message, 8)
	clients := NewClientsWithBuffer(ch, 1000, 0)

	for i := 0; i < 5; i++ {
		ch <- Message{
			Id:      fmt.Sprint(i),
			Content: strings.Repeat("x", 100),
			Mtype:   MessageTypeStdout,
			Ts:      1700000000000 + int64(i),
		}
	}
	waitForTotal(t, clients, 5)

	after := uint64(0)
	result, err := clients.ReadWindow(ReadWindowRequest{After: &after, Limit: 10, Bytes: 150})
	require.NoError(t, err)

	require.Len(t, result.Items, 1)
	assert.True(t, result.Truncated)
}

// Without a query or facets the page is bounded by Limit, so a smaller Scan
// still caps the reported work and truncates the read.
func TestReadWindowAfterScanCapIsReported(t *testing.T) {
	clients := readWindowFixture(t, 10)

	after := uint64(0)
	result, err := clients.ReadWindow(ReadWindowRequest{After: &after, Limit: 5, Scan: 3})
	require.NoError(t, err)

	assert.Len(t, result.Items, 5)
	assert.Equal(t, 3, result.Scanned)
	assert.True(t, result.Truncated)
}

func TestReadWindowAfterSkipsRowsOutsideAnUnsortedWindow(t *testing.T) {
	ch := make(chan Message, 8)
	clients := NewClientsWithBuffer(ch, 100, 0)
	base := int64(1700000000000)

	// not sorted by time, so tsBounds cannot narrow the slice
	for i, offset := range []int64{0, 50, 10, 40, 20} {
		line := fmt.Sprintf(`{"n":%d}`, i)
		ch <- Message{
			Id:          fmt.Sprint(i),
			Content:     line,
			JsonContent: []byte(line),
			IsJson:      true,
			Mtype:       MessageTypeStdout,
			Ts:          base + offset,
		}
	}
	waitForTotal(t, clients, 5)

	after := uint64(0)
	result, err := clients.ReadWindow(ReadWindowRequest{
		After: &after, Limit: 100, FromTs: base + 5, ToTs: base + 45,
	})
	require.NoError(t, err)

	assert.Equal(t, 3, result.Scanned)
	assert.Equal(t, []uint64{3, 4, 5}, covCMessageSeqs(result.Items))
	assert.Equal(t, []int64{base + 10, base + 40, base + 20}, []int64{
		result.Items[0].Ts, result.Items[1].Ts, result.Items[2].Ts,
	})
}

// The filtered After path applies the facet selection and counts facets over
// every matching record it scanned, not just the page it returned.
func TestReadWindowAfterWithFilterCountsFacetsAndCapsThePage(t *testing.T) {
	f := facetFixture(t, 20)
	sel := f.clients.compileFacetMatch(map[string]map[string]bool{"Level": {"error": true}})

	after := uint64(0)
	result, err := f.clients.ReadWindow(ReadWindowRequest{
		After:      &after,
		Limit:      2,
		Scan:       10,
		Filter:     func(Message) (bool, error) { return true, nil },
		FacetMatch: sel,
		Facets:     f.clients.FacetsFor,
	})
	require.NoError(t, err)

	assert.Equal(t, []uint64{1, 3}, covCMessageSeqs(result.Items))
	assert.True(t, result.Truncated)
	assert.Equal(t, uint64(3), result.NextSeq)
	assert.Equal(t, 10, result.Scanned)
	// five error records are in the scanned window: their levels and services
	// are counted even though the page only holds two
	assert.Equal(t, map[string]map[string]int{
		"Level":   {"error": 5},
		"Service": {"api": 3, "web": 2},
	}, result.Facets)
}

func TestReadWindowAfterPropagatesFilterErrors(t *testing.T) {
	f := facetFixture(t, 3)
	boom := errors.New("boom")

	after := uint64(0)
	_, err := f.clients.ReadWindow(ReadWindowRequest{
		After: &after,
		Limit: 10,
		Filter: func(Message) (bool, error) {
			return true, boom
		},
	})

	require.ErrorIs(t, err, boom)
}

// A facet selection over a tail read is applied to rows, and the byte cap
// still bounds the returned page.
func TestReadWindowTailSelectionHonoursTheByteCap(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)
	base := int64(1700000000000)

	for i := 0; i < 3; i++ {
		f.ch <- Message{
			Id:      fmt.Sprint(i),
			Content: strings.Repeat("x", 100),
			Mtype:   MessageTypeStdout,
			Ts:      base + int64(i),
			Facets:  []Facet{{Name: "Level", Value: "error"}},
		}
	}
	waitForTotal(t, f.clients, 3)

	sel := f.clients.compileFacetMatch(map[string]map[string]bool{"Level": {"error": true}})
	result, err := f.clients.ReadWindow(ReadWindowRequest{
		Limit: 10, Bytes: 150, FacetMatch: sel,
	})
	require.NoError(t, err)

	require.Len(t, result.Items, 1)
	assert.True(t, result.Truncated)
}

// The tail reads after a layout change count the recomputed facets from the
// memo instead of materialising the row's facets again.
func TestReadWindowTailFacetsReadTheMemo(t *testing.T) {
	f := facetFixture(t, 4)
	reloadUppercaseLevelLayout(t, f)
	// the facet count recomputes and memoises the stale rows
	f.facetsOf(t, url.Values{})

	result, err := f.clients.ReadWindow(ReadWindowRequest{Limit: 4, Facets: f.clients.FacetsFor})
	require.NoError(t, err)

	assert.Equal(t, map[string]map[string]int{
		"Level": {"ERROR": 2, "INFO": 2},
	}, result.Facets)
}

func TestWindowedTailBoundedByTimeWindow(t *testing.T) {
	assert.Empty(t, windowedTail(nil, ReadWindowRequest{FromTs: 100}, 0))

	rows := []Row{{Seq: 1, Ts: 10}, {Seq: 2, Ts: 20}}
	kept := windowedTail(rows, ReadWindowRequest{FromTs: 15}, 5)

	require.Len(t, kept, 1)
	assert.Equal(t, uint64(2), kept[0].Seq)
}

func TestTailRowsStopsAtTheWindowAndTheRing(t *testing.T) {
	clients := readWindowFixture(t, 5)
	base := int64(1700000000000)

	clients.ringMu.RLock()
	outside := clients.tailRows(0, 5, 10, ReadWindowRequest{FromTs: base + 2, ToTs: base + 3})
	past := clients.tailRows(0, 8, 10, ReadWindowRequest{})
	clients.ringMu.RUnlock()

	assert.Equal(t, []uint64{3, 4}, covCRowSeqs(outside))
	assert.Empty(t, past)
}

func TestApplyTailScanBoundsItsWalk(t *testing.T) {
	clients := readWindowFixture(t, 10)
	base := int64(1700000000000)

	// a budget stops the backward walk and marks the page truncated
	clients.ringMu.RLock()
	result, err := clients.applyTailScan(ReadWindowResult{}, ReadWindowRequest{Limit: 10}, 0, 10, 2)
	clients.ringMu.RUnlock()
	require.NoError(t, err)
	assert.Equal(t, []uint64{9, 10}, covCMessageSeqs(result.Items))
	assert.True(t, result.Truncated)
	assert.Equal(t, 2, result.Scanned)

	// the time window is checked per row even when the slice is not narrowed
	clients.ringMu.RLock()
	result, err = clients.applyTailScan(ReadWindowResult{}, ReadWindowRequest{
		Limit: 10, FromTs: base + 5, ToTs: base + 7,
	}, 0, 10, 0)
	clients.ringMu.RUnlock()
	require.NoError(t, err)
	assert.Equal(t, []uint64{6, 7, 8}, covCMessageSeqs(result.Items))

	// a slice that reaches past the ring simply stops
	clients.ringMu.RLock()
	result, err = clients.applyTailScan(ReadWindowResult{}, ReadWindowRequest{Limit: 10}, 0, 15, 0)
	clients.ringMu.RUnlock()
	require.NoError(t, err)
	assert.Empty(t, result.Items)

	// a negative budget is no budget at all, not a negative slice capacity
	clients.ringMu.RLock()
	result, err = clients.applyTailScan(ReadWindowResult{}, ReadWindowRequest{Limit: 10}, 0, 2, -1)
	clients.ringMu.RUnlock()
	require.NoError(t, err)
	assert.Len(t, result.Items, 2)
}

func TestApplyTailScanCapsItsPageHint(t *testing.T) {
	clients := readWindowFixture(t, 3)

	clients.ringMu.RLock()
	result, err := clients.applyTailScan(ReadWindowResult{}, ReadWindowRequest{
		Facets: func(Message) []Facet { return nil },
	}, 0, 3, 5000)
	clients.ringMu.RUnlock()

	require.NoError(t, err)
	assert.Len(t, result.Items, 3)
}

func TestApplyReadFilterSkipsRecordsOutsideTheWindow(t *testing.T) {
	out, err := (&ClientsStruct{}).applyReadFilter(ReadWindowResult{}, []Message{
		{Seq: 1, Ts: 5},
		{Seq: 2, Ts: 15},
	}, ReadWindowRequest{FromTs: 10, Limit: 10})
	require.NoError(t, err)

	assert.Equal(t, []uint64{2}, covCMessageSeqs(out.Items))
	assert.Equal(t, 1, out.Scanned)
}

func TestApplyTailFilterSkipsRecordsOutsideTheWindow(t *testing.T) {
	out, err := (&ClientsStruct{}).applyTailFilter(ReadWindowResult{}, []Message{
		{Seq: 1, Ts: 5},
		{Seq: 2, Ts: 15},
	}, ReadWindowRequest{FromTs: 10, Limit: 10})
	require.NoError(t, err)

	assert.Equal(t, []uint64{2}, covCMessageSeqs(out.Items))
	assert.Equal(t, 1, out.Scanned)
}

func TestMergeNameCountsFoldsIntoNames(t *testing.T) {
	f := facetFixture(t, 2)

	f.clients.ringMu.RLock()
	id := f.clients.facets.nameIds["Level"]
	byName := make([]map[string]int, int(id)+2)
	byName[int(id)] = map[string]int{"error": 1}
	byName[len(byName)-1] = map[string]int{} // an empty entry is skipped
	counts := map[string]map[string]int{"Level": {"error": 5}}
	f.clients.mergeNameCounts(&counts, byName)
	f.clients.ringMu.RUnlock()

	assert.Equal(t, map[string]int{"error": 6}, counts["Level"])

	// without existing counts the merge creates the entry
	var empty map[string]map[string]int
	f.clients.ringMu.RLock()
	f.clients.mergeNameCounts(&empty, byName)
	f.clients.ringMu.RUnlock()

	assert.Equal(t, map[string]int{"error": 1}, empty["Level"])
}
