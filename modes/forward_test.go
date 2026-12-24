package modes

import (
	"bufio"
	"errors"
	"io"
	"net"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	. "github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// listenOnAFreePort binds 127.0.0.1:0 and returns the listener plus the port the
// forward command should dial. Fixed ports make this test collide with anything
// else on the machine (and with a previous, leaked run of itself).
func listenOnAFreePort(t *testing.T) (net.Listener, string) {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	t.Cleanup(func() { _ = listener.Close() })

	_, port, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)

	return listener, port
}

func TestConsumeStdinAndForwardToPort(t *testing.T) {

	msgReceived := []string{}
	wg := sync.WaitGroup{}
	wgServer := sync.WaitGroup{}
	wg.Add(2)
	wgServer.Add(1)
	listener, port := listenOnAFreePort(t)

	go func() {
		l := listener
		wgServer.Done()
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			defer conn.Close()

			scanner := bufio.NewScanner(conn)

			for scanner.Scan() {
				msgReceived = append(msgReceived, scanner.Text())
				wg.Done()
			}

		}
	}()

	userInput := "lineA\nlineB\n"

	funcDefer, err := mockStdin(t, userInput)

	if err != nil {
		t.Fatal(err)
	}

	defer funcDefer()

	wgServer.Wait()
	ConsumeStdinAndForwardToPort("", port)

	wg.Wait()

	assert.Equal(t, len(msgReceived), 2)
	assert.Equal(t, msgReceived[0], "lineA")
	assert.Equal(t, msgReceived[1], "lineB")
}

func TestConsumeStdinAndForwardToPortLong(t *testing.T) {
	msgReceived := []string{}
	wg := sync.WaitGroup{}
	wgServer := sync.WaitGroup{}
	wg.Add(1)
	wgServer.Add(1)
	listener, port := listenOnAFreePort(t)

	go func() {
		l := listener
		wgServer.Done()

		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		scanner := bufio.NewScanner(conn)
		scanner.Scan()
		msgReceived = append(msgReceived, scanner.Text())
		wg.Done()
	}()

	userInput := "b" + strings.Repeat("a", 9999)

	funcDefer, err := mockStdin(t, userInput)

	if err != nil {
		t.Fatal(err)
	}

	defer funcDefer()

	wgServer.Wait()
	ConsumeStdinAndForwardToPort("", port)

	wg.Wait()

	assert.Equal(t, len(msgReceived), 1)
	if !assert.Equal(t, len(msgReceived[0]), len(userInput)) {
		return
	}
	assert.Equal(t, userInput, msgReceived[0])
}

func TestConsumeStdinAndForwardToPortEofLine(t *testing.T) {
	stubLoggerOut := StubLoggingWriter{
		outputs1: []int{0},
		outputs2: []error{nil},
	}
	oldLoggerOut := utils.Logger.Out
	utils.Logger.Out = &stubLoggerOut
	defer func() { utils.Logger.Out = oldLoggerOut }()

	msgReceived := ""
	wg := sync.WaitGroup{}
	wgServer := sync.WaitGroup{}
	wg.Add(1)
	wgServer.Add(1)
	listener, port := listenOnAFreePort(t)

	go func() {
		l := listener
		wgServer.Done()

		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		scanner := bufio.NewScanner(conn)
		scanner.Scan()
		msgReceived = scanner.Text()
		wg.Done()
	}()

	userInput := "11111"

	funcStdinDefer, err := mockStdin(t, userInput)
	if err != nil {
		t.Fatal(err)
	}
	defer funcStdinDefer()

	wgServer.Wait()
	ConsumeStdinAndForwardToPort("", port)
	wg.Wait()

	if !assert.Equal(t, userInput, msgReceived) {
		return
	}
	messages := stubLoggerOut.InputFieldsAsStrings(t, "msg")
	assert.Equal(t, []string{`"Accept stdin and forward to port"`}, messages)
}

func TestConsumeStdin(t *testing.T) {
	userInput := "line1\nline2"

	funcDefer, err := mockStdin(t, userInput)
	if err != nil {
		t.Fatal(err)
	}

	defer funcDefer()

	ch := make(chan Message, 10)
	go ConsumeStdin(ch)

	i := 0
	for {
		i++
		msg := <-ch
		if i == 1 {
			assert.Equal(t, "line1", msg.Content)
		}
		if i == 2 {
			assert.Equal(t, "line2", msg.Content)
			break
		}
	}

	assert.Equal(t, 2, i)
}

