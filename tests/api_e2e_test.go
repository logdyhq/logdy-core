package tests

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// startStdinLogdy starts the real binary in stdin mode with its web server on
// a free port and waits for it to be ready. It returns the web URL and the
// process stdin. The process is killed on cleanup.
func startStdinLogdy(t *testing.T, extra ...string) (string, io.WriteCloser) {
	t.Helper()

	port := freePort(t)
	args := append([]string{"stdin", "--port", port}, extra...)
	cmd := exec.Command(logdyBinary, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	stderr, err := cmd.StderrPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	ready := make(chan struct{}, 1)
	scan := func(r io.Reader) {
		s := bufio.NewScanner(r)
		for s.Scan() {
			if strings.Contains(s.Text(), "WebUI started") {
				select {
				case ready <- struct{}{}:
				default:
				}
			}
		}
	}
	go scan(stdout)
	go scan(stderr)

	select {
	case <-ready:
	case <-time.After(e2eTimeout):
		t.Fatal("logdy did not report its web server")
	}
	// the log line prints before the listener is accepting
	deadline := time.Now().Add(e2eTimeout)
	for {
		conn, err := net.DialTimeout("tcp", "127.0.0.1:"+port, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("logdy's web port never accepted: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return "http://127.0.0.1:" + port, stdin
}

// The UI's signal socket: ?signal=1 gets the new_data frame (not the rows);
// a row consumer with should_follow=true keeps getting the rows.
func TestLogdyE2E_WebSocketSignalAndRows(t *testing.T) {
	base, stdin := startStdinLogdy(t)
	wsBase := "ws" + strings.TrimPrefix(base, "http")

	signal, _, err := websocket.DefaultDialer.Dial(wsBase+"/ws?signal=1", nil)
	require.NoError(t, err)
	defer signal.Close()
	require.NoError(t, signal.SetReadDeadline(time.Now().Add(e2eTimeout)))

	var joined models.ClientJoined
	_, payload, err := signal.ReadMessage()
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(payload, &joined))
	require.Equal(t, models.MessageTypeClientJoined, joined.MessageType)

	rows, _, err := websocket.DefaultDialer.Dial(wsBase+"/ws?should_follow=true", nil)
	require.NoError(t, err)
	defer rows.Close()
	require.NoError(t, rows.SetReadDeadline(time.Now().Add(e2eTimeout)))
	_, payload, err = rows.ReadMessage()
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(payload, &joined))
	require.Equal(t, models.MessageTypeClientJoined, joined.MessageType)

	_, err = fmt.Fprintln(stdin, "e2e signal line")
	require.NoError(t, err)

	// the signal client gets the message type, newest seq and the count
	_, payload, err = signal.ReadMessage()
	require.NoError(t, err)
	var frame models.NewDataMessage
	require.NoError(t, json.Unmarshal(payload, &frame))
	assert.Equal(t, models.MessageTypeNewData, frame.MessageType)
	assert.GreaterOrEqual(t, frame.Count, int64(1))
	assert.NotZero(t, frame.Seq)

	// the row consumer still gets the line itself
	for {
		_, payload, err = rows.ReadMessage()
		require.NoError(t, err)
		var probe struct {
			MessageType string `json:"message_type"`
		}
		require.NoError(t, json.Unmarshal(payload, &probe))
		if probe.MessageType != models.MessageTypeLogBulk {
			continue
		}
		var bulk models.MessageBulk
		require.NoError(t, json.Unmarshal(payload, &bulk))
		require.NotEmpty(t, bulk.Messages)
		assert.Equal(t, "e2e signal line", bulk.Messages[len(bulk.Messages)-1].Content)
		return
	}
}

// The read API on a non-loopback bind needs the api key; the layout save needs
// the UI password and refuses a foreign origin; the websocket refuses a foreign
// origin too.
func TestLogdyE2E_AuthAndOrigin(t *testing.T) {
	base, _ := startStdinLogdy(t, "--ui-ip", "0.0.0.0", "--ui-pass", "secret", "--api-key", "testkey")
	client := &http.Client{Timeout: e2eTimeout}

	get := func(path string, header http.Header) int {
		req, err := http.NewRequest(http.MethodGet, base+path, nil)
		require.NoError(t, err)
		for k, v := range header {
			req.Header[k] = v
		}
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		return resp.StatusCode
	}

	// a non-loopback read API requires the api key
	assert.Equal(t, http.StatusUnauthorized, get("/api/v1/meta", nil), "no credentials on 0.0.0.0")
	assert.Equal(t, http.StatusUnauthorized, get("/api/v1/meta", http.Header{"Authorization": {"Bearer wrong"}}))
	assert.Equal(t, http.StatusOK, get("/api/v1/meta", http.Header{"Authorization": {"Bearer testkey"}}))
	assert.Equal(t, http.StatusOK, get("/api/v1/meta?password=secret", nil), "the UI password works too")

	post := func(path, origin, body string) int {
		req, err := http.NewRequest(http.MethodPost, base+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		return resp.StatusCode
	}
	layout := `{"layout":"{\"name\":\"e2e\"}"}`

	assert.Equal(t, http.StatusForbidden, post("/api/config/save", "", layout), "no password")
	assert.Equal(t, http.StatusForbidden, post("/api/config/save?password=secret", "http://evil.example", layout), "cross-origin")
	assert.Equal(t, http.StatusOK, post("/api/config/save?password=secret", base, layout), "the page itself")

	// a page on another origin cannot open the websocket
	wsBase := "ws" + strings.TrimPrefix(base, "http")
	_, resp, err := websocket.DefaultDialer.Dial(wsBase+"/ws?should_follow=true", http.Header{"Origin": {"http://evil.example"}})
	require.Error(t, err)
	if resp != nil {
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	}

	// with the UI password but no api key, a non-loopback read API still needs
	// the password: the loopback exception does not apply
	base2, _ := startStdinLogdy(t, "--ui-ip", "0.0.0.0", "--ui-pass", "secret")
	resp2, err := client.Get(base2 + "/api/v1/meta")
	require.NoError(t, err)
	defer resp2.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp2.StatusCode, "read API without the key or password on 0.0.0.0")
	resp3, err := client.Get(base2 + "/api/v1/meta?password=secret")
	require.NoError(t, err)
	defer resp3.Body.Close()
	assert.Equal(t, http.StatusOK, resp3.StatusCode)
}
