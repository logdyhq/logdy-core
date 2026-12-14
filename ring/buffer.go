package ring

// Buffer is a FIFO buffer bounded by both an item count and a byte budget.
//
// The byte budget is what keeps memory predictable: a ring bounded only by item
// count stores whatever the lines happen to weigh, so raising the count to keep
// a longer tail silently multiplies resident memory (large JSON lines cost
// hundreds of bytes each). Buffer evicts oldest-first until both limits fit, so
// the caller can promise a memory ceiling instead of a line ceiling.
//
// Index 0 is always the oldest retained element, the same convention
// RingQueue used, so callers that address elements by position keep working
// even as the window slides.
type Buffer[T any] struct {
	items    []T
	head     int
	onEvict  func(T)
	maxItems int
	maxBytes int64
	weigh    func(T) int64
	bytes    int64
	dropped  uint64

	// group, when set, names the tenant of an element ("nginx", "pm2", …) and
	// enables per-group eviction: an element whose group already holds more
	// than maxShare of the buffer evicts that group's own oldest elements
	// instead of the buffer's front, so a chatty source cannot push every
	// other source's history out of the window. An empty group name means
	// "ungrouped": never quota-limited, never a scan target.
	group       func(T) string
	maxShare    float64
	maxGroupCap int
	groups      map[string]int
}

// NewBufferWithItems is NewBuffer over a caller-provided backing slice: the
// owner reserves the memory (a mapped arena, a pooled block) and hands it
// over with len 0 and the capacity it may use.
func NewBufferWithItems[T any](items []T, maxItems int, maxBytes int64, weigh func(T) int64) *Buffer[T] {
	if maxItems < 0 {
		maxItems = 0
	}
	if items == nil {
		capacity := maxItems
		if capacity > 4096 {
			capacity = 4096
		}
		items = make([]T, 0, capacity)
	}

	return &Buffer[T]{
		items:    items[:0:cap(items)],
		maxItems: maxItems,
		maxBytes: maxBytes,
		weigh:    weigh,
	}
}

// NewBuffer creates a buffer that holds at most maxItems elements and maxBytes
// bytes as reported by weigh. A non-positive limit means "unbounded". weigh may
// be nil, in which case only the item limit applies.
func NewBuffer[T any](maxItems int, maxBytes int64, weigh func(T) int64) *Buffer[T] {
	if maxItems < 0 {
		maxItems = 0
	}

	capacity := maxItems
	if capacity > 4096 {
		// The item limit can be huge (--max-message-count defaults to 100k);
		// growing into it costs far less than committing to it up front.
		capacity = 4096
	}

	return &Buffer[T]{
		items:    make([]T, 0, capacity),
		maxItems: maxItems,
		maxBytes: maxBytes,
		weigh:    weigh,
	}
}

func (b *Buffer[T]) weight(elem T) int64 {
	if b.weigh == nil {
		return 0
	}
	return b.weigh(elem)
}

// SetGroupLimit enables per-group eviction. group names the tenant of each
// element ("" = ungrouped); maxShare is the fraction of maxItems a single
// group may hold before it starts evicting its own oldest elements instead of
// the buffer's front (0 or out of range means a default of 0.5). Must be
// called before the first Push.
func (b *Buffer[T]) SetGroupLimit(group func(T) string, maxShare float64, maxGroupCap int) {
	if maxShare <= 0 || maxShare > 1 {
		maxShare = 0.5
	}
	b.group = group
	b.maxShare = maxShare
	b.maxGroupCap = maxGroupCap
	b.groups = map[string]int{}
}

// groupQuota is the item count one group may hold before self-evicting.
// Zero when grouping is off or there is no item bound to enforce against.
func (b *Buffer[T]) groupQuota() int {
	if b.groups == nil || b.maxItems <= 0 {
		return 0
	}
	quota := int(float64(b.maxItems) * b.maxShare)
	if quota < 1 {
		quota = 1
	}
	if b.maxGroupCap > 0 && b.maxGroupCap < quota {
		quota = b.maxGroupCap
	}
	return quota
}

// Limits reports the buffer's current budgets (0 = unbounded).
// SetOnEvict registers a callback invoked for every element the buffer
// drops (capacity, quotas, removals). Owners use it to return per-element
// side allocations — a facet slot, say — to their pools.
func (b *Buffer[T]) SetOnEvict(fn func(T)) {
	b.onEvict = fn
}

func (b *Buffer[T]) Limits() (int, int64) {
	return b.maxItems, b.maxBytes
}

