package http

import (
	"fmt"
	"testing"

	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadWindowAroundOnAnEmptyBuffer(t *testing.T) {
	clients := NewClientsWithBuffer(make(chan Message, 1), 10, 0)

	around := uint64(5)
	result, err := clients.ReadWindow(ReadWindowRequest{Around: &around, Before: 2, AfterCount: 2})
	require.NoError(t, err)

	assert.Empty(t, result.Items)
	assert.Equal(t, 0, result.Scanned)
}

func TestReadWindowAroundBeyondTheEndReturnsTheNewest(t *testing.T) {
	clients := readWindowFixture(t, 5)

	around := uint64(999)
	result, err := clients.ReadWindow(ReadWindowRequest{Around: &around, Before: 1, AfterCount: 1})
	require.NoError(t, err)

	require.NotEmpty(t, result.Items)
	assert.Equal(t, uint64(5), result.Items[len(result.Items)-1].Seq)
}

func TestReadWindowTailByteCapTruncates(t *testing.T) {
	ch := make(chan Message, 8)
	clients := NewClientsWithBuffer(ch, 100, 0)

	for i := 0; i < 5; i++ {
		line := fmt.Sprintf("%03d-%s", i, "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx")
		ch <- Message{Id: line, Content: line, JsonContent: []byte(`"` + line + `"`), IsJson: true}
	}
	waitForTotal(t, clients, 5)

	result, err := clients.ReadWindow(ReadWindowRequest{Limit: 5, Bytes: 50})
	require.NoError(t, err)

	assert.Len(t, result.Items, 1)
	assert.True(t, result.Truncated)
}

func TestReadWindowTailWithFilterAndByteCap(t *testing.T) {
	clients := readWindowFixture(t, 5)

	result, err := clients.ReadWindow(ReadWindowRequest{
		Limit: 5,
		Bytes: 10,
		Filter: func(Message) (bool, error) {
			return true, nil
		},
	})
	require.NoError(t, err)

	assert.Len(t, result.Items, 1)
	assert.True(t, result.Truncated)
}

func TestReadWindowAfterWithLimitTruncates(t *testing.T) {
	clients := readWindowFixture(t, 10)

	after := uint64(1)
	result, err := clients.ReadWindow(ReadWindowRequest{After: &after, Limit: 2})
	require.NoError(t, err)

	assert.Len(t, result.Items, 2)
	assert.True(t, result.Truncated)
}

func TestReadWindowFilterErrorStopsTheRead(t *testing.T) {
	clients := readWindowFixture(t, 3)

	_, err := clients.ReadWindow(ReadWindowRequest{
		Limit: 3,
		Filter: func(Message) (bool, error) {
			return false, fmt.Errorf("boom")
		},
	})

	require.Error(t, err)
}

func TestReadWindowAlreadyAtTheEnd(t *testing.T) {
	clients := readWindowFixture(t, 3)

	after := uint64(3)
	result, err := clients.ReadWindow(ReadWindowRequest{After: &after, Limit: 5})
	require.NoError(t, err)

	assert.Empty(t, result.Items)
	assert.False(t, result.Truncated)
	assert.Equal(t, uint64(0), result.NextSeq)
}

func TestReadWindowWithNoLimitsReturnsNothing(t *testing.T) {
	clients := readWindowFixture(t, 3)

	result, err := clients.ReadWindow(ReadWindowRequest{})
	require.NoError(t, err)

	assert.Empty(t, result.Items)
	assert.False(t, result.Truncated)
}
