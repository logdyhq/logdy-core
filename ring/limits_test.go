package ring

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