// SetLimits changes the budgets at runtime. Lowering trims the buffer down to
// the new budget immediately; raising only widens what future pushes use.
func (b *Buffer[T]) SetLimits(maxItems int, maxBytes int64) {
	if maxItems < 0 {
		maxItems = 0
	}
	if maxBytes < 0 {
		maxBytes = 0
	}

	b.maxItems = maxItems
	b.maxBytes = maxBytes

	// a smaller budget means the oldest records go now
	for b.Len() > 1 {
		overItems := b.maxItems > 0 && b.Len() > b.maxItems
		overBytes := b.maxBytes > 0 && b.bytes > b.maxBytes
		if !overItems && !overBytes {
			break
		}
		b.evictFront()
	}
	b.compact()
}

// Clear drops every element (reporting each through OnEvict, so owners
// release their side state) and forgets the group and byte accounting. The
// backing slice is kept: a reset is a fresh start, not a smaller buffer.
func (b *Buffer[T]) Clear() {
	for i := b.head; i < len(b.items); i++ {
		if b.onEvict != nil {
			b.onEvict(b.items[i])
		}
	}
	var zero T
	for i := range b.items {
		b.items[i] = zero
	}
	b.items = b.items[:0]
	b.head = 0
	b.bytes = 0
	b.dropped = 0
	for key := range b.groups {
		delete(b.groups, key)
	}
}

// Rehome moves the live elements into a new backing slice and resets the
// head. The owner uses it when storage outgrows its reservation (a mapped
// arena replaced by a larger one).
func (b *Buffer[T]) Rehome(items []T) {
	live := b.Len()
	if cap(items) < live {
		return
	}
	target := items[:live]
	copy(target, b.items[b.head:b.head+live])
	b.items = target
	b.head = 0
}

// RemoveGroup drops every element of a group and reports how many went. It is
// what "stop reading this source" means: the source's lines leave the buffer
// instead of lingering around the ones still wanted. Order of the rest is
// preserved; removed elements are not counted as dropped (they were removed
// on purpose, not evicted).
func (b *Buffer[T]) RemoveGroup(key string) int {
	if b.groups == nil {
		return 0
	}
	if _, ok := b.groups[key]; !ok {
		return 0
	}

	kept := make([]T, 0, b.Len())
	removed := 0
	for i := b.head; i < len(b.items); i++ {
		elem := b.items[i]
		if b.keyOf(elem) == key {
			b.bytes -= b.weight(elem)
			b.uncountKey(key)
			removed++
			if b.onEvict != nil {
				b.onEvict(elem)
			}
			continue
		}
		kept = append(kept, elem)
	}

	var zero T
	for i := range b.items {
		b.items[i] = zero
	}
	b.items = kept
	b.head = 0

	return removed
}

// keyOf returns the element's group, or "" when grouping is off.
func (b *Buffer[T]) keyOf(elem T) string {
	if b.group == nil {
		return ""
	}
	return b.group(elem)
}

// evictFront drops the oldest element.
func (b *Buffer[T]) evictFront() {
	var zero T
	elem := b.items[b.head]
	b.bytes -= b.weight(elem)
	b.items[b.head] = zero
	b.head++
	b.dropped++
	b.uncount(elem)
	if b.onEvict != nil {
		b.onEvict(elem)
	}
}

// evictGroupOldest drops the oldest element belonging to key, scanning from
// the front. The scan runs only for over-quota pushes of a dense group, where
// its oldest element sits close to the front, so it is short exactly when it
// happens. It reports whether anything was evicted; the caller falls back to
// the front when it finds nothing.
func (b *Buffer[T]) evictGroupOldest(key string) bool {
	for i := b.head; i < len(b.items); i++ {
		if b.keyOf(b.items[i]) != key {
			continue
		}
		var zero T
		elem := b.items[i]
		b.bytes -= b.weight(elem)
		b.items[i] = zero
		b.dropped++
		b.uncountKey(key)
		if b.onEvict != nil {
			b.onEvict(elem)
		}
		if i == b.head {
			b.head++
		} else {
			// Middle hole: remove it while preserving order.
			copy(b.items[i:], b.items[i+1:])
			b.items[len(b.items)-1] = zero
			b.items = b.items[:len(b.items)-1]
		}
		return true
	}
	return false
}

// uncount decrements the group count of an evicted element.
func (b *Buffer[T]) uncount(elem T) {
	b.uncountKey(b.keyOf(elem))
}

