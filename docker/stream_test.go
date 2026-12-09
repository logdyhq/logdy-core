package docker

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// frame builds one multiplexed daemon frame.
func frame(stream byte, payload string) []byte {
	out := make([]byte, frameHeaderSize+len(payload))
	out[0] = stream
	binary.BigEndian.PutUint32(out[4:], uint32(len(payload)))
	copy(out[frameHeaderSize:], payload)

	return out
}

func concat(frames ...[]byte) []byte {
	return bytes.Join(frames, nil)
}

// readAll drains the reader. An error other than EOF fails the test.
func readAll(t *testing.T, reader *LogReader) []Entry {
	t.Helper()

	var entries []Entry
	for {
		entry, err := reader.ReadEntry()
		if errors.Is(err, io.EOF) {
			return entries
		}
		require.NoError(t, err)
		entries = append(entries, entry)
	}
}

func TestLogReaderMultiplexed(t *testing.T) {
	t.Run("stdout and stderr keep their stream and order", func(t *testing.T) {
		stream := concat(
			frame(StreamStdout, "started\n"),
			frame(StreamStderr, "a warning\n"),
			frame(StreamStdout, "ready\n"),
		)

		entries := readAll(t, NewLogReader(bytes.NewReader(stream), true))

		require.Len(t, entries, 3)
		assert.Equal(t, Entry{Content: "started"}, entries[0])
		assert.Equal(t, Entry{Content: "a warning", Stderr: true}, entries[1])
		assert.Equal(t, Entry{Content: "ready"}, entries[2])
	})

	t.Run("one frame can carry several lines", func(t *testing.T) {
		stream := frame(StreamStdout, "one\ntwo\nthree\n")

		entries := readAll(t, NewLogReader(bytes.NewReader(stream), true))

		require.Len(t, entries, 3)
		assert.Equal(t, "one", entries[0].Content)
		assert.Equal(t, "two", entries[1].Content)
		assert.Equal(t, "three", entries[2].Content)
	})

	t.Run("a line split over frames is reassembled", func(t *testing.T) {
		stream := concat(
			frame(StreamStdout, "par"),
			frame(StreamStdout, "tial"),
			frame(StreamStdout, " line\n"),
		)

		entries := readAll(t, NewLogReader(bytes.NewReader(stream), true))

		require.Len(t, entries, 1)
		assert.Equal(t, "partial line", entries[0].Content)
	})

	t.Run("interleaved streams do not corrupt partial lines", func(t *testing.T) {
		stream := concat(
			frame(StreamStdout, "out"),
			frame(StreamStderr, "err"),
			frame(StreamStdout, "put\n"),
			frame(StreamStderr, "or\n"),
		)

		entries := readAll(t, NewLogReader(bytes.NewReader(stream), true))

		require.Len(t, entries, 2)
		assert.Equal(t, Entry{Content: "output"}, entries[0])
		assert.Equal(t, Entry{Content: "error", Stderr: true}, entries[1])
	})

	t.Run("docker timestamps are parsed and removed from the line", func(t *testing.T) {
		stream := concat(
			frame(StreamStdout, "2026-12-09T20:00:00.123456789Z first\n"),
			frame(StreamStdout, "2026-12-09T20:00:01.5Z second\n"),
		)

		entries := readAll(t, NewLogReader(bytes.NewReader(stream), true))

		require.Len(t, entries, 2)
		assert.Equal(t, "first", entries[0].Content)
		assert.True(t, entries[0].Timestamp.Equal(time.Date(2026, 12, 9, 20, 0, 0, 123456789, time.UTC)))
		assert.Equal(t, "second", entries[1].Content)
		assert.True(t, entries[1].Timestamp.Equal(time.Date(2026, 12, 9, 20, 0, 1, 500000000, time.UTC)))
	})

	t.Run("each line of a multi line frame carries its own timestamp", func(t *testing.T) {
		stream := frame(StreamStdout, "2026-12-09T20:00:00Z one\n2026-12-09T20:00:02Z two\n")

		entries := readAll(t, NewLogReader(bytes.NewReader(stream), true))

		require.Len(t, entries, 2)
		assert.Equal(t, "one", entries[0].Content)
		assert.Equal(t, "two", entries[1].Content)
		assert.True(t, entries[1].Timestamp.After(entries[0].Timestamp))
	})

	t.Run("a line that only looks like a timestamp is left alone", func(t *testing.T) {
		stream := concat(
			frame(StreamStdout, "2026-12-09 is a date\n"),
			frame(StreamStdout, "not-a-timestamp body\n"),
		)

		entries := readAll(t, NewLogReader(bytes.NewReader(stream), true))

		require.Len(t, entries, 2)
		assert.Equal(t, "2026-12-09 is a date", entries[0].Content)
		assert.True(t, entries[0].Timestamp.IsZero())
		assert.Equal(t, "not-a-timestamp body", entries[1].Content)
		assert.True(t, entries[1].Timestamp.IsZero())
	})

	t.Run("crlf endings are trimmed", func(t *testing.T) {
		stream := frame(StreamStdout, "windows\r\nline\r\n")

		entries := readAll(t, NewLogReader(bytes.NewReader(stream), true))

		require.Len(t, entries, 2)
		assert.Equal(t, "windows", entries[0].Content)
		assert.Equal(t, "line", entries[1].Content)
	})

	t.Run("empty lines are kept", func(t *testing.T) {
		stream := frame(StreamStdout, "\n\n")

		entries := readAll(t, NewLogReader(bytes.NewReader(stream), true))

		require.Len(t, entries, 2)
		assert.Equal(t, "", entries[0].Content)
	})

	t.Run("the last line does not need a newline", func(t *testing.T) {
		stream := frame(StreamStdout, "done")

		entries := readAll(t, NewLogReader(bytes.NewReader(stream), true))

		require.Len(t, entries, 1)
		assert.Equal(t, "done", entries[0].Content)
	})

	t.Run("an empty frame is ignored", func(t *testing.T) {
		stream := concat(frame(StreamStdout, ""), frame(StreamStdout, "after\n"))

		entries := readAll(t, NewLogReader(bytes.NewReader(stream), true))

		require.Len(t, entries, 1)
		assert.Equal(t, "after", entries[0].Content)
	})

	t.Run("a truncated frame ends the stream without an error", func(t *testing.T) {
		header := frame(StreamStdout, "abcdefghij")[:frameHeaderSize]
		stream := concat(frame(StreamStdout, "kept\n"), header, []byte("abc"))

		entries := readAll(t, NewLogReader(bytes.NewReader(stream), true))

		require.Len(t, entries, 1)
		assert.Equal(t, "kept", entries[0].Content)
	})

	t.Run("a line longer than the limit is emitted in pieces", func(t *testing.T) {
		long := strings.Repeat("x", maxLineBytes+10)
		// one frame, no newline: docker does this for binary output
		stream := concat(
			frame(StreamStdout, long),
			frame(StreamStdout, "tail\n"),
		)

		entries := readAll(t, NewLogReader(bytes.NewReader(stream), true))

		require.Len(t, entries, 2)
		assert.Len(t, entries[0].Content, maxLineBytes)
		// the rest of the long line only ends at the next newline, so it is
		// still one entry
		assert.Equal(t, strings.Repeat("x", 10)+"tail", entries[1].Content)
	})
}

