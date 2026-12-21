package ring

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewBufferWithItems(t *testing.T) {
	t.Run("nil items are allocated from the limits", func(t *testing.T) {
		b := NewBufferWithItems[int](nil, -5, 0, nil)
		assert.Equal(t, 0, cap(b.items))
		items, bytes := b.Limits()
		assert.Equal(t, 0, items)
		assert.Equal(t, int64(0), bytes)

		b.Push(1)
		b.Push(2)
		assert.Equal(t, 2, b.Len(), "the clamped item limit is unbounded")
	})

	t.Run("nil items keep the preallocation bounded", func(t *testing.T) {
		b := NewBufferWithItems[int](nil, 10_000, 0, nil)
		assert.Equal(t, 4096, cap(b.items))
		items, _ := b.Limits()
		assert.Equal(t, 10_000, items)

		small := NewBufferWithItems[int](nil, 10, 0, nil)
		assert.Equal(t, 10, cap(small.items))
	})

	t.Run("a caller slice supplies the backing storage", func(t *testing.T) {
		storage := make([]int, 0, 3)
		b := NewBufferWithItems(storage, 2, 10, func(int) int64 { return 1 })
		assert.Equal(t, 3, cap(b.items), "the caller's capacity is preserved")

		b.Push(1)
		b.Push(2)
		b.Push(3)
		assert.Equal(t, 2, b.Len())
		assert.Equal(t, int64(2), b.Bytes())
		got := b.Slice(0, -1)
		assert.Equal(t, []int{2, 3}, got)
	})
}

func TestBufferSetLimitsNegativeMeansUnbounded(t *testing.T) {
	b := NewBuffer[int](2, 0, nil)
	b.Push(1)
	b.Push(2)
	b.Push(3)
	require.Equal(t, 2, b.Len())

	b.SetLimits(-1, -1)
	items, bytes := b.Limits()
	assert.Equal(t, 0, items)
	assert.Equal(t, int64(0), bytes)
	assert.Equal(t, 2, b.Len(), "negative limits do not trim")

	b.Push(4)
	b.Push(5)
	assert.Equal(t, 4, b.Len(), "the new limits are unbounded")
}

func TestBufferClearResetsGroupsAndCounts(t *testing.T) {
	b := NewBuffer[grpElem](10, 0, nil)
	b.SetGroupLimit(groupOf, 0.5, 0)
	for i := 0; i < 3; i++ {
		b.Push(grpElem{group: "a", id: i})
	}
	require.Equal(t, 3, b.groups["a"])

	b.Clear()

	assert.Empty(t, b.groups, "the group counts are forgotten")
	assert.Equal(t, 0, b.Len())
	assert.Equal(t, uint64(0), b.Dropped())
}

func TestBufferRehomeRejectsTooSmallStorage(t *testing.T) {
	b := NewBuffer[int](10, 0, nil)
	for i := 0; i < 3; i++ {
		b.Push(i)
	}

	b.Rehome(make([]int, 0, 2))

	got := b.Slice(0, -1)
	assert.Equal(t, []int{0, 1, 2}, got, "the buffer keeps its current storage")
}

func TestBufferRemoveGroupWithoutGroupingAndWithOnEvict(t *testing.T) {
	plain := NewBuffer[grpElem](10, 0, nil)
	plain.Push(grpElem{group: "a", id: 1})
	assert.Equal(t, 0, plain.RemoveGroup("a"), "without grouping there is nothing to remove")

	b := NewBuffer[grpElem](10, 0, nil)
	b.SetGroupLimit(groupOf, 0.5, 0)
	var evicted []int
	b.SetOnEvict(func(e grpElem) { evicted = append(evicted, e.id) })
	b.Push(grpElem{group: "pm2", id: 1})
	b.Push(grpElem{group: "keep", id: 2})
	b.Push(grpElem{group: "pm2", id: 3})

	assert.Equal(t, 2, b.RemoveGroup("pm2"))
	assert.Equal(t, []int{1, 3}, evicted, "removed elements are reported to the owner")
	got := collect(b)
	require.Len(t, got, 1)
	assert.Equal(t, 2, got[0].id)
}

func TestBufferEvictionReportsThroughOnEvict(t *testing.T) {
	t.Run("capacity eviction", func(t *testing.T) {
		b := NewBuffer[int](2, 0, nil)
		var evicted []int
		b.SetOnEvict(func(e int) { evicted = append(evicted, e) })
		for i := 1; i <= 4; i++ {
			b.Push(i)
		}
		assert.Equal(t, []int{1, 2}, evicted)
	})

	t.Run("group quota eviction", func(t *testing.T) {
		b := NewBuffer[grpElem](2, 0, nil)
		b.SetGroupLimit(groupOf, 0.5, 0) // quota: 1
		var evicted []int
		b.SetOnEvict(func(e grpElem) { evicted = append(evicted, e.id) })
		b.Push(grpElem{group: "chat", id: 0})
		b.Push(grpElem{group: "chat", id: 1})
		b.Push(grpElem{group: "chat", id: 2})
		assert.Equal(t, []int{0}, evicted)

		assert.False(t, b.evictGroupOldest("missing"), "a group with no elements cannot be evicted")
	})
}

func TestBufferSliceClampsAStartPastTheEnd(t *testing.T) {
	b := NewBuffer[int](10, 0, nil)
	for i := 0; i < 3; i++ {
		b.Push(i)
	}

	assert.Empty(t, b.Slice(9, 12))
	assert.Empty(t, b.Slice(9, -1))
	assert.Equal(t, []int{2}, b.Slice(2, 100))
}
