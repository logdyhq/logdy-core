package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// streamHandler serves one NDJSON stream and blocks until the client goes away.
func streamHandler(path string, lines ...string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		for _, l := range lines {
			fmt.Fprintln(w, l)
		}
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
}

// Events streams only the interesting events, skips blank and malformed lines
// and ends cleanly when its context is cancelled.
func TestEventsStreamsInterestingEvents(t *testing.T) {
	handler := streamHandler("/events",
		`{"Type":"container","Action":"die","Actor":{"ID":"abc123","Attributes":{"name":"web"}},"time":1700000000,"timeNano":1700000000000000000}`,
		`not json`,
		``,
		`{"Type":"network","Action":"connect","Actor":{"ID":"net"}}`,
	)
	c := testClient(t, handler)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var got []Event
	done := make(chan error, 1)
	go func() {
		done <- c.Events(ctx, func(ev Event) {
			got = append(got, ev)
			cancel()
		})
	}()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the event stream did not end on cancel")
	}
	require.Len(t, got, 1)
	assert.Equal(t, "die", got[0].Action)
	assert.Equal(t, "abc123", got[0].Actor.ID)
	assert.Equal(t, "web", got[0].Name())
	assert.Equal(t, int64(1700000000), got[0].Timestamp().Unix())
}

// Stats streams the decoded ticks, skips malformed lines and ends cleanly when
// its context is cancelled.
func TestStatsStreamsTicks(t *testing.T) {
	line := `{"name":"/web","read":"2026-12-21T10:00:00Z","cpu_stats":{"cpu_usage":{"total_usage":2000},"system_cpu_usage":4000,"online_cpus":2},"precpu_stats":{"cpu_usage":{"total_usage":1000},"system_cpu_usage":2000},"memory_stats":{"usage":1048576,"limit":2097152},"pids_stats":{"current":7},"networks":{"eth0":{"rx_bytes":10,"tx_bytes":20}}}`
	handler := streamHandler("/containers/abc/stats", line, `garbage`, ``, line)
	c := testClient(t, handler)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var got []Stats
	done := make(chan error, 1)
	go func() {
		done <- c.Stats(ctx, "abc", func(s Stats) {
			got = append(got, s)
			cancel()
		})
	}()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the stats stream did not end on cancel")
	}
	require.NotEmpty(t, got)
	assert.Equal(t, "web", got[0].Name)
	assert.Equal(t, uint64(1048576), got[0].MemUsage)
	assert.Equal(t, uint64(2097152), got[0].MemLimit)
	assert.Equal(t, uint64(7), got[0].PIDs)
	assert.Equal(t, uint64(10), got[0].NetRx)
	assert.Equal(t, uint64(20), got[0].NetTx)
}

// muxFrame wraps one payload in Docker's 8-byte stream header.
func muxFrame(stream byte, payload string) []byte {
	b := make([]byte, 8+len(payload))
	b[0] = stream
	binary.BigEndian.PutUint32(b[4:], uint32(len(payload)))
	copy(b[8:], payload)
	return b
}

func readAllEntries(t *testing.T, r io.Reader, multiplexed bool) []Entry {
	t.Helper()
	lr := NewLogReader(r, multiplexed)
	var out []Entry
	for {
		entry, err := lr.ReadEntry()
		if errors.Is(err, io.EOF) {
			return out
		}
		require.NoError(t, err)
		out = append(out, entry)
	}
}

// A non-TTY stream is framed: lines split across frames are reassembled per
// stream, CRLF loses its CR, timestamps are stripped and a truncated final
// frame is a clean end of stream.
func TestLogReaderMultiplexedStream(t *testing.T) {
	var body []byte
	body = append(body, muxFrame(StreamStdout, "2026-12-21T10:00:00Z first line\nsecond ")...)
	body = append(body, muxFrame(StreamStderr, "2026-12-21T10:00:01Z oops\r\n")...)
	body = append(body, muxFrame(StreamStdout, "line\n")...)
	body = append(body, muxFrame(StreamStdout, "")...) // zero-size keepalive frame
	body = append(body, muxFrame(StreamStdout, "2026-12-21T10:00:02Z last without newline")...)

	entries := readAllEntries(t, bytes.NewReader(body), true)
	require.Len(t, entries, 4)
	assert.Equal(t, "first line", entries[0].Content)
	assert.False(t, entries[0].Stderr)
	assert.Equal(t, 2026, entries[0].Timestamp.Year())
	assert.Equal(t, "oops", entries[1].Content)
	assert.True(t, entries[1].Stderr)
	assert.Equal(t, "second line", entries[2].Content)
	assert.Equal(t, "last without newline", entries[3].Content)

	// a frame whose payload is cut short ends the stream without an error
	truncated := append([]byte{StreamStdout, 0, 0, 0}, 0, 0, 0, 100)
	truncated = append(truncated, []byte("abcde")...)
	assert.Empty(t, readAllEntries(t, bytes.NewReader(truncated), true))
}

// A TTY stream is unframed and is split by newlines only.
func TestLogReaderTTYStream(t *testing.T) {
	entries := readAllEntries(t, strings.NewReader("2026-12-21T10:00:00Z plain one\nplain two\nunterminated"), false)
	require.Len(t, entries, 3)
	assert.Equal(t, "plain one", entries[0].Content)
	assert.Equal(t, "plain two", entries[1].Content)
	assert.Equal(t, "unterminated", entries[2].Content)
}

// A line without a newline is bounded: it is emitted in maxLineBytes chunks.
func TestLogReaderSplitsOversizedLines(t *testing.T) {
	long := strings.Repeat("x", maxLineBytes+10)
	entries := readAllEntries(t, strings.NewReader(long), false)
	require.Len(t, entries, 2)
	assert.Len(t, entries[0].Content, maxLineBytes)
	assert.Len(t, entries[1].Content, 10)
}

func TestSplitTimestamp(t *testing.T) {
	ts, content := splitTimestamp("2026-12-21T10:00:00.5Z hello world")
	assert.Equal(t, "hello world", content)
	assert.Equal(t, 500_000_000, ts.Nanosecond())

	_, content = splitTimestamp("no timestamp here")
	assert.Equal(t, "no timestamp here", content)

	_, content = splitTimestamp("singleword")
	assert.Equal(t, "singleword", content)
}
