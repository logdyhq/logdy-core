package ring

import (
	"fmt"
	"math/rand"
	"testing"
)

// Reproduction from #29: filling the queue and popping a single element made
// Size() report capacity+1 because the wrapped gap was subtracted instead of
// added.
func TestSizeAfterPopFromFullQueue(t *testing.T) {
	const capacity = 5

	r := NewRingQueue[int](capacity)
	for i := 0; i < capacity; i++ {
		if err := r.Push(i); err != nil {
			t.Fatalf("unexpected push error: %v", err)
		}
	}

	if size := r.Size(); size != capacity {
		t.Fatalf("expected a full queue to report %d, got %d", capacity, size)
	}

	if _, err := r.Pop(); err != nil {
		t.Fatalf("unexpected pop error: %v", err)
	}

	if size := r.Size(); size != capacity-1 {
		t.Fatalf("expected size %d after popping from a full queue, got %d", capacity-1, size)
	}

	for expected := capacity - 2; expected >= 0; expected-- {
		if _, err := r.Pop(); err != nil {
			t.Fatalf("unexpected pop error: %v", err)
		}
		if size := r.Size(); size != expected {
			t.Fatalf("expected size %d, got %d", expected, size)
		}
	}
}

// Size() must always stay within [0, capacity], whatever the push/pop mix is.
func TestSizeStaysWithinBounds(t *testing.T) {
	const capacity = 4

	r := NewRingQueue[int](capacity)

	steps := []func(){
		func() { _ = r.Push(1) },
		func() { _ = r.Push(2) },
		func() { _ = r.Push(3) },
		func() { _ = r.Push(4) },
		func() { _, _ = r.Pop() },
		func() { _ = r.PushSafe(5) },
		func() { _ = r.PushSafe(6) },
		func() { _, _ = r.Pop() },
		func() { _ = r.PushSafe(7) },
	}

	for step, op := range steps {
		op()

		size := r.Size()
		if size < 0 || size > capacity {
			t.Fatalf("step %d: size %d outside of [0, %d]", step, size, capacity)
		}
	}
}

func TestPeekIdxRejectsElementsNotYetAvailable(t *testing.T) {
	r := NewRingQueue[int](10)
	for i := 0; i < 3; i++ {
		_ = r.Push(i)
	}

	if v, err := r.PeekIdx(2); err != nil || v != 2 {
		t.Fatalf("expected element 2, got %v/%v", v, err)
	}

	if _, err := r.PeekIdx(3); err == nil {
		t.Fatal("expected an error for an element that was never pushed")
	}
}

