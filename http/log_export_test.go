package http

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
)

func testMessage(idx int) Message {
	return Message{
		Id:      strconv.Itoa(idx),
		Mtype:   MessageTypeStdout,
		Content: fmt.Sprintf("line %d", idx),
		Ts:      int64(1700000000000 + idx),
	}
}

func testClientsWithMessages(t *testing.T, count int) *ClientsStruct {
	t.Helper()

	ch := make(chan Message)
	clients := NewClients(ch, 1000)

	for i := 0; i < count; i++ {
		ch <- testMessage(i)
	}

	waitForMessageCount(t, clients, count)

	return clients
}

func waitForMessageCount(t *testing.T, clients *ClientsStruct, count int) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for clients.Stats().Count < count {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d messages, got %d", count, clients.Stats().Count)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestParseExportRequest(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		format  string
		limit   int
		wantErr bool
	}{
		{name: "defaults to jsonl", raw: "", format: ExportFormatJSONL, limit: 0},
		{name: "explicit jsonl", raw: "?format=jsonl", format: ExportFormatJSONL},
		{name: "csv", raw: "?format=csv", format: ExportFormatCSV},
		{name: "case insensitive and trimmed", raw: "?format=+CSV+", format: ExportFormatCSV},
		{name: "limit", raw: "?limit=10", format: ExportFormatJSONL, limit: 10},
		{name: "zero limit means all", raw: "?limit=0", format: ExportFormatJSONL, limit: 0},
		{name: "unsupported format", raw: "?format=xml", wantErr: true},
		{name: "non numeric limit", raw: "?limit=abc", wantErr: true},
		{name: "negative limit", raw: "?limit=-5", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api/log/download"+tt.raw, nil)
			req, err := parseExportRequest(r)

			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %+v", req)
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if req.Format != tt.format {
				t.Fatalf("expected format %q, got %q", tt.format, req.Format)
			}
			if req.Limit != tt.limit {
				t.Fatalf("expected limit %d, got %d", tt.limit, req.Limit)
			}
		})
	}
}

// limit=10 must cost 10 messages, not a copy of the whole ring. The old
// handler snapshotted the entire buffer and sliced afterwards, which is what
// made a small export on a large buffer allocate tens of megabytes.
func TestLogDownloadLimitDoesNotCopyTheRing(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping ring-sized test in short mode")
	}

	ch := make(chan Message, 40_000)
	clients := NewClients(ch, 100_000)

	line := strings.Repeat("z", 256)
	for i := 0; i < 20_000; i++ {
		ch <- Message{Id: strconv.Itoa(i), Content: line}
	}
	waitForTotal(t, clients, 20_000)

	handler := handleLogDownload(clients, "")
	req := httptest.NewRequest(http.MethodGet, "/api/log/download?format=jsonl&limit=10", nil)

	recorder := httptest.NewRecorder()
	handler(recorder, req) // warm up

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)

	recorder = httptest.NewRecorder()
	handler(recorder, req)

	runtime.ReadMemStats(&after)

	if got := strings.Count(strings.TrimSpace(recorder.Body.String()), "\n") + 1; got != 10 {
		t.Fatalf("expected 10 exported lines, got %d", got)
	}

	allocated := after.TotalAlloc - before.TotalAlloc
	if allocated > 1<<20 {
		t.Fatalf("limit=10 allocated %d bytes over a 20k message ring; a full-ring copy would be ~%d",
			allocated, 20_000*256)
	}
}

func TestExportFileNameAndContentType(t *testing.T) {
	ts := time.Date(2026, 12, 8, 19, 30, 45, 0, time.UTC)

	if got, want := exportFileName(ExportFormatCSV, ts), "logdy-20261208-193045.csv"; got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
	if got, want := exportFileName(ExportFormatJSONL, ts), "logdy-20261208-193045.jsonl"; got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
	if got := exportContentType(ExportFormatCSV); !strings.HasPrefix(got, "text/csv") {
		t.Fatalf("unexpected csv content type %q", got)
	}
	if got := exportContentType(ExportFormatJSONL); !strings.HasPrefix(got, "application/x-ndjson") {
		t.Fatalf("unexpected jsonl content type %q", got)
	}
}

func TestWriteMessagesJSONL(t *testing.T) {
	msgs := []Message{testMessage(0), testMessage(1), testMessage(2)}

	var buf bytes.Buffer
	if err := writeMessagesJSONL(&buf, msgs); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 lines, got %d: %q", len(lines), buf.String())
	}

	for i, line := range lines {
		var decoded Message
		if err := json.Unmarshal([]byte(line), &decoded); err != nil {
			t.Fatalf("line %d is not valid json: %v", i, err)
		}
		if decoded.Id != msgs[i].Id || decoded.Content != msgs[i].Content {
			t.Fatalf("line %d round trip mismatch: %+v", i, decoded)
		}
	}
}

func TestWriteMessagesCSV(t *testing.T) {
	msgs := []Message{
		{
			Id:      "a",
			Mtype:   MessageTypeStderr,
			Content: `quoted "value", with comma`,
			Ts:      1700000000123,
			Origin:  &MessageOrigin{File: "/var/log/nginx.log", Port: "8080", ApiSource: "k8s"},
		},
		{
			Id:      "b",
			Mtype:   MessageTypeStdout,
			Content: "multi\nline",
			Ts:      1700000000456,
		},
	}

	var buf bytes.Buffer
	if err := writeMessagesCSV(&buf, msgs); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatalf("written csv is not parsable: %v", err)
	}

	if len(rows) != 3 {
		t.Fatalf("expected a header and 2 rows, got %d", len(rows))
	}

	if !eqRow(rows[0], exportCSVHeader) {
		t.Fatalf("unexpected header: %v", rows[0])
	}

	want := []string{"a", "1700000000123", "2023-11-14T22:13:20.123Z", "2", "/var/log/nginx.log", "8080", "k8s", `quoted "value", with comma`}
	if !eqRow(rows[1], want) {
		t.Fatalf("unexpected first row:\nwant %v\ngot  %v", want, rows[1])
	}

	// messages without an origin still produce empty origin columns
	if rows[2][4] != "" || rows[2][5] != "" || rows[2][6] != "" {
		t.Fatalf("expected empty origin columns, got %v", rows[2])
	}
	if rows[2][7] != "multi\nline" {
		t.Fatalf("expected the multi line content to stay in one cell, got %q", rows[2][7])
	}
}

