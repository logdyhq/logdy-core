package ring

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetLimitsTrimsAndWidens(t *testing.T) {
	b := NewBuffer[grpElem](100, 0, nil)
	for i := 0; i < 50; i++ {
		b.Push(grpElem{id: i})
	}
	assert.Equal(t, 50, b.Len())

	// lowering trims the oldest immediately
	b.SetLimits(20, 0)
	assert.Equal(t, 20, b.Len())
	items := collect(b)
	assert.Equal(t, 30, items[0].id, "the oldest records went")

	// raising only widens what future pushes use
	b.SetLimits(1000, 0)
	assert.Equal(t, 20, b.Len())
	for i := 50; i < 60; i++ {
		b.Push(grpElem{id: i})
	}
	assert.Equal(t, 30, b.Len())

	limItems, limBytes := b.Limits()
	assert.Equal(t, 1000, limItems)
	assert.Equal(t, int64(0), limBytes)
}

// Raising the cap past the backing reservation: the live rows move into the
// new storage in order, with the head reset.
func TestRehomeKeepsOrder(t *testing.T) {
	b := NewBuffer[grpElem](50, 0, nil)
	for i := 0; i < 30; i++ {
		b.Push(grpElem{id: i})
	}
	b.SetLimits(10, 0) // evicts the front, head > 0

	bigger := make([]grpElem, 0, 1000)
	b.Rehome(bigger)

	items := collect(b)
	require.Len(t, items, 10)
	assert.Equal(t, 20, items[0].id, "the oldest live row after the new storage")
	assert.Equal(t, 29, items[len(items)-1].id, "the newest row stays last")

	// the new storage carries far more than the old reservation
	b.SetLimits(500, 0)
	for i := 30; i < 500; i++ {
		b.Push(grpElem{id: i})
	}
	assert.Equal(t, 480, b.Len())
}