func TestPeekSliceBounds(t *testing.T) {
	r := NewRingQueue[int](5)
	for i := 0; i < 3; i++ {
		_ = r.Push(i)
	}

	if _, err := r.PeekSlice(-1); err == nil {
		t.Fatal("expected an error for a negative start index")
	}

	// start index past the current size must not panic on a negative slice size
	if _, err := r.PeekSlice(4); err == nil {
		t.Fatal("expected an error when the start index is past the size")
	}

	if slice, err := r.PeekSlice(3); err != nil || len(slice) != 0 {
		t.Fatalf("expected an empty slice at the end of the queue, got %v/%v", slice, err)
	}

	slice, err := r.PeekSlice(1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !eqSlices(slice, []int{1, 2}) {
		t.Fatalf("expected [1 2], got %v", slice)
	}
}

// referenceQueue is a deliberately naive FIFO used as the oracle for the ring
// implementation.
type referenceQueue struct {
	capacity int
	data     []int
}

func (q *referenceQueue) push(v int) bool {
	if len(q.data) >= q.capacity {
		return false
	}
	q.data = append(q.data, v)
	return true
}

func (q *referenceQueue) pushSafe(v int) {
	if len(q.data) >= q.capacity {
		q.data = q.data[1:]
	}
	q.data = append(q.data, v)
}

func (q *referenceQueue) pop() (int, bool) {
	if len(q.data) == 0 {
		return 0, false
	}
	v := q.data[0]
	q.data = q.data[1:]
	return v, true
}

// TestAgainstReferenceQueue runs a deterministic pseudo-random sequence of
// operations and compares every observable of the ring with the reference
// implementation. The seed is fixed so failures are reproducible; the fuzz
// target below explores the same invariants with arbitrary inputs.
func TestAgainstReferenceQueue(t *testing.T) {
	runAgainstReference(t, 0, nil)
}

func TestAgainstReferenceQueueWithSeeds(t *testing.T) {
	for seed := int64(1); seed <= 50; seed++ {
		runAgainstReference(t, seed, nil)
	}
}

func runAgainstReference(t *testing.T, seed int64, schedule []byte) {
	t.Helper()

	rng := rand.New(rand.NewSource(seed))
	capacity := 1 + rng.Intn(8)
	if len(schedule) > 0 {
		capacity = 1 + int(schedule[0])%8
	}

	rq := NewRingQueue[int](int64(capacity))
	ref := &referenceQueue{capacity: capacity}

	steps := 200
	if len(schedule) > 0 {
		steps = len(schedule)
	}

	nextValue := 0
	for step := 0; step < steps; step++ {
		var op byte
		if len(schedule) > 0 {
			op = schedule[(step)%len(schedule)]
		} else {
			op = byte(rng.Intn(3))
		}

		switch op % 3 {
		case 0:
			nextValue++
			pushed := ref.push(nextValue)
			err := rq.Push(nextValue)
			if (err == nil) != pushed {
				t.Fatalf("step %d: push result mismatch, ring err=%v reference pushed=%v", step, err, pushed)
			}
		case 1:
			nextValue++
			ref.pushSafe(nextValue)
			if err := rq.PushSafe(nextValue); err != nil {
				t.Fatalf("step %d: PushSafe returned %v", step, err)
			}
		case 2:
			refValue, ok := ref.pop()
			ringValue, err := rq.Pop()
			if (err == nil) != ok {
				t.Fatalf("step %d: pop result mismatch, ring err=%v reference ok=%v", step, err, ok)
			}
			if ok && refValue != ringValue {
				t.Fatalf("step %d: expected pop %d, got %d", step, refValue, ringValue)
			}
		}

		assertMatchesReference(t, rq, ref, step)
	}
}

func assertMatchesReference(t *testing.T, r *RingQueue[int], ref *referenceQueue, step int) {
	t.Helper()

	if got, want := r.Size(), len(ref.data); got != want {
		t.Fatalf("step %d: size mismatch, expected %d, got %d", step, want, got)
	}

	if got, want := r.IsFull(), len(ref.data) == ref.capacity; got != want {
		t.Fatalf("step %d: isFull mismatch, expected %v, got %v", step, want, got)
	}

	if len(ref.data) == 0 {
		if _, err := r.Peek(); err == nil {
			t.Fatalf("step %d: expected an error peeking an empty queue", step)
		}
	} else if got, err := r.Peek(); err != nil || got != ref.data[0] {
		t.Fatalf("step %d: peek mismatch, expected %d, got %d (%v)", step, ref.data[0], got, err)
	}

	pushed := []int{}
	r.Scan(func(elem int, idx int) bool {
		pushed = append(pushed, elem)
		return false
	})
	if !eqSlices(pushed, ref.data) {
		t.Fatalf("step %d: scan mismatch, expected %v, got %v", step, ref.data, pushed)
	}

	slice, err := r.PeekSlice(0)
	if err != nil {
		t.Fatalf("step %d: unexpected PeekSlice error: %v", step, err)
	}
	if !eqSlices(slice, ref.data) {
		t.Fatalf("step %d: peek slice mismatch, expected %v, got %v", step, ref.data, slice)
	}

	for idx := range ref.data {
		if got, err := r.PeekIdx(idx); err != nil || got != ref.data[idx] {
			t.Fatalf("step %d: index %d mismatch, expected %d, got %d (%v)", step, idx, ref.data[idx], got, err)
		}
	}
}

func FuzzRingQueueAgainstReference(f *testing.F) {
	f.Add([]byte{0, 0, 0, 2, 0, 1, 2})
	f.Add([]byte{3, 0, 0, 0, 0, 2, 0, 2})
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, schedule []byte) {
		if len(schedule) > 512 {
			schedule = schedule[:512]
		}
		runAgainstReference(t, 0, schedule)
	})
}

// Guards the String() representation against accidental Size() coupling.
func TestStringAfterWrap(t *testing.T) {
	r := NewRingQueue[int](3)
	_ = r.Push(1)
	_ = r.PushSafe(2)
	_ = r.PushSafe(3)
	_ = r.PushSafe(4)

	if got, want := fmt.Sprint(r), "[RRQ full:true size:3 start:1 end:1 data:[4 2 3]]"; got != want {
		t.Fatalf("unexpected string representation, expected %s, got %s", want, got)
	}
}
