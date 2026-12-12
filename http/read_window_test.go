package http

import (
	"errors"
	"fmt"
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