func (b *Buffer[T]) uncountKey(key string) {
	if b.groups == nil || key == "" {
		return
	}
	if n := b.groups[key]; n > 1 {
		b.groups[key] = n - 1
	} else {
		delete(b.groups, key)
	}
}

// Push appends an element and evicts from the front until the buffer fits. It
// reports how many elements were evicted. The most recent element is always
// kept, even when it alone exceeds maxBytes: dropping it would leave the
// buffer empty while the producer keeps pushing.
//
// With grouping on, eviction prefers the pushing element's own group once that
// group is over its quota: a chatty source rotates its own tail and leaves
// other sources' records alone. Otherwise the front goes, oldest-first, as
// without grouping.
func (b *Buffer[T]) Push(elem T) int {
	// slide before growing: the physical array drifts (head + live) between
	// compactions and append would double it past the working set — and a
	// doubled array never shrinks. A churning buffer at 500k rows kept a
	// 1M-slot array (80MB) for a 500k working set.
	if len(b.items) == cap(b.items) && b.head > 0 {
		b.compactFull()
	}
	b.items = append(b.items, elem)
	b.bytes += b.weight(elem)
	key := b.keyOf(elem)
	if b.groups != nil && key != "" {
		b.groups[key]++
	}

	// The absolute cap binds whether or not the buffer is full: "at most N
	// lines per source" is a hard limit, so an over-cap group rotates its own
	// tail immediately instead of waiting for buffer pressure.
	if b.maxGroupCap > 0 && key != "" {
		for b.groups[key] > b.maxGroupCap {
			if !b.evictGroupOldest(key) {
				break
			}
		}
	}

	quota := b.groupQuota()
	evicted := 0
	for b.Len() > 1 {
		overItems := b.maxItems > 0 && b.Len() > b.maxItems
		overBytes := b.maxBytes > 0 && b.bytes > b.maxBytes
		if !overItems && !overBytes {
			break
		}

		before := b.dropped
		if quota > 0 && key != "" && b.groups[key] > quota {
			// The pushing group is over quota: it rotates its own tail.
			if b.evictGroupOldest(key) {
				evicted += int(b.dropped - before)
				continue
			}
		}
		b.evictFront()
		evicted += int(b.dropped - before)
	}

	b.compact()

	return evicted
}

// compact reclaims the vacated front of the slice once it dominates the
// allocation, so a long-running buffer does not grow without bound.
// compactFull slides regardless of the drift ratio: used when the array is
// about to grow and the head is reclaimable.
func (b *Buffer[T]) compactFull() {
	if b.head == 0 {
		return
	}
	remaining := copy(b.items, b.items[b.head:])
	b.items = b.items[:remaining]
	b.head = 0
}

func (b *Buffer[T]) compact() {
	if b.head == 0 {
		return
	}
	if b.head < 64 || b.head*2 < len(b.items) {
		return
	}

	remaining := copy(b.items, b.items[b.head:])
	b.items = b.items[:remaining]
	b.head = 0
}

// Len is the number of elements currently retained.
func (b *Buffer[T]) Len() int {
	return len(b.items) - b.head
}

// Bytes is the accounted size of the retained elements.
func (b *Buffer[T]) Bytes() int64 {
	return b.bytes
}

// Dropped is the number of elements evicted since the buffer was created.
func (b *Buffer[T]) Dropped() uint64 {
	return b.dropped
}

// At returns the element at position i, counting from the oldest retained one.
func (b *Buffer[T]) At(i int) (T, bool) {
	var zero T
	if i < 0 || i >= b.Len() {
		return zero, false
	}
	return b.items[b.head+i], true
}

// Slice returns a copy of the elements in [from, to). A negative from is
// treated as 0, a negative to as "to the end", and both are clamped, so a
// caller asking for a stale window gets a shorter slice rather than an error.
func (b *Buffer[T]) Slice(from, to int) []T {
	size := b.Len()

	if from < 0 {
		from = 0
	}
	if to < 0 || to > size {
		to = size
	}
	if from > size {
		from = size
	}
	if from >= to {
		return []T{}
	}

	out := make([]T, to-from)
	copy(out, b.items[b.head+from:b.head+to])

	return out
}

// Range calls fn for every retained element, oldest first. Returning true stops
// the iteration.
func (b *Buffer[T]) Range(fn func(elem T, idx int) bool) {
	for i := 0; i < b.Len(); i++ {
		if fn(b.items[b.head+i], i) {
			return
		}
	}
}