func TestLogReaderTTY(t *testing.T) {
	t.Run("an unframed stream is split into lines", func(t *testing.T) {
		stream := "2026-12-09T20:00:00Z hello\nwor"
		stream += "ld\n"

		entries := readAll(t, NewLogReader(strings.NewReader(stream), false))

		require.Len(t, entries, 2)
		assert.Equal(t, Entry{Content: "hello", Timestamp: time.Date(2026, 12, 9, 20, 0, 0, 0, time.UTC)}, entries[0])
		assert.Equal(t, Entry{Content: "world"}, entries[1])
	})

	t.Run("an unterminated last line is returned", func(t *testing.T) {
		entries := readAll(t, NewLogReader(strings.NewReader("no newline"), false))

		require.Len(t, entries, 1)
		assert.Equal(t, "no newline", entries[0].Content)
	})
}

// failingReader returns some data and then a non-EOF error.
type failingReader struct {
	data []byte
	err  error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, r.err
	}

	n := copy(p, r.data)
	r.data = r.data[n:]

	return n, nil
}

func TestLogReaderPropagatesRealErrors(t *testing.T) {
	boom := errors.New("connection reset by peer")
	reader := NewLogReader(&failingReader{data: []byte("one\ntwo"), err: boom}, false)

	entry, err := reader.ReadEntry()
	require.NoError(t, err)
	assert.Equal(t, "one", entry.Content)

	_, err = reader.ReadEntry()
	require.ErrorIs(t, err, boom)
}

func TestLogReaderThroughDockerFrames(t *testing.T) {
	// a regression guard for the exact wire format: header byte 1 = stdout,
	// 2 = stderr, and the payload size is big endian in the last four bytes
	frames := concat(
		[]byte{1, 0, 0, 0, 0, 0, 0, 5},
		[]byte("hello"),
		[]byte{2, 0, 0, 0, 0, 0, 0, 4},
		[]byte("fail"),
	)

	reader := NewLogReader(bytes.NewReader(frames), true)

	first, err := reader.ReadEntry()
	require.NoError(t, err)
	assert.Equal(t, Entry{Content: "hello"}, first)

	second, err := reader.ReadEntry()
	require.NoError(t, err)
	assert.Equal(t, Entry{Content: "fail", Stderr: true}, second)

	_, err = reader.ReadEntry()
	require.ErrorIs(t, err, io.EOF)
}
