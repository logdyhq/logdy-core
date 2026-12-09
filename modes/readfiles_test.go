package modes

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	. "github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadFilesReadsEveryLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(path, []byte("first\nsecond\nthird"), 0o644))

	ch := make(chan Message, 8)
	ReadFiles(ch, []string{path})

	close(ch)
	var contents []string
	for msg := range ch {
		contents = append(contents, msg.Content)
		if msg.Origin != nil {
			assert.Equal(t, path, msg.Origin.File)
		}
	}

	assert.Equal(t, []string{"first", "second", "third"}, contents)
}

func TestReadFilesSkipsMissingFiles(t *testing.T) {
	ch := make(chan Message, 1)

	ReadFiles(ch, []string{filepath.Join(t.TempDir(), "missing.log")})

	select {
	case msg := <-ch:
		t.Fatalf("unexpected message %q", msg.Content)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestBufioReaderForHelper(t *testing.T) {
	// keeps the helper honest: it must return a reader that can see both lines
	reader := bufioReaderFor("a\nb\n")
	assert.NotNil(t, reader)
	assert.Equal(t, "a\nb\n", readAllString(reader))
}

func bufioReaderFor(body string) *bufio.Reader {
	return bufio.NewReader(strings.NewReader(body))
}

func readAllString(reader *bufio.Reader) string {
	var builder strings.Builder
	for {
		line, err := readFullLine(reader)
		if err != nil {
			break
		}
		builder.Write(line)
		builder.WriteString("\n")
	}

	return builder.String()
}
