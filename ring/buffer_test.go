package ring

import (
	"fmt"
	"math/rand"
	"testing"
)

// referenceBuffer is the obvious implementation the byte-bounded buffer is
// checked against: append, then drop from the front until both limits fit.
type referenceBuffer struct {
	items    []string
	bytes    int64
	dropped  uint64
	maxItems int
	maxBytes int64
}

func (r *referenceBuffer) push(s string) {
	r.items = append(r.items, s)
	r.bytes += int64(len(s))

	for len(r.items) > 1 {
		overItems := r.maxItems > 0 && len(r.items) > r.maxItems
		overBytes := r.maxBytes > 0 && r.bytes > r.maxBytes
		if !overItems && !overBytes {
			break
		}

		r.bytes -= int64(len(r.items[0]))
		r.items = r.items[1:]
		r.dropped++
	}
}

func TestBufferEvictsByItemCount(t *testing.T) {
	b := NewBuffer[int](3, 0, nil)

	for i := 1; i <= 5; i++ {
		b.Push(i)
	}

	if got := b.Len(); got != 3 {
		t.Fatalf("Len = %d, want 3", got)
	}
	if got := b.Dropped(); got != 2 {
		t.Fatalf("Dropped = %d, want 2", got)
	}

	first, _ := b.At(0)
	last, _ := b.At(2)
	if first != 3 || last != 5 {
		t.Fatalf("window = [%d..%d], want [3..5]", first, last)
	}
}

func TestBufferEvictsByByteBudget(t *testing.T) {
	b := NewBuffer[string](100, 10, func(s string) int64 { return int64(len(s)) })

	b.Push("aaaa")
	b.Push("bbbb")
	if b.Len() != 2 {
		t.Fatalf("Len = %d, want 2 (8 bytes fit in 10)", b.Len())
	}

	b.Push("cccc")
	if got := b.Len(); got != 2 {
		t.Fatalf("Len = %d, want 2 after eviction", got)
	}
	if got := b.Bytes(); got != 8 {
		t.Fatalf("Bytes = %d, want 8", got)
	}
	if got := b.Dropped(); got != 1 {
		t.Fatalf("Dropped = %d, want 1", got)
	}

	first, _ := b.At(0)
	if first != "bbbb" {
		t.Fatalf("oldest = %q, want bbbb", first)
	}
}

// A single message larger than the whole budget must still be kept: dropping it
// would leave an empty buffer while the producer keeps pushing.
func TestBufferKeepsNewestWhenItExceedsTheBudget(t *testing.T) {
	b := NewBuffer[string](100, 5, func(s string) int64 { return int64(len(s)) })

	b.Push("0123456789")

	if got := b.Len(); got != 1 {
		t.Fatalf("Len = %d, want 1", got)
	}
	if got := b.Bytes(); got != 10 {
		t.Fatalf("Bytes = %d, want 10", got)
	}

	b.Push("ab")
	if got := b.Len(); got != 1 {
		t.Fatalf("Len = %d, want 1 after the oversized message is evicted", got)
	}
	only, _ := b.At(0)
	if only != "ab" {
		t.Fatalf("kept %q, want ab", only)
	}
}

func TestBufferAtAndSliceClamp(t *testing.T) {
	b := NewBuffer[int](10, 0, nil)
	for i := 0; i < 5; i++ {
		b.Push(i)
	}

	if _, ok := b.At(-1); ok {
		t.Fatal("At(-1) should not resolve")
	}
	if _, ok := b.At(5); ok {
		t.Fatal("At(5) should not resolve")
	}

	cases := []struct {
		from, to int
		want     []int
	}{
		{0, 5, []int{0, 1, 2, 3, 4}},
		{-3, 2, []int{0, 1}},
		{2, -1, []int{2, 3, 4}},
		{4, 100, []int{4}},
		{5, 99, []int{}},
		{3, 3, []int{}},
	}
	for _, c := range cases {
		got := b.Slice(c.from, c.to)
		if fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Fatalf("Slice(%d, %d) = %v, want %v", c.from, c.to, got, c.want)
		}
	}
}

func TestBufferUnboundedKeepsEverything(t *testing.T) {
	b := NewBuffer[int](0, 0, nil)
	for i := 0; i < 1000; i++ {
		b.Push(i)
	}

	if got := b.Len(); got != 1000 {
		t.Fatalf("Len = %d, want 1000", got)
	}
	if b.Dropped() != 0 {
		t.Fatalf("Dropped = %d, want 0", b.Dropped())
	}
}

