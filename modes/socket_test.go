package modes

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	. "github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHandleConnectionProducesMessages(t *testing.T) {
	ch := make(chan Message, 4)

	server, client := net.Pipe()
	defer client.Close()

	go handleConnection(server, ch, "8475")

	_, err := client.Write([]byte("first line\nsecond line\n"))
	require.NoError(t, err)
	require.NoError(t, client.Close())

	first := <-ch
	assert.Equal(t, "first line", first.Content)
	assert.Equal(t, MessageTypeStdout, first.Mtype)
	require.NotNil(t, first.Origin)
	assert.Equal(t, "8475", first.Origin.Port)

	second := <-ch
	assert.Equal(t, "second line", second.Content)
}

func TestServeSocketConnectionsAcceptsClients(t *testing.T) {
	ch := make(chan Message, 4)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	go serveSocketConnections(ch, listener, "9000")

	conn, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)

	_, err = conn.Write([]byte("over tcp\n"))
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	select {
	case msg := <-ch:
		assert.Equal(t, "over tcp", msg.Content)
		assert.Equal(t, "9000", msg.Origin.Port)
	case <-time.After(2 * time.Second):
		t.Fatal("no message received from the socket server")
	}
}

func TestServeSocketConnectionsStopsWhenTheListenerCloses(t *testing.T) {
	ch := make(chan Message, 1)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	done := make(chan struct{})
	go func() {
		serveSocketConnections(ch, listener, "9001")
		close(done)
	}()

	require.NoError(t, listener.Close())

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the accept loop did not stop after the listener closed")
	}
}

func TestStartSocketServerReturnsBindErrors(t *testing.T) {
	ch := make(chan Message, 1)

	// occupy a port, then ask the server to bind it
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer busy.Close()

	port := fmt.Sprint(busy.Addr().(*net.TCPAddr).Port)
	err = startSocketServer(ch, "127.0.0.1", port)
	assert.Error(t, err, "binding an occupied port must be reported")
}

func TestStartSocketServerServesUntilThePortIsTaken(t *testing.T) {
	ch := make(chan Message, 4)

	probe, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := fmt.Sprint(probe.Addr().(*net.TCPAddr).Port)
	require.NoError(t, probe.Close())

	done := make(chan error, 1)
	go func() { done <- startSocketServer(ch, "127.0.0.1", port) }()

	var conn net.Conn
	require.Eventually(t, func() bool {
		conn, err = net.Dial("tcp", "127.0.0.1:"+port)
		return err == nil
	}, 2*time.Second, 20*time.Millisecond)

	_, err = conn.Write([]byte("hello socket\n"))
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	select {
	case msg := <-ch:
		assert.Equal(t, "hello socket", msg.Content)
	case <-time.After(2 * time.Second):
		t.Fatal("no message received")
	}
}

func TestStartSocketServersServesOnAFreePort(t *testing.T) {
	ch := make(chan Message, 4)

	ports := freePorts(t, 1)

	StartSocketServers(ch, "127.0.0.1", ports)

	var conn net.Conn
	var err error
	require.Eventually(t, func() bool {
		conn, err = net.Dial("tcp", "127.0.0.1:"+ports[0])
		return err == nil
	}, 2*time.Second, 20*time.Millisecond)

	_, err = conn.Write([]byte("started\n"))
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	select {
	case msg := <-ch:
		assert.Equal(t, "started", msg.Content)
	case <-time.After(2 * time.Second):
		t.Fatal("no message received")
	}
}

// freePorts reserves n distinct ephemeral ports for the tests in this package.
func freePorts(t *testing.T, n int) []string {
	t.Helper()

	listeners := make([]net.Listener, 0, n)
	ports := make([]string, 0, n)

	for i := 0; i < n; i++ {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)

		listeners = append(listeners, listener)
		ports = append(ports, fmt.Sprint(listener.Addr().(*net.TCPAddr).Port))
	}

	for _, listener := range listeners {
		require.NoError(t, listener.Close())
	}

	return ports
}

// A busy port must take the process down (exit code 1) rather than leaving a
// socket server silently missing. Run in a child process so the test binary
// survives the os.Exit.
func TestStartSocketServersExitsWhenThePortIsBusy(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer busy.Close()

	port := fmt.Sprint(busy.Addr().(*net.TCPAddr).Port)

	cmd := exec.Command(os.Args[0], "-test.run=TestSocketServerHelperProcess")
	cmd.Env = append(os.Environ(), "LOGDY_HELPER=socket", "LOGDY_HELPER_PORT="+port)

	err = cmd.Run()

	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	assert.Equal(t, 1, exitErr.ExitCode())
}

func TestSocketServerHelperProcess(t *testing.T) {
	if os.Getenv("LOGDY_HELPER") != "socket" {
		t.Skip("helper process only")
	}

	ch := make(chan Message, 1)
	StartSocketServers(ch, "127.0.0.1", []string{os.Getenv("LOGDY_HELPER_PORT")})
	time.Sleep(2 * time.Second)
}

// A socket line is not limited to the 64 KB token a bufio.Scanner allows: a
// long log line arrives whole and the next line still follows it.
func TestHandleConnectionReadsALongLine(t *testing.T) {
	ch := make(chan Message, 8)
	long := strings.Repeat("y", 256*1024)

	server, client := net.Pipe()
	defer client.Close()

	go handleConnection(server, ch, "8475")

	_, err := client.Write([]byte(long + "\nafter\n"))
	require.NoError(t, err)
	require.NoError(t, client.Close())

	first := <-ch
	assert.Equal(t, long, first.Content, "the long line arrives whole")
	second := <-ch
	assert.Equal(t, "after", second.Content, "the connection keeps reading after it")
}
