package http

import (
	"encoding/json"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/ring"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setBulkWindow pins the flush window for the duration of a test. The window is
// a package level variable, so leaking a value into the next test (which used
// to happen on failure) is what made several of these tests order dependent.
func setBulkWindow(t testing.TB, ms int64) {
	t.Helper()

	previous := BULK_WINDOW_MS
	BULK_WINDOW_MS = ms
	t.Cleanup(func() { BULK_WINDOW_MS = previous })
}

// waitForBuffered polls until the ring holds the expected message ids. Sends to
// the input channel only guarantee that ClientsStruct received the value, not
// that it was pushed into the ring yet, so tests must not sleep a fixed amount.
func waitForBuffered(t testing.TB, c *ClientsStruct, count int, lastID string) []Message {
	t.Helper()

	var msgs []Message
	require.Eventually(t, func() bool {
		msgs = c.Messages()
		return len(msgs) == count && (lastID == "" || msgs[len(msgs)-1].Id == lastID)
	}, 2*time.Second, time.Millisecond, "timed out waiting for %d buffered messages (last id %q)", count, lastID)

	return msgs
}

// Read the next live batch a row client receives. The shared row hub hands a
// follower already-marshaled payloads on its payload channel; a join tail, a
// load or a resume arrives as raw rows on the client channel.
func readClientBatch(cl *Client, timeout time.Duration) ([]Message, bool) {
	select {
	case payload := <-cl.payloadCh:
		var bulk MessageBulk
		if err := json.Unmarshal(payload, &bulk); err != nil {
			return nil, false
		}
		return bulk.Messages, true
	case batch := <-cl.ch:
		return batch, true
	case <-time.After(timeout):
		return nil, false
	}
}

// tryClientBatch takes a batch if one is already there.
func tryClientBatch(cl *Client) ([]Message, bool) {
	select {
	case payload := <-cl.payloadCh:
		var bulk MessageBulk
		if err := json.Unmarshal(payload, &bulk); err != nil {
			return nil, false
		}
		return bulk.Messages, true
	case batch := <-cl.ch:
		return batch, true
	default:
		return nil, false
	}
}

// drainClientBatches collects what is already available on both of a row
// client's delivery channels right now.
func drainClientBatches(cl *Client) []Message {
	var out []Message
	for {
		batch, ok := tryClientBatch(cl)
		if !ok {
			return out
		}
		out = append(out, batch...)
	}
}

// drainClientUntilQuiet collects until the client's delivery stayed empty for
// `quiet`, which catches batches already in flight when following was paused.
func drainClientUntilQuiet(cl *Client, quiet time.Duration) []Message {
	var out []Message
	last := time.Now()
	for {
		if batch, ok := tryClientBatch(cl); ok {
			out = append(out, batch...)
			last = time.Now()
			continue
		}
		if time.Since(last) >= quiet {
			return out
		}
		time.Sleep(time.Millisecond)
	}
}

// drainUntilQuiet collects batches until the channel stayed empty for `quiet`,
// which catches flushes that were already in flight when following was paused.
func drainUntilQuiet(ch chan []Message, quiet time.Duration) []Message {
	var out []Message
	last := time.Now()
	for {
		select {
		case batch := <-ch:
			out = append(out, batch...)
			last = time.Now()
		default:
			if time.Since(last) >= quiet {
				return out
			}
			time.Sleep(time.Millisecond)
		}
	}
}

// drainBatches collects every batch that is available on the client channel
// right now and returns them flattened.
func drainBatches(ch chan []Message) []Message {
	var out []Message
	for {
		select {
		case batch := <-ch:
			out = append(out, batch...)
		default:
			return out
		}
	}
}

func TestClientStartAddToBuffer(t *testing.T) {
	ch := make(chan Message)
	c := NewClients(ch, 1000)

	assert.Len(t, c.Messages(), 0)
	ch <- Message{}
	assert.Len(t, waitForBuffered(t, c, 1, ""), 1)
}

func TestClientStartAddToBufferOverSize(t *testing.T) {
	ch := make(chan Message)
	c := NewClients(ch, 100)

	assert.Len(t, c.Messages(), 0)
	for i := 0; i <= 1000; i++ {
		ch <- Message{Id: strconv.Itoa(i)}
	}

	msgs := waitForBuffered(t, c, 100, "1000")
	assert.Equal(t, "901", msgs[0].Id)
	assert.Equal(t, "1000", msgs[99].Id)
}

func TestClientJoinSingle(t *testing.T) {
	ch := make(chan Message)
	c := NewClients(ch, 1000)
	client := c.Join(10, true)

	ch <- Message{Content: "foo"}

	msg, ok := readClientBatch(client, 3*time.Second)
	require.True(t, ok)

	assert.Equal(t, 1, len(msg))
	assert.Equal(t, "foo", msg[0].Content)
}

func TestClientJoinSingleAfterMessage(t *testing.T) {
	ch := make(chan Message)
	c := NewClients(ch, 1000)
	ch <- Message{Content: "foo"}
	client := c.Join(10, true)
	msg, ok := readClientBatch(client, 3*time.Second)
	require.True(t, ok)

	assert.Equal(t, 1, len(msg))
	assert.Equal(t, "foo", msg[0].Content)
}

func TestClientJoinSingleTailLen(t *testing.T) {
	// tailLen is shorter than num of messages produced

	ch := make(chan Message)
	c := NewClients(ch, 1000)

	for i := 0; i < 20; i++ {
		ch <- Message{Content: strconv.Itoa(i)}
	}
	waitForBuffered(t, c, 20, "")
	client := c.Join(10, true)

	msg, ok := readClientBatch(client, 3*time.Second)
	require.True(t, ok)

	assert.Equal(t, 10, len(msg))
	assert.Equal(t, "10", msg[0].Content)
	assert.Equal(t, "19", msg[len(msg)-1].Content)
}

func TestClientJoinMultiple(t *testing.T) {
	ch := make(chan Message)
	c := NewClients(ch, 1000)
	client1 := c.Join(10, true)
	client2 := c.Join(10, true)
	client3 := c.Join(10, true)

	ch <- Message{Content: "foo"}

	msg, ok := readClientBatch(client1, 3*time.Second)
	require.True(t, ok)
	assert.Equal(t, 1, len(msg))
	assert.Equal(t, "foo", msg[0].Content)

	msg, ok = readClientBatch(client2, 3*time.Second)
	require.True(t, ok)
	assert.Equal(t, 1, len(msg))
	assert.Equal(t, "foo", msg[0].Content)

	msg, ok = readClientBatch(client3, 3*time.Second)
	require.True(t, ok)
	assert.Equal(t, 1, len(msg))
	assert.Equal(t, "foo", msg[0].Content)
}

func TestClientBulkWindow(t *testing.T) {
	setBulkWindow(t, defaultBulkWindowMs)

	ch := make(chan Message)
	c := NewClients(ch, 1000)
	client1 := c.Join(10, true)

	ch <- Message{Content: "foo1"}
	ch <- Message{Content: "foo2"}
	ch <- Message{Content: "foo3"}
	ts := time.Now()
	messages, ok := readClientBatch(client1, 3*time.Second)
	require.True(t, ok)

	assert.Equal(t, 3, len(messages))
	// The batch is flushed after the window, but a timer may fire a scheduler tick
	// early: measuring wall clock around a channel receive cannot be exact.
	assert.GreaterOrEqual(t, int64(time.Since(ts).Milliseconds()), int64(BULK_WINDOW_MS-10))
	assert.Equal(t, "foo1", messages[0].Content)
	assert.Equal(t, "foo2", messages[1].Content)
	assert.Equal(t, "foo3", messages[2].Content)
}

func TestClientSignalQuit(t *testing.T) {
	ch := make(chan Message)
	c := NewClients(ch, 1000)

	cl := c.Join(10, true)
	c.Close(cl.id)
}

func TestClientCloseError(t *testing.T) {
	ch := make(chan Message)
	c := NewClients(ch, 1000)

	c.Close("1")
	c.Close("2")
}

func TestClientStopFollowAndResume(t *testing.T) {
	setBulkWindow(t, 1)

	ch := make(chan Message)
	c := NewClients(ch, 1000)
	client := c.Join(0, true)

	var produced atomic.Int64
	stop := make(chan struct{})
	var producer sync.WaitGroup

	producer.Add(1)
	go func() {
		defer producer.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
				id := produced.Add(1)
				select {
				case ch <- Message{Content: strconv.FormatInt(id, 10), Id: strconv.FormatInt(id, 10)}:
				case <-stop:
					return
				}
			}
		}
	}()

	// wait for the first delivery instead of assuming a fixed sleep is enough
	var batch []Message
	require.Eventually(t, func() bool {
		b, ok := tryClientBatch(client)
		if !ok || len(b) == 0 {
			return false
		}
		batch = b
		return true
	}, 2*time.Second, time.Millisecond, "no messages were delivered while following")

	c.PauseFollowing(client.id)

	// a batch may have been flushed just before the pause took effect, so collect
	// what was already on its way and take the cursor from the last of those
	delivered := append(append([]Message{}, batch...), drainClientUntilQuiet(client, 20*time.Millisecond)...)
	require.NotEmpty(t, delivered)

	// following is now stopped: nothing else may be delivered even though the
	// producer keeps pushing messages
	assert.Empty(t, drainClientUntilQuiet(client, 50*time.Millisecond), "channel should stay empty while paused")
	deliveredAtPause := c.Stats().Count

	// make sure new messages actually reached the buffer, otherwise there is
	// nothing to replay and this test would race with the producer
	require.Eventually(t, func() bool {
		return c.Stats().Count > deliveredAtPause
	}, 2*time.Second, time.Millisecond, "producer did not buffer new messages")

	// The cursor is the resume point (the test raced on a batch drained
	// mid-pause): the replay starts at the record after the last one the
	// client's cursor stands on.
	expectedSeq := client.cursorSeq.Load() + 1
	c.ResumeFollowing(client.id, true)

	var resumed []Message
	require.Eventually(t, func() bool {
		resumed = append(resumed, drainClientBatches(client)...)
		return len(resumed) > 0
	}, 2*time.Second, time.Millisecond, "resuming following did not replay messages")

	// the replay and live batches may arrive in either order (the hub can hand
	// a newer live batch while the replay's buffer is being flushed): the
	// record after the cursor must be among them
	found := false
	for _, msg := range resumed {
		if msg.Seq == expectedSeq {
			found = true
			break
		}
	}
	assert.True(t, found, "resume should replay the record that follows the last delivered one (want seq %d)", expectedSeq)

	close(stop)
	producer.Wait()
}