// The buffer compacts its backing slice once the consumed front dominates; the
// indices callers use must survive that.
func TestBufferCompactionKeepsIndices(t *testing.T) {
	b := NewBuffer[int](50, 0, nil)

	for i := 0; i < 10_000; i++ {
		b.Push(i)
	}

	if got := b.Len(); got != 50 {
		t.Fatalf("Len = %d, want 50", got)
	}

	for i := 0; i < b.Len(); i++ {
		want := 10_000 - 50 + i
		got, ok := b.At(i)
		if !ok || got != want {
			t.Fatalf("At(%d) = %d (ok %v), want %d", i, got, ok, want)
		}
	}

	if got := b.Slice(0, -1); len(got) != 50 || got[0] != 9950 {
		t.Fatalf("Slice(0, -1) len %d first %d, want 50 and 9950", len(got), got[0])
	}
}

// Randomized differential test: the buffer must agree with the obvious
// implementation on length, accounted bytes, eviction count and contents.
func TestBufferMatchesReferenceModel(t *testing.T) {
	rnd := rand.New(rand.NewSource(20261209))

	itemLimits := []int{0, 1, 2, 7, 50}
	byteLimits := []int64{0, 1, 10, 64, 512}

	for round := 0; round < 40; round++ {
		maxItems := itemLimits[rnd.Intn(len(itemLimits))]
		maxBytes := byteLimits[rnd.Intn(len(byteLimits))]

		b := NewBuffer[string](maxItems, maxBytes, func(s string) int64 { return int64(len(s)) })
		ref := &referenceBuffer{maxItems: maxItems, maxBytes: maxBytes}

		for i := 0; i < 200; i++ {
			size := rnd.Intn(40) + 1
			item := fmt.Sprintf("%0*d", size, i)
			b.Push(item)
			ref.push(item)

			if b.Len() != len(ref.items) {
				t.Fatalf("round %d push %d: Len = %d, want %d", round, i, b.Len(), len(ref.items))
			}
			if b.Bytes() != ref.bytes {
				t.Fatalf("round %d push %d: Bytes = %d, want %d", round, i, b.Bytes(), ref.bytes)
			}
			if b.Dropped() != ref.dropped {
				t.Fatalf("round %d push %d: Dropped = %d, want %d", round, i, b.Dropped(), ref.dropped)
			}
		}

		got := b.Slice(0, -1)
		if len(got) != len(ref.items) {
			t.Fatalf("round %d: slice len %d, want %d", round, len(got), len(ref.items))
		}
		for i := range got {
			if got[i] != ref.items[i] {
				t.Fatalf("round %d index %d: got %q, want %q", round, i, got[i], ref.items[i])
			}
		}
	}
}

func BenchmarkBufferPush(b *testing.B) {
	buf := NewBuffer[string](100_000, 32<<20, func(s string) int64 { return int64(len(s)) + 96 })
	item := "{\"level\":\"info\",\"msg\":\"something happened here\",\"request_id\":\"abc\"}"

	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		buf.Push(item)
	}
}

func TestBufferRangeVisitsInOrderAndStops(t *testing.T) {
	b := NewBuffer[int](10, 0, nil)
	for i := 0; i < 5; i++ {
		b.Push(i)
	}

	var visited []int
	b.Range(func(elem int, idx int) bool {
		visited = append(visited, elem)
		return false
	})
	assertEqualInts(t, []int{0, 1, 2, 3, 4}, visited)

	visited = nil
	b.Range(func(elem int, idx int) bool {
		visited = append(visited, elem)
		return elem == 2
	})
	assertEqualInts(t, []int{0, 1, 2}, visited)
}

func TestBufferWithoutAWeigher(t *testing.T) {
	b := NewBuffer[string](10, 1024, nil)
	b.Push("anything")

	if got := b.Bytes(); got != 0 {
		t.Fatalf("Bytes = %d, want 0 without a weigher", got)
	}
	if got := b.Len(); got != 1 {
		t.Fatalf("Len = %d, want 1", got)
	}
}

func assertEqualInts(t *testing.T, want, got []int) {
	t.Helper()

	if len(want) != len(got) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if want[i] != got[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestNewBufferHandlesNegativeLimits(t *testing.T) {
	b := NewBuffer[int](-5, -10, nil)
	b.Push(1)
	b.Push(2)

	if got := b.Len(); got != 2 {
		t.Fatalf("Len = %d, want 2 (negative limits mean unbounded)", got)
	}
}

func TestNewBufferClampsThePreallocatedCapacity(t *testing.T) {
	b := NewBuffer[int](100_000, 0, nil)
	if got := cap(b.items); got > 4096 {
		t.Fatalf("preallocated capacity = %d, want at most 4096", got)
	}
}
