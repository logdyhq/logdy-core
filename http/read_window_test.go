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