func TestClientsStats(t *testing.T) {
	ch := make(chan Message)
	c := NewClients(ch, 1000)
	c.Join(0, true)

	st := time.Now()
	for i := 1; i <= 100; i++ {
		ch <- Message{Content: strconv.Itoa(i), Id: strconv.Itoa(i)}
	}
	waitForBuffered(t, c, 100, "100")
	stop := time.Now()

	stats := c.Stats()
	assert.Equal(t, 100, stats.Count)
	assert.Less(t, st.UnixMicro(), stats.FirstMessageAt.UnixMicro())
	assert.GreaterOrEqual(t, stop.UnixMicro(), stats.LastMessageAt.UnixMicro())
}

func TestClientStats(t *testing.T) {
	setBulkWindow(t, 1)

	ch := make(chan Message)
	c := NewClients(ch, 1000)
	client := c.Join(0, true)

	for i := 1; i <= 100; i++ {
		ch <- Message{Content: strconv.Itoa(i), Id: strconv.Itoa(i)}
	}

	delivered := 0
	for delivered <= 80 {
		batch, ok := readClientBatch(client, 3*time.Second)
		require.True(t, ok)
		delivered += len(batch)
	}
	c.PauseFollowing(client.id)

	// batches that were flushed before the pause were already queued
	delivered += len(drainClientUntilQuiet(client, 20*time.Millisecond))

	for i := 101; i <= 200; i++ {
		ch <- Message{Content: strconv.Itoa(i), Id: strconv.Itoa(i)}
	}
	waitForBuffered(t, c, 200, "200")

	stats := c.ClientStats(client.id)
	// the cursor points at the last delivered message, whose id equals the
	// number of delivered messages (they are sequential); the ring index of
	// that message is therefore id-1
	assert.Equal(t, delivered, stats.LastDeliveredIdIdx+1)
	assert.Equal(t, 200-(delivered-1), stats.CountToTail)
}

