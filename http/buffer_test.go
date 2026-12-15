package http

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// waitForTotal waits until the delivery loop has buffered n messages. Polling
// Stats is O(1); polling Messages would copy the whole ring on every tick and
// starve the producer it is waiting for.
func waitForTotal(t testing.TB, c *ClientsStruct, n uint64) {
	t.Helper()

	require.Eventually(t, func() bool {
		return c.Stats().TotalCount >= n
	}, 10*time.Second, time.Millisecond, "timed out waiting for %d ingested messages", n)
}

func pushN(ch chan Message, n int, content string) {
	for i := 0; i < n; i++ {
		ch <- Message{Id: fmt.Sprintf("%d", i), Content: content}
	}
}

func TestClientsAssignsMonotonicSeq(t *testing.T) {
	ch := make(chan Message, 256)
	c := NewClients(ch, 1000)

	pushN(ch, 100, "line")
	msgs := waitForBuffered(t, c, 100, "")

	for i, m := range msgs {
		if m.Seq != uint64(i+1) {
			t.Fatalf("message %d has seq %d, want %d", i, m.Seq, i+1)
		}
	}

	w := c.Window()
	assert.Equal(t, uint64(1), w.FirstSeq)
	assert.Equal(t, uint64(100), w.LastSeq)
	assert.Equal(t, uint64(100), c.Stats().TotalCount)
}

func TestClientsByteBudgetBoundsTheWindow(t *testing.T) {
	const (
		budget  = 8 << 10
		payload = 512
		total   = 200
	)

	ch := make(chan Message, 256)
	c := NewClientsWithBuffer(ch, 10_000, budget)

	line := strings.Repeat("a", payload)
	pushN(ch, total, line)

	require.Eventually(t, func() bool {
		return c.Stats().TotalCount == total
	}, 2*time.Second, time.Millisecond, "timed out waiting for %d messages", total)

	w := c.Window()

	// The budget is enforced on accounted bytes; one record may overshoot it by
	// its own size, never more.
	maxRecord := int64(payload+RECORD_OVERHEAD_BYTES) + ORIGIN_OVERHEAD_BYTES
	assert.LessOrEqual(t, w.Bytes, int64(budget)+maxRecord)
	assert.Less(t, w.Count, total, "the byte budget should have evicted something")
	assert.Greater(t, w.Dropped, uint64(0))

	// The retained window is contiguous: first + count - 1 == last.
	assert.Equal(t, w.FirstSeq+uint64(w.Count)-1, w.LastSeq)
	// Everything that is not buffered was dropped, and the reader can tell how much.
	assert.Equal(t, uint64(total)-uint64(w.Count), w.Dropped)
}

func TestClientsItemCapStillApplies(t *testing.T) {
	ch := make(chan Message, 64)
	c := NewClientsWithBuffer(ch, 10, 1<<20)

	pushN(ch, 25, "line")

	require.Eventually(t, func() bool {
		return c.Stats().TotalCount == 25
	}, 2*time.Second, time.Millisecond)

	w := c.Window()
	assert.Equal(t, 10, w.Count)
	assert.Equal(t, uint64(15), w.Dropped)
	assert.Equal(t, uint64(16), w.FirstSeq)
	assert.Equal(t, uint64(25), w.LastSeq)
}

func TestSnapshotTailReturnsNewestWindow(t *testing.T) {
	ch := make(chan Message, 1024)
	c := NewClients(ch, 10_000)

	pushN(ch, 500, "line")
	all := waitForBuffered(t, c, 500, "")

	tail := c.SnapshotTail(10)
	require.Len(t, tail, 10)
	assert.Equal(t, all[490].Seq, tail[0].Seq)
	assert.Equal(t, all[499].Seq, tail[9].Seq)

	assert.Len(t, c.SnapshotTail(0), 500, "a non-positive limit means all")
	assert.Len(t, c.SnapshotTail(10_000), 500)
	assert.Empty(t, c.Snapshot(500, -1))
}

// The whole point of SnapshotTail is that the cost of an export or an API page
// is proportional to the page, not to the buffer. A full-ring copy of 20k
// messages would allocate ~2 MB here, so anything close to that is a regression.
func TestSnapshotTailDoesNotCopyTheWholeRing(t *testing.T) {
	ch := make(chan Message, 40_000)
	c := NewClients(ch, 100_000)

	pushN(ch, 20_000, strings.Repeat("x", 256))
	waitForTotal(t, c, 20_000)

	c.SnapshotTail(10) // warm up the slice-allocating path

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)

	tail := c.SnapshotTail(10)

	runtime.ReadMemStats(&after)
	allocated := after.TotalAlloc - before.TotalAlloc

	require.Len(t, tail, 10)
	assert.Less(t, allocated, uint64(64<<10),
		"SnapshotTail(10) allocated %d bytes over a 20k message ring", allocated)
}

