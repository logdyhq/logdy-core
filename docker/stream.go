package docker

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"time"
)

// Docker's log protocol. When a container has no TTY the daemon multiplexes
// stdout and stderr into one stream, and every frame carries an 8 byte header:
//
//	byte 0      stream type (0 stdin, 1 stdout, 2 stderr)
//	bytes 1-3   padding
//	bytes 4-7   payload size, big endian
//
// A container started with a TTY gets a single unframed stream instead, so the
// reader has to be told which of the two it is looking at.
const (
	StreamStdin  = 0
	StreamStdout = 1
	StreamStderr = 2

	frameHeaderSize = 8
	readChunkSize   = 32 * 1024

	// maxLineBytes bounds how much of a line that never ends is buffered
	// before it is emitted on its own. Docker frames are at most 32KB, so this
	// only triggers for output that is not line based (a container dumping a
	// binary blob to stdout, for example): without it, one such container
	// would grow the reader's buffer without bound.
	maxLineBytes = 512 * 1024
)

// Entry is one log line read from a container.
type Entry struct {
	// Stderr is true when the daemon tagged the line as stderr.
	Stderr bool
	// Content is the line without its line ending and, when the stream was
	// requested with timestamps, without the timestamp prefix.
	Content string
	// Timestamp is the moment the container wrote the line. It is zero when
	// the stream has no timestamps.
	Timestamp time.Time
}

// LogReader turns a Docker log stream into lines, regardless of how the daemon
// happened to split them into frames: a single frame may carry several lines
// and a single (long) line may span several frames.
type LogReader struct {
	r           io.Reader
	multiplexed bool
	buf         []byte
	// pending holds the bytes of a line whose end has not arrived yet, one
	// buffer per stream so interleaved stdout/stderr cannot corrupt a line.
	pending [2][]byte

	queue    []Entry
	finished bool
}

// NewLogReader reads from r. Set multiplexed to true for containers without a
// TTY, which is the default for Docker.
func NewLogReader(r io.Reader, multiplexed bool) *LogReader {
	return &LogReader{
		r:           r,
		multiplexed: multiplexed,
		buf:         make([]byte, readChunkSize),
	}
}

// ReadEntry returns the next line. It returns io.EOF once the daemon closed the
// stream, after the last unterminated line has been returned.
func (lr *LogReader) ReadEntry() (Entry, error) {
	for {
		if len(lr.queue) > 0 {
			entry := lr.queue[0]
			lr.queue = lr.queue[1:]
			return entry, nil
		}

		if lr.finished {
			// The last line of a stream does not have to end with a newline.
			lr.flushPending()
			if len(lr.queue) > 0 {
				continue
			}
			return Entry{}, io.EOF
		}

		stream, payload, err := lr.nextFrame()
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				// A container that stops mid-frame (killed, for example) is a
				// normal end of stream, not an error worth a warning.
				lr.finished = true
				continue
			}
			return Entry{}, err
		}

		lr.consume(stream, payload)
	}
}

// nextFrame returns the next chunk of output tagged with its stream.
func (lr *LogReader) nextFrame() (stream int, payload []byte, err error) {
	if !lr.multiplexed {
		n, err := lr.r.Read(lr.buf)
		if n > 0 {
			return StreamStdout, lr.buf[:n], nil
		}
		return StreamStdin, nil, err
	}

	var header [frameHeaderSize]byte
	if _, err := io.ReadFull(lr.r, header[:]); err != nil {
		return StreamStdin, nil, err
	}

	size := binary.BigEndian.Uint32(header[4:])
	if size == 0 {
		return int(header[0]), nil, nil
	}

	payload = make([]byte, size)
	if _, err := io.ReadFull(lr.r, payload); err != nil {
		return StreamStdin, nil, err
	}

	return int(header[0]), payload, nil
}

// consume appends a chunk to the matching line buffer and turns every complete
// line into a queued entry.
func (lr *LogReader) consume(stream int, payload []byte) {
	idx := 0
	if stream == StreamStderr {
		idx = 1
	}

	lr.pending[idx] = append(lr.pending[idx], payload...)

	for {
		if len(lr.pending[idx]) == 0 {
			return
		}

		if nl := bytes.IndexByte(lr.pending[idx], '\n'); nl >= 0 {
			lr.enqueue(idx, lr.pending[idx][:nl])
			lr.pending[idx] = lr.pending[idx][nl+1:]
			continue
		}

		if len(lr.pending[idx]) < maxLineBytes {
			return
		}

		lr.enqueue(idx, lr.pending[idx][:maxLineBytes])
		lr.pending[idx] = lr.pending[idx][maxLineBytes:]
	}
}

// flushPending queues the unterminated lines left at the end of the stream.
func (lr *LogReader) flushPending() {
	for idx := range lr.pending {
		if len(lr.pending[idx]) == 0 {
			continue
		}
		lr.enqueue(idx, lr.pending[idx])
		lr.pending[idx] = nil
	}
}

// enqueue turns one raw line into an Entry, dropping the CR of CRLF endings and
// the timestamp Docker puts in front of every line when timestamps are on.
func (lr *LogReader) enqueue(idx int, line []byte) {
	text := strings.TrimSuffix(string(line), "\r")
	ts, content := splitTimestamp(text)

	lr.queue = append(lr.queue, Entry{
		Stderr:    idx == 1,
		Content:   content,
		Timestamp: ts,
	})
}

// splitTimestamp separates Docker's RFC 3339 prefix from the log line. The
// prefix is only recognised when it parses, so a log line that happens to start
// with a date is left alone.
func splitTimestamp(line string) (time.Time, string) {
	idx := strings.IndexByte(line, ' ')
	if idx <= 0 {
		return time.Time{}, line
	}

	ts, err := time.Parse(time.RFC3339Nano, line[:idx])
	if err != nil {
		return time.Time{}, line
	}

	return ts, line[idx+1:]
}
