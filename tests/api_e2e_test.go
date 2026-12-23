package tests

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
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
	dir := t.TempDir()
	args := append([]string{"stdin", "--port", port, "--no-analytics", "--no-updates",
		"--content-dir", filepath.Join(dir, "content")}, extra...)
	cmd := exec.Command(logdyBinary, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Dir = dir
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

	// with the UI password and no api key, loopback does not exempt the read
	// API either: a reverse proxy on the same host talks to Logdy over loopback
	base3, _ := startStdinLogdy(t, "--ui-pass", "secret")
	resp4, err := client.Get(base3 + "/api/v1/meta")
	require.NoError(t, err)
	defer resp4.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp4.StatusCode, "read API without the password on loopback")
	resp5, err := client.Get(base3 + "/api/v1/meta?password=secret")
	require.NoError(t, err)
	defer resp5.Body.Close()
	assert.Equal(t, http.StatusOK, resp5.StatusCode)
}

// waitMeta polls /api/v1/meta until cond accepts the body. The meta endpoint
// does not reset the reaper's idle countdown, which is why it is the poll used
// by the reaper test.
func waitMeta(t *testing.T, base string, cond func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(e2eTimeout)
	var last map[string]any
	for time.Now().Before(deadline) {
		resp, err := http.Get(base + "/api/v1/meta")
		if err == nil {
			var m map[string]any
			err = json.NewDecoder(resp.Body).Decode(&m)
			resp.Body.Close()
			if err == nil {
				last = m
				if cond(m) {
					return m
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("meta condition not met; last body: %v", last)
	return nil
}

// getJSON fetches and decodes an API response.
func getJSON(t *testing.T, url string) map[string]any {
	t.Helper()
	resp, err := http.Get(url)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, "GET %s", url)
	var m map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&m))
	return m
}

// Buffer limits: the record cap evicts the oldest, reports the dropped count
// and the retained window, and the runtime endpoint changes the limit.
func TestLogdyE2E_BufferLimitsAndStats(t *testing.T) {
	base, stdin := startStdinLogdy(t, "--max-message-count", "5", "--source-reaper=false")
	for i := 1; i <= 12; i++ {
		_, err := fmt.Fprintf(stdin, "line %d\n", i)
		require.NoError(t, err)
	}

	meta := waitMeta(t, base, func(m map[string]any) bool { return m["records"] == float64(5) })
	assert.Equal(t, float64(5), meta["records_limit"])
	assert.Equal(t, float64(7), meta["dropped_total"])
	assert.Equal(t, float64(8), meta["first_seq"])
	assert.Equal(t, float64(12), meta["last_seq"])
	assert.Equal(t, float64(13), meta["next_seq"])

	req, err := http.NewRequest(http.MethodPost, base+"/api/v1/buffer", strings.NewReader(`{"records":3,"bytes":0}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	meta = waitMeta(t, base, func(m map[string]any) bool { return m["records"] == float64(3) })
	assert.Equal(t, float64(3), meta["records_limit"])
}

// Declarative columns render server-side cells, the faceted column counts over
// the whole buffer, the selection filters by the index, and columns=0 opts out.
func TestLogdyE2E_DeclarativeColumnsAndFacets(t *testing.T) {
	dir := t.TempDir()
	layout := `{"name":"e2e","columns":[
		{"id":"level","name":"Level","from":"level","type":"string","faceted":true},
		{"id":"ms","name":"Duration","from":"ms","type":"number"},
		{"id":"when","name":"When","from":"when","type":"timestamp","dateFormat":"2006-01-02 15:04:05"}]}`
	configPath := filepath.Join(dir, "layout.json")
	require.NoError(t, os.WriteFile(configPath, []byte(layout), 0o600))

	base, stdin := startStdinLogdy(t, "--config", configPath, "--source-reaper=false")
	feed := []string{
		`{"level":"error","ms":12,"when":"2026-12-21 10:00:00"}`,
		`{"level":"info","ms":40,"when":"2026-12-21 10:00:01"}`,
		`{"level":"error","ms":7,"when":"not-a-date"}`,
		`{"ms":3}`,
	}
	for _, line := range feed {
		_, err := fmt.Fprintln(stdin, line)
		require.NoError(t, err)
	}

	meta := waitMeta(t, base, func(m map[string]any) bool { return m["records"] == float64(4) })
	cols, ok := meta["columns"].([]any)
	require.True(t, ok, "meta.columns: %v", meta["columns"])
	assert.Len(t, cols, 3)
	assert.NotContains(t, meta, "columns_error")

	// newest first: the 4th record (missing level) is first
	page := getJSON(t, base+"/api/v1/records?limit=10&order=desc")
	records, ok := page["items"].([]any)
	require.True(t, ok)
	require.Len(t, records, 4)
	bySeq := map[float64]map[string]any{}
	for _, raw := range records {
		rec := raw.(map[string]any)
		bySeq[rec["seq"].(float64)] = rec
	}
	// the last fed record is the newest: level missing -> empty cell
	newest := bySeq[4.0]
	cell := newest["columns"].(map[string]any)["level"].(map[string]any)
	assert.Equal(t, "", cellText(cell))

	// the first record: level error, ms 12, when rendered from the timestamp
	first := bySeq[1.0]
	cols1 := first["columns"].(map[string]any)
	assert.Equal(t, "error", cellText(cols1["level"].(map[string]any)))
	assert.Equal(t, "12", cellText(cols1["ms"].(map[string]any)))
	assert.Contains(t, cellText(cols1["when"].(map[string]any)), "2026-12-21")
	// the malformed date is an error cell, not a failed page
	third := bySeq[3.0]
	whenCell := third["columns"].(map[string]any)["when"].(map[string]any)
	assert.NotEmpty(t, whenCell["error"], "cells: %v", third["columns"])
	assert.Empty(t, cellText(whenCell), "an error cell carries no text")

	// facets over the whole buffer
	facets := getJSON(t, base+"/api/v1/facets")
	levels := facets["facets"].(map[string]any)["Level"].([]any)
	counts := map[string]float64{}
	for _, raw := range levels {
		v := raw.(map[string]any)
		counts[v["value"].(string)] = v["count"].(float64)
	}
	assert.Equal(t, float64(2), counts["error"])
	assert.Equal(t, float64(1), counts["info"])

	// the facet selection is applied through the index
	selected := getJSON(t, base+"/api/v1/records?facet=Level:error&limit=10&order=desc")
	assert.Equal(t, float64(2), selected["returned"])

	// columns=0 opts out of the rendering
	plain := getJSON(t, base+"/api/v1/records?limit=1&columns=0")
	plainRec := plain["items"].([]any)[0].(map[string]any)
	_, hasColumns := plainRec["columns"]
	assert.False(t, hasColumns, "columns=0 should omit the rendered columns")
}

// The reaper clears an idle buffer after the configured window; a data read
// resets the countdown, and the next record starts a fresh window.
func TestLogdyE2E_ReaperClearsAnIdleBuffer(t *testing.T) {
	base, stdin := startStdinLogdy(t, "--source-reaper-idle", "1s")
	for i := 1; i <= 3; i++ {
		_, err := fmt.Fprintln(stdin, fmt.Sprintf("line %d", i))
		require.NoError(t, err)
	}
	waitMeta(t, base, func(m map[string]any) bool { return m["records"] == float64(3) })

	resp, err := http.Get(base + "/api/v1/records?limit=10")
	require.NoError(t, err)
	resp.Body.Close()

	// only the meta poll (which does not reset the countdown) from here on
	waitMeta(t, base, func(m map[string]any) bool { return m["records"] == float64(0) })

	_, err = fmt.Fprintln(stdin, "after the clear")
	require.NoError(t, err)
	waitMeta(t, base, func(m map[string]any) bool { return m["records"] == float64(1) })
}

// The default scan budget leaves records beyond the tail unseen; scan=all
// walks the whole window.
func TestLogdyE2E_FullBufferSearch(t *testing.T) {
	base, stdin := startStdinLogdy(t, "--max-message-count", "30000", "--buffer-size", "64M", "--source-reaper=false")
	for i := 0; i < 20050; i++ {
		_, err := fmt.Fprintf(stdin, `{"msg":"line %d","needle":%v}`+"\n", i, i == 0)
		require.NoError(t, err)
	}
	waitMeta(t, base, func(m map[string]any) bool { return m["records"] == float64(20050) })

	q := "q=data.needle%20%3D%3D%20true"
	defaultScan := getJSON(t, base+"/api/v1/records?limit=10&"+q)
	assert.Equal(t, float64(0), defaultScan["returned"], "the default scan cannot reach the first record")

	fullScan := getJSON(t, base+"/api/v1/records?limit=10&scan=all&"+q)
	assert.Equal(t, float64(1), fullScan["returned"], "scan=all must find the first record")
	assert.GreaterOrEqual(t, fullScan["scanned"].(float64), float64(20050))
}

// cellText reads a cell's text, which the JSON omits when it is empty.
func cellText(cell map[string]any) string {
	if t, ok := cell["text"].(string); ok {
		return t
	}
	return ""
}