func eqRow(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func doExportRequest(t *testing.T, clients *ClientsStruct, uiPass string, target string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	w := httptest.NewRecorder()
	handleLogDownload(clients, uiPass)(w, req)

	return w
}

func TestHandleLogDownloadJSONL(t *testing.T) {
	clients := testClientsWithMessages(t, 3)

	w := doExportRequest(t, clients, "", "/api/log/download", nil)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/x-ndjson") {
		t.Fatalf("unexpected content type %q", ct)
	}

	disposition := w.Header().Get("Content-Disposition")
	if !strings.Contains(disposition, "attachment;") || !strings.Contains(disposition, ".jsonl") {
		t.Fatalf("unexpected content disposition %q", disposition)
	}

	lines := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 exported messages, got %d", len(lines))
	}
}

func TestHandleLogDownloadCSV(t *testing.T) {
	clients := testClientsWithMessages(t, 2)

	w := doExportRequest(t, clients, "", "/api/log/download?format=csv", nil)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("unexpected content type %q", ct)
	}
	if !strings.Contains(w.Header().Get("Content-Disposition"), ".csv") {
		t.Fatalf("unexpected content disposition %q", w.Header().Get("Content-Disposition"))
	}

	rows, err := csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("unexpected csv error: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("expected header + 2 rows, got %d", len(rows))
	}
}

func TestHandleLogDownloadLimit(t *testing.T) {
	clients := testClientsWithMessages(t, 5)

	w := doExportRequest(t, clients, "", "/api/log/download?limit=2", nil)

	lines := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(lines))
	}

	for i, want := range []string{"3", "4"} {
		var decoded Message
		if err := json.Unmarshal([]byte(lines[i]), &decoded); err != nil {
			t.Fatalf("invalid json: %v", err)
		}
		if decoded.Id != want {
			t.Fatalf("expected the most recent messages (%s), got %s", want, decoded.Id)
		}
	}
}

func TestHandleLogDownloadAuth(t *testing.T) {
	clients := testClientsWithMessages(t, 1)

	t.Run("wrong password is rejected", func(t *testing.T) {
		w := doExportRequest(t, clients, "secret", "/api/log/download?password=nope", nil)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d", w.Code)
		}
	})

	t.Run("missing password is rejected", func(t *testing.T) {
		w := doExportRequest(t, clients, "secret", "/api/log/download", nil)
		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d", w.Code)
		}
	})

	t.Run("query password is accepted", func(t *testing.T) {
		w := doExportRequest(t, clients, "secret", "/api/log/download?password=secret", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
	})

	t.Run("bearer token is accepted", func(t *testing.T) {
		w := doExportRequest(t, clients, "secret", "/api/log/download", map[string]string{
			"Authorization": "Bearer secret",
		})
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", w.Code)
		}
	})
}

func TestHandleLogDownloadInvalidParameters(t *testing.T) {
	clients := testClientsWithMessages(t, 1)

	w := doExportRequest(t, clients, "", "/api/log/download?format=xml", nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "error") {
		t.Fatalf("expected a json error body, got %q", w.Body.String())
	}

	req := httptest.NewRequest(http.MethodPost, "/api/log/download", nil)
	w = httptest.NewRecorder()
	handleLogDownload(clients, "")(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for POST, got %d", w.Code)
	}
}

func TestHandleLogDownloadEmptyBuffer(t *testing.T) {
	ch := make(chan Message)
	clients := NewClients(ch, 100)

	w := doExportRequest(t, clients, "", "/api/log/download", nil)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if strings.TrimSpace(w.Body.String()) != "" {
		t.Fatalf("expected an empty body, got %q", w.Body.String())
	}
}

// Messages() must be safe to call while producers keep pushing (run with -race).
func TestMessagesSnapshotUnderConcurrentPush(t *testing.T) {
	ch := make(chan Message)
	clients := NewClients(ch, 500)

	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			ch <- testMessage(i)
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			msgs := clients.Messages()
			for j := 1; j < len(msgs); j++ {
				if msgs[j].Ts < msgs[j-1].Ts {
					t.Errorf("snapshot is not ordered by insertion")
					return
				}
			}
			time.Sleep(time.Millisecond)
		}
	}()

	wg.Wait()
	waitForMessageCount(t, clients, 200)

	if got := len(clients.Messages()); got != 200 {
		t.Fatalf("expected 200 buffered messages, got %d", got)
	}
}

func TestWriteMessagesJSONLFailsOnBrokenJSON(t *testing.T) {
	var buffer bytes.Buffer

	err := writeMessagesJSONL(&buffer, []Message{{Id: "x", JsonContent: []byte(`{broken`)}})
	assert.Error(t, err)
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestWriteMessagesCSVReportsWriteErrors(t *testing.T) {
	err := writeMessagesCSV(failingWriter{}, []Message{testMessage(0)})
	assert.Error(t, err)
}