// A buffer far below the byte budget must not hold more than the budget allows,
// even under a high line rate with payloads large enough to exceed it.
func TestBufferStaysWithinBudgetUnderLoad(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping load test in short mode")
	}

	const (
		budget  = 4 << 20
		payload = 400
		total   = 60_000
	)

	ch := make(chan Message, 1000)
	c := NewClientsWithBuffer(ch, 1_000_000, budget)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		line := strings.Repeat("b", payload)
		pushN(ch, total, line)
	}()
	wg.Wait()

	require.Eventually(t, func() bool {
		return c.Stats().TotalCount == total
	}, 10*time.Second, 5*time.Millisecond, "buffer did not ingest every message")

	w := c.Window()

	assert.LessOrEqual(t, w.Bytes, int64(budget)+int64(payload)+RECORD_OVERHEAD_BYTES+ORIGIN_OVERHEAD_BYTES)
	assert.Equal(t, uint64(total), c.Stats().TotalCount)
	assert.Equal(t, uint64(total)-uint64(w.Count), w.Dropped)
	assert.Greater(t, w.Dropped, uint64(0), "the budget should have evicted messages")
}

// The ingest path: a small channel so the send loop is paced by how fast the
// delivery loop buffers. Run with -benchtime=3s to measure steady state (the
// first ~100k messages include the ring growing to its item cap).
func BenchmarkClientsIngest(b *testing.B) {
	ch := make(chan Message, 1000)
	NewClientsWithBuffer(ch, 100_000, DEFAULT_BUFFER_BYTES)

	line := `{"level":"info","msg":"request finished","duration_ms":381,"path":"/api/items"}`
	msg := Message{Content: line, JsonContent: []byte(line), IsJson: true}

	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		ch <- msg
	}
}

func BenchmarkSnapshotTail(b *testing.B) {
	ch := make(chan Message, 200_000)
	c := NewClientsWithBuffer(ch, 100_000, DEFAULT_BUFFER_BYTES)

	pushN(ch, 100_000, strings.Repeat("y", 200))
	deadline := time.Now().Add(20 * time.Second)
	for c.Stats().TotalCount < 100_000 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if c.Stats().TotalCount < 100_000 {
		b.Fatal("buffer did not ingest the fixture")
	}

	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		_ = c.SnapshotTail(50)
	}
}

// Raising the record cap past the mapped arena's reservation moves the live
// rows into a larger arena instead of growing off the mapping.
func TestBufferRaisePastArenaRehomes(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	base := time.Now().Add(-time.Hour).UnixMilli()
	for i := 0; i < 50; i++ {
		f.ch <- Message{Id: fmt.Sprint(i), Content: "x", Mtype: MessageTypeStdout, Ts: base + int64(i)*1000}
	}
	waitForTotal(t, f.clients, 50)

	before := f.clients.rowArenaCap
	require.Greater(t, before, 0)

	f.clients.SetBufferLimits(1_000_000, 0)
	assert.Equal(t, 1_000_000, f.clients.rowArenaCap, "a bigger arena replaced the reservation")
	assert.Equal(t, 50, f.clients.Window().Count, "the live rows survived the move")

	// and the moved rows still read back in order
	f.clients.ringMu.RLock()
	rows := f.clients.ring.Slice(0, f.clients.ring.Len())
	f.clients.ringMu.RUnlock()
	assert.Equal(t, uint64(0), rows[0].Seq-1, "oldest row kept its seq")
}

// Reset empties the buffer completely: records, facet arena, origins, inline
// bodies and the read caches.
func TestResetClearsTheBufferAndCaches(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	base := time.Now().Add(-time.Hour).UnixMilli()
	for i := 0; i < 30; i++ {
		f.ch <- Message{Id: fmt.Sprint(i), Content: "x", Mtype: MessageTypeStdout, Ts: base + int64(i)*1000,
			Origin: &MessageOrigin{Source: "srv"}}
	}
	waitForTotal(t, f.clients, 30)

	// a histogram question populates the caches
	f.clients.Histogram(HistogramRequest{CacheKey: "q", Buckets: 10})

	f.clients.Reset()

	assert.Equal(t, 0, f.clients.Window().Count, "records are gone")
	f.clients.ringMu.RLock()
	assert.Equal(t, 0, f.clients.ring.Len())
	f.clients.ringMu.RUnlock()
	assert.Zero(t, len(f.clients.origins), "the origin table is cleared")

	f.clients.histMu.Lock()
	assert.Zero(t, len(f.clients.histStates), "histogram caches are cleared")
	f.clients.histMu.Unlock()
}
