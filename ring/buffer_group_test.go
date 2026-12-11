package ring

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type grpElem struct {
	group string
	id    int
}

func groupOf(e grpElem) string { return e.group }

// collect returns the retained elements oldest-first.
func collect(b *Buffer[grpElem]) []grpElem {
	out := make([]grpElem, 0, b.Len())
	b.Range(func(e grpElem, _ int) bool {
		out = append(out, e)
		return false
	})
	return out
}

// A chatty group rotates its own tail; other groups' records stay.
func TestGroupLimitChattySourceProtectsOthers(t *testing.T) {
	b := NewBuffer[grpElem](10, 0, nil)
	b.SetGroupLimit(groupOf, 0.5, 0) // quota: 5 per group

	for i := 0; i < 5; i++ {
		b.Push(grpElem{group: "keep", id: i})
	}
	for i := 0; i < 25; i++ {
		b.Push(grpElem{group: "chat", id: i})
	}

	items := collect(b)
	require.Len(t, items, 10, "buffer stays at its cap")

	var keep, chat []grpElem
	for _, e := range items {
		switch e.group {
		case "keep":
			keep = append(keep, e)
		case "chat":
			chat = append(chat, e)
		}
	}

	assert.Len(t, keep, 5, "the quiet source's records survive the chatty flood")
	for i, e := range keep {
		assert.Equal(t, i, e.id, "keep records stay in order and complete")
	}
	assert.LessOrEqual(t, len(chat), 5, "the chatty source is held to its quota")
	// The chatty source keeps its NEWEST records: id 25 just arrived.
	assert.Equal(t, 24, chat[len(chat)-1].id)
}

// When the quiet source pushes back in, the chatty source shrinks rather than
// the quiet source losing history.
func TestGroupLimitQuietSourceRegainsShare(t *testing.T) {
	b := NewBuffer[grpElem](10, 0, nil)
	b.SetGroupLimit(groupOf, 0.5, 0)

	for i := 0; i < 30; i++ {
		b.Push(grpElem{group: "chat", id: i})
	}
	// Buffer is now all chat (alone it fills the buffer; quota only binds
	// during eviction).
	assert.Len(t, collect(b), 10)

	for i := 0; i < 5; i++ {
		b.Push(grpElem{group: "keep", id: i})
	}

	var keep, chat int
	for _, e := range collect(b) {
		if e.group == "keep" {
			keep++
		} else {
			chat++
		}
	}
	assert.Equal(t, 5, keep, "every quiet record is retained")
	assert.Equal(t, 5, chat, "the chatty source gave up its share")
}

// Group eviction in the middle must preserve the order of the rest.
func TestGroupLimitPreservesOrder(t *testing.T) {
	b := NewBuffer[grpElem](6, 0, nil)
	b.SetGroupLimit(groupOf, 0.5, 0) // quota: 3

	// Interleave so a group's oldest element is not at the front.
	b.Push(grpElem{group: "a", id: 0})
	b.Push(grpElem{group: "b", id: 1})
	b.Push(grpElem{group: "a", id: 2})
	b.Push(grpElem{group: "b", id: 3})
	b.Push(grpElem{group: "a", id: 4})
	b.Push(grpElem{group: "b", id: 5})

	// a is at quota (3): this push self-evicts a's oldest (id 0, the front).
	b.Push(grpElem{group: "a", id: 6})
	// a is at quota again: a's oldest is now id 2, a MIDDLE hole.
	b.Push(grpElem{group: "a", id: 7})

	items := collect(b)
	ids := make([]string, 0, len(items))
	for _, e := range items {
		ids = append(ids, fmt.Sprintf("%s%d", e.group, e.id))
	}
	assert.Equal(t, []string{"b1", "b3", "a4", "b5", "a6", "a7"}, ids,
		"middle eviction preserves the order of everything else")
	assert.Equal(t, uint64(2), b.Dropped())
}

// Ungrouped elements are never quota-limited and never scan targets.
func TestGroupLimitUngrouped(t *testing.T) {
	b := NewBuffer[grpElem](4, 0, nil)
	b.SetGroupLimit(groupOf, 0.5, 0) // quota: 2

	for i := 0; i < 10; i++ {
		b.Push(grpElem{group: "", id: i})
	}
	items := collect(b)
	require.Len(t, items, 4)
	for i, e := range items {
		assert.Equal(t, 6+i, e.id, "ungrouped elements use plain FIFO eviction")
	}
}