func TestConsumeStdinLong(t *testing.T) {
	userInput := "b" + strings.Repeat("a", 9999)

	funcDefer, err := mockStdin(t, userInput)
	if err != nil {
		t.Fatal(err)
	}

	defer funcDefer()

	ch := make(chan Message, 10)
	go ConsumeStdin(ch)

	msg := <-ch
	if !assert.Equal(t, len(userInput), len(msg.Content)) {
		return
	}
	assert.Equal(t, userInput, msg.Content)
}

func mockStdin(t *testing.T, dummyInput string) (funcDefer func(), err error) {
	t.Helper()

	oldOsStdin := os.Stdin

	tmpfile, err := os.CreateTemp(t.TempDir(), t.Name())
	if err != nil {
		return nil, err
	}

	content := []byte(dummyInput)

	if _, err := tmpfile.Write(content); err != nil {
		return nil, err
	}

	if _, err := tmpfile.Seek(0, 0); err != nil {
		return nil, err
	}

	// Set stdin to the temp file
	os.Stdin = tmpfile

	return func() {
		// clean up
		os.Stdin = oldOsStdin
		os.Remove(tmpfile.Name())
	}, nil
}

type StubLoggingWriter struct {
	inputs      [][]byte
	outputs1    []int
	outputs2    []error
	timesCalled int
}

var _ io.Writer = (*StubLoggingWriter)(nil)

func (s *StubLoggingWriter) Write(b []byte) (n int, err error) {
	s.inputs = append(s.inputs, b)
	idx := min(len(s.outputs1)-1, len(s.outputs2)-1, s.timesCalled)
	n = s.outputs1[idx]
	err = s.outputs2[idx]
	s.timesCalled++
	return n, err
}

func (s *StubLoggingWriter) InputFieldsAsStrings(t *testing.T, fieldName string) []string {
	t.Helper()
	var messages []string
	for _, v := range s.inputs {
		message := loggingValue(t, string(v), fieldName)
		messages = append(messages, message)
	}
	return messages
}

func loggingValue(t *testing.T, logEntry string, field string) string {
	t.Helper()
	if logEntry[len(logEntry)-1] == '\n' {
		logEntry = logEntry[0 : len(logEntry)-1]
	}
	r, err := regexp.Compile(`[a-zA-Z]+=(?:[a-zA-Z0-9]+|(?:\"[\w\s:\.]+\"))`)
	if err != nil {
		t.Fatalf("failed to compile regex: %v", err)
	}
	entries := r.FindAll(([]byte)(logEntry), -1)
	for _, v := range entries {
		equalsIndex := strings.Index(string(v), "=")
		key := string(v[0:equalsIndex])
		value := string(v[equalsIndex+1:])
		if key == field {
			return value
		}
	}
	t.Fatalf("expected logging field to have key %v but was not found", field)
	return ""
}

func TestReadFullLineReturnsEOF(t *testing.T) {
	reader := bufio.NewReader(strings.NewReader(""))

	_, err := readFullLine(reader)
	assert.Equal(t, io.EOF, err)
}

func TestReadFullLineHandlesLongLines(t *testing.T) {
	long := strings.Repeat("x", 200_000)
	reader := bufio.NewReader(strings.NewReader(long + "\n"))

	line, err := readFullLine(reader)
	assert.NoError(t, err)
	assert.Len(t, line, len(long))
}

func TestConsumeStdinAndForwardToPortPanicsOnBadAddress(t *testing.T) {
	assert.Panics(t, func() {
		ConsumeStdinAndForwardToPort("127.0.0.1", "1")
	})
}

func TestConsumeStdinStopsOnReadErrors(t *testing.T) {
	previousStdin := os.Stdin
	t.Cleanup(func() { os.Stdin = previousStdin })

	// a closed pipe makes the reader fail immediately
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	require.NoError(t, writer.Close())
	os.Stdin = reader

	ch := make(chan Message, 1)

	assert.NotPanics(t, func() { ConsumeStdin(ch) })
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

// A read that fails is reported rather than silently ending the stream.
func TestReadLinesReturnsAReadError(t *testing.T) {
	err := ReadLines(failingReader{}, func(string) {})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read failed")

	// an empty stream is fine: the last line need not end in a newline
	var lines []string
	require.NoError(t, ReadLines(strings.NewReader("a"), func(line string) { lines = append(lines, line) }))
	assert.Equal(t, []string{"a"}, lines)
}
