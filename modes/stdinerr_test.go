package modes

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	. "github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadOutputProducesLines(t *testing.T) {
	ch := make(chan Message, 4)

	readOutput(strings.NewReader("one\ntwo\n"), ch, MessageTypeStderr)

	first := <-ch
	assert.Equal(t, "one", first.Content)
	assert.Equal(t, MessageTypeStderr, first.Mtype)

	second := <-ch
	assert.Equal(t, "two", second.Content)
}

func TestStartCmdCapturesStdoutAndStderr(t *testing.T) {
	ch := make(chan Message, 8)

	StartCmd(ch, "sh", []string{"-c", "echo out; echo err 1>&2"})

	var contents []string
	deadline := time.After(5 * time.Second)
	for len(contents) < 2 {
		select {
		case msg := <-ch:
			contents = append(contents, msg.Content)
		case <-deadline:
			t.Fatalf("timed out waiting for the command output, got %v", contents)
		}
	}

	assert.ElementsMatch(t, []string{"out", "err"}, contents)
}

func TestStartCmdReportsAMissingBinary(t *testing.T) {
	ch := make(chan Message, 1)

	StartCmd(ch, "/definitely/not/a/binary", nil)

	select {
	case msg := <-ch:
		t.Fatalf("unexpected message %q", msg.Content)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestReadFullLineJoinsPrefixedReads(t *testing.T) {
	reader := bufioReaderFor("a" + strings.Repeat("b", 8192) + "\nsecond\n")

	line, err := readFullLine(reader)
	require.NoError(t, err)
	assert.Len(t, line, 8193)
	assert.Equal(t, byte('a'), line[0])

	line, err = readFullLine(reader)
	require.NoError(t, err)
	assert.Equal(t, "second", string(line))
}

func TestStartCmdPipeFailures(t *testing.T) {
	ch := make(chan Message, 1)

	withStdout := exec.Command("echo", "hi")
	withStdout.Stdout = os.Stdout
	startCmd(withStdout, ch)

	withStderr := exec.Command("echo", "hi")
	withStderr.Stderr = os.Stderr
	startCmd(withStderr, ch)

	select {
	case msg := <-ch:
		t.Fatalf("unexpected message %q", msg.Content)
	case <-time.After(200 * time.Millisecond):
	}
}

// A command's output line is not limited to the 64 KB token a bufio.Scanner
// allows: a long JSON line is one line, and the lines after it still arrive.
func TestReadOutputReadsALongLine(t *testing.T) {
	ch := make(chan Message, 8)
	long := strings.Repeat("x", 256*1024)

	readOutput(strings.NewReader(long+"\nafter\n"), ch, MessageTypeStdout)

	first := <-ch
	assert.Equal(t, long, first.Content, "the long line arrives whole")
	second := <-ch
	assert.Equal(t, "after", second.Content, "the reader keeps going after it")
}
