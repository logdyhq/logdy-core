package tests

import (
	"bufio"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestLogdyE2E_Socket(t *testing.T) {
	// Channel for collecting messages. The process prints its startup lines
	// (listeners, arena, WebUI, debug listener) and one line per accepted
	// connection before the test's own messages; a 10-deep buffer dropped them
	// and the test timed out waiting for output that had been produced.
	msgChan := make(chan string, 100)

	// Setup wait group for message sending
	var wg sync.WaitGroup
	var wgReady sync.WaitGroup
	wgReady.Add(1)
	wg.Add(3) // Expect 3 messages (1 from each port)

	ports := freePorts(t, 3)

	// Start logdy process with -t flag for stdout output
	cmd := exec.Command(logdyBinary, append([]string{"socket", "-t", "--port", "0"}, ports...)...)
	// Get stdout pipe for verifying messages
	stdout, err := cmd.StdoutPipe()
	assert.NoError(t, err)
	stderr, err := cmd.StderrPipe()
	assert.NoError(t, err)

	// Start reading stdout in background
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.Contains(line, `WebUI started`) {
				wgReady.Done()
			}
			select {
			case msgChan <- line:
				// Message sent to channel
			default:
				// Channel full, ignore additional messages
			}
		}
	}()

	go func() {
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			line := scanner.Text()
			if line != "exit status 1" {
				t.Log(line)
				t.Error("Stderr produced content!")
				// The web server runs on --port 0 so this suite does not collide with a
				// Logdy instance (or anything else) already listening on 8080.
				// the previous test has not closed the process lsof -i :8080
				return
			}
		}
	}()

	// Start the process
	err = cmd.Start()
	assert.NoError(t, err)
	// kill the process on every path: t.Fatal skips the cleanup below and
	// leaked the socket servers (and the debug port) for the rest of the run
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	// Give the process more time to start up and initialize all socket servers
	wgReady.Wait()
	time.Sleep(1 * time.Second)

	// Send test messages to each port
	for _, port := range ports {
		// Try to connect with retries
		var conn net.Conn
		for retries := 0; retries < 3; retries++ {
			conn, err = net.Dial("tcp", fmt.Sprintf("localhost:%s", port))
			if err == nil {
				break
			}
			time.Sleep(1 * time.Millisecond)
		}
		assert.NoError(t, err, "Failed to connect to port %s after retries", port)

		if conn != nil {
			message := fmt.Sprintf("test message on port %s", port)
			_, err = fmt.Fprintln(conn, message)
			assert.NoError(t, err)
			conn.Close()
			wg.Done()
		}
	}

	// Wait with timeout for messages to be sent
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		// Success - all messages sent
	case <-time.After(e2eTimeout):
		t.Fatal("Timeout waiting for messages to be sent")
	}

	// Collect received messages
	var msgReceived []string
	timeout := time.After(e2eTimeout)

	for len(msgReceived) < 3 {
		select {
		case msg := <-msgChan:
			if strings.Contains(msg, "test message on port") {
				msgReceived = append(msgReceived, msg)
			}
		case <-timeout:
			t.Fatal("Timeout waiting for messages to be received")
		}
	}

	// Verify we received a message from every port. The sends are concurrent,
	// so the receive order follows whichever socket the process read first —
	// it is not the order of the ports slice (this assertion used to compare
	// msgReceived[i] with ports[i] and flaked whenever two arrivals swapped).
	assert.Equal(t, len(ports), len(msgReceived), "Expected %d messages, got %d", len(ports), len(msgReceived))
	for _, port := range ports {
		expectedMsg := fmt.Sprintf("test message on port %s", port)
		found := false
		for _, msg := range msgReceived {
			if strings.Contains(msg, expectedMsg) {
				found = true
				break
			}
		}
		assert.True(t, found, "no message for %s in %v", port, msgReceived)
	}
}