func TestClientStatsWithLoading(t *testing.T) {
	ch := make(chan Message)
	c := NewClients(ch, 1000)
	setBulkWindow(t, 1)

	client := c.Join(0, false)

	for i := 1; i <= 100; i++ {
		ch <- Message{Content: strconv.Itoa(i), Id: strconv.Itoa(i)}
	}
	waitForBuffered(t, c, 100, "100")
	c.Load(client.id, 20, 20, true) // we're including the first element

	assert.Equal(t, 100, c.Stats().Count)

	stats := c.ClientStats(client.id)
	assert.Equal(t, stats.LastDeliveredIdIdx, 38) //started at idx 19 inclusive, plus 19 elems is 38
	assert.Equal(t, stats.CountToTail, 62)        // adding 1 to index to reflect count which is returned from stats

}

func TestClientPeekLog(t *testing.T) {
	ch := make(chan Message)
	c := NewClients(ch, 1000)
	c.Join(0, true)

	for i := 1; i <= 101; i++ {
		ch <- Message{Content: strconv.Itoa(i), Id: strconv.Itoa(i)}
	}
	waitForBuffered(t, c, 101, "101")

	msgs := c.PeekLog([]int{2, 5, 8, 9999999999}) // 99999 will not be found

	assert.Equal(t, len(msgs), 3)
	assert.Equal(t, msgs[0].Id, "3")
	assert.Equal(t, msgs[1].Id, "6")
	assert.Equal(t, msgs[2].Id, "9")
}

func TestClientLoad(t *testing.T) {
	for _, tc := range []struct {
		name         string
		startCount   int
		includeStart bool
		firstID      string
		lastID       string
	}{
		{"include start", 10, true, "10", "34"},
		{"exclude start", 100, false, "101", "125"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Test Load without concurrent producers or the background buffer flush loop.
			client := &Client{
				id: "test-client",
				ch: make(chan []Message, 1),
			}
			client.setCursor(CURSOR_FOLLOWING)
			c := &ClientsStruct{
				clients: map[string]*Client{client.id: client},
				ring:    ring.NewBuffer[Row](1000, 0, nil),
			}
			for i := 1; i <= 125; i++ {
				id := strconv.Itoa(i)
				c.ring.Push(Message{Content: id, Id: id}.Row())
			}

			c.Load(client.id, tc.startCount, 25, tc.includeStart)

			messages := <-client.ch
			if !assert.Len(t, messages, 25) {
				return
			}
			assert.Equal(t, tc.firstID, messages[0].Id)
			assert.Equal(t, tc.lastID, messages[24].Id)
			assert.Equal(t, CURSOR_STOPPED, client.cursor())
		})
	}
}