// The byte budget still applies, and the group policy picks what goes.
func TestGroupLimitWithByteBudget(t *testing.T) {
	weigh := func(e grpElem) int64 {
		if e.id%2 == 0 {
			return 10
		}
		return 1
	}
	b := NewBuffer[grpElem](100, 40, weigh)
	b.SetGroupLimit(groupOf, 0.5, 0)

	for i := 0; i < 20; i++ {
		b.Push(grpElem{group: "chat", id: i})
	}
	// Over-quota chat pushes evicted chat's own heavy records first.
	for _, e := range collect(b) {
		assert.Equal(t, "chat", e.group)
	}
	assert.LessOrEqual(t, b.Bytes(), int64(40))

	b.Push(grpElem{group: "keep", id: 100})
	var hasKeep bool
	for _, e := range collect(b) {
		if e.group == "keep" {
			hasKeep = true
		}
	}
	assert.True(t, hasKeep, "the new quiet record is retained while chat gives way")
}

// Defaults: share out of range falls back to 0.5, and quota never drops below 1.
func TestGroupLimitDefaults(t *testing.T) {
	b := NewBuffer[grpElem](4, 0, nil)
	b.SetGroupLimit(groupOf, -3, 0)
	assert.InDelta(t, 0.5, b.maxShare, 0.001)

	b2 := NewBuffer[grpElem](3, 0, nil)
	b2.SetGroupLimit(groupOf, 0.01, 0)
	assert.Equal(t, 1, b2.groupQuota(), "quota floors at 1")

	b3 := NewBuffer[grpElem](0, 0, nil) // unbounded
	b3.SetGroupLimit(groupOf, 0.5, 0)
	assert.Equal(t, 0, b3.groupQuota(), "no item bound means no quota")
}

// Without SetGroupLimit nothing changes: plain FIFO.
func TestNoGroupPlainFIFO(t *testing.T) {
	b := NewBuffer[grpElem](3, 0, nil)
	for i := 0; i < 5; i++ {
		b.Push(grpElem{group: "x", id: i})
	}
	items := collect(b)
	require.Len(t, items, 3)
	assert.Equal(t, 2, items[0].id)
	assert.Equal(t, 4, items[2].id)
}

// The absolute cap wins over the share: a big buffer cannot give one source
// more slots than the policy says.
func TestGroupAbsoluteCap(t *testing.T) {
	b := NewBuffer[grpElem](1000, 0, nil)
	b.SetGroupLimit(groupOf, 0.5, 20) // share would allow 500

	for i := 0; i < 100; i++ {
		b.Push(grpElem{group: "chat", id: i})
	}

	items := collect(b)
	assert.Len(t, items, 20, "the absolute cap holds")
	assert.Equal(t, 80, items[0].id, "the newest 20 survive")
	assert.Equal(t, 99, items[19].id)
}

// Stopping a source removes its lines from the buffer instead of leaving
// them behind the wanted ones.
func TestRemoveGroup(t *testing.T) {
	b := NewBuffer[grpElem](100, 0, nil)
	b.SetGroupLimit(groupOf, 0.5, 0)

	for i := 0; i < 10; i++ {
		b.Push(grpElem{group: "pm2", id: i})
		b.Push(grpElem{group: "keep", id: i})
	}
	// two ungrouped records are never purge targets
	b.Push(grpElem{group: "", id: 100})

	removed := b.RemoveGroup("pm2")
	assert.Equal(t, 10, removed)

	items := collect(b)
	assert.Len(t, items, 11, "the other group and the ungrouped records stay")
	for _, e := range items {
		assert.NotEqual(t, "pm2", e.group)
	}
	// order of the survivors is preserved
	assert.Equal(t, "keep", items[0].group)
	assert.Equal(t, 0, items[0].id)
	assert.Equal(t, "", items[10].group)

	// nothing left of the group: a second call is a no-op
	assert.Equal(t, 0, b.RemoveGroup("pm2"))
	assert.Equal(t, uint64(0), b.Dropped(), "removal on purpose is not a drop")
}
