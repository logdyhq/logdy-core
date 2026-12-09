package utils

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLineCounterWithChannel(t *testing.T) {

	tests := []struct {
		input      string
		buffer     int
		linesCount int
	}{
		{input: "123", buffer: 5, linesCount: 1},
		{input: "123456", buffer: 5, linesCount: 1},
		{input: "123456790abc", buffer: 5, linesCount: 1},

		{input: "12\n3", buffer: 5, linesCount: 2},
		{input: "12\n3456789", buffer: 5, linesCount: 2},
		{input: "12\n3456\n789", buffer: 5, linesCount: 3},
		{input: "12\n34aaabbb56\n789", buffer: 5, linesCount: 3},
		{input: "12\n34aaabbbcccddd56\n789", buffer: 5, linesCount: 3},

		{input: "1\n\n2", buffer: 5, linesCount: 3},
		{input: "1\n\n\n\n2", buffer: 5, linesCount: 5},
	}

	for _, tc := range tests {

		chars := ""
		c := 0
		LineCounterWithChannel(bytes.NewBufferString(tc.input), func(line Line, cancel func()) {
			c++
			chars = chars + string(line.Line)
		})

		assert.Equal(t, tc.linesCount, c)
		assert.Equal(t, strings.ReplaceAll(tc.input, "\n", ""), chars)

	}

}

func TestOpenFileForReading(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "readme.txt")
	require.NoError(t, os.WriteFile(path, []byte("hello\nworld"), 0o644))

	reader, size := OpenFileForReading(path)
	require.NotNil(t, reader)
	assert.Equal(t, int64(11), size)

	body, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, "hello\nworld", string(body))

	assert.Panics(t, func() { OpenFileForReading(filepath.Join(dir, "missing.txt")) })
}

func TestOpenFileForReadingWithProgress(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "progress.txt")
	require.NoError(t, os.WriteFile(path, []byte("abc"), 0o644))

	reader, size, bar := OpenFileForReadingWithProgress(path)
	require.NotNil(t, reader)
	require.NotNil(t, bar)
	defer bar.Finish()

	assert.Equal(t, int64(3), size)

	body, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, "abc", string(body))
}

func TestLineCounter(t *testing.T) {
	count, err := LineCounter(strings.NewReader("a\nb\nc\n"))
	require.NoError(t, err)
	assert.Equal(t, 3, count)

	count, err = LineCounter(strings.NewReader(""))
	require.NoError(t, err)
	assert.Equal(t, 0, count)
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestLineCounterPropagatesErrors(t *testing.T) {
	_, err := LineCounter(failingReader{})
	assert.Error(t, err)
}

func TestLineCounterWithChannelCancel(t *testing.T) {
	// enough input to need several reads: cancellation is checked between reads,
	// so a small buffer would legitimately deliver everything in one go
	var input strings.Builder
	for i := 0; i < 100_000; i++ {
		input.WriteString("line\n")
	}

	lines := 0
	err := LineCounterWithChannel(strings.NewReader(input.String()), func(line Line, cancel func()) {
		lines++
		cancel()
	})

	require.NoError(t, err)
	assert.Positive(t, lines)
	assert.Less(t, lines, 100_000, "cancelling must stop the reader before the end")
}

func TestLineCounterWithChannelWithoutTrailingNewline(t *testing.T) {
	var collected []string

	require.NoError(t, LineCounterWithChannel(strings.NewReader("a\nb"), func(line Line, cancel func()) {
		collected = append(collected, string(line.Line))
	}))

	assert.Equal(t, []string{"a", "b"}, collected)
}

func TestOpenFileForReadingWithProgressPanicsOnMissingFile(t *testing.T) {
	assert.Panics(t, func() {
		OpenFileForReadingWithProgress(filepath.Join(t.TempDir(), "missing.txt"))
	})
}

func TestLineCounterWithChannelVeryLongLine(t *testing.T) {
	// longer than the 64 KiB buffer and with no newline until the end
	long := strings.Repeat("x", 70_000)
	var collected []string

	require.NoError(t, LineCounterWithChannel(strings.NewReader(long), func(line Line, cancel func()) {
		collected = append(collected, string(line.Line))
	}))

	require.Len(t, collected, 1)
	assert.Len(t, collected[0], 70_000)
}

type chunkReader struct {
	chunks [][]byte
	index  int
}

func (r *chunkReader) Read(buffer []byte) (int, error) {
	if r.index >= len(r.chunks) {
		return 0, io.EOF
	}

	n := copy(buffer, r.chunks[r.index])
	r.index++

	return n, nil
}

func TestLineCounterWithChannelFullBufferWithoutNewline(t *testing.T) {
	full := bytes.Repeat([]byte("x"), 64*1024)
	reader := &chunkReader{chunks: [][]byte{full, []byte("tail")}}

	var collected []string
	require.NoError(t, LineCounterWithChannel(reader, func(line Line, cancel func()) {
		collected = append(collected, string(line.Line))
	}))

	require.Len(t, collected, 1)
	assert.Len(t, collected[0], 64*1024+4)
}

func TestLineCounterWithChannelEmptyReader(t *testing.T) {
	called := false

	require.NoError(t, LineCounterWithChannel(strings.NewReader(""), func(line Line, cancel func()) {
		called = true
	}))

	assert.False(t, called)
}
