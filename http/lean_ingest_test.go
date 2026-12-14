package http

import (
	"encoding/json"
	"fmt"
	"github.com/logdyhq/logdy-core/columns"
	"github.com/logdyhq/logdy-core/sources"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/contentstore"
	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The buffer stores one copy of a JSON line and shares label strings, so the
// byte budget counts what is actually resident. Queries over the derived
// payload still work exactly as before.
func TestLeanIngestDedupsAndQueriesStillMatch(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	body := `{"level":"error","msg":"boom"}`
	f.ch <- Message{
		Id:          "1",
		Content:     body,
		JsonContent: json.RawMessage(body),
		IsJson:      true,
		Mtype:       MessageTypeStdout,
		Ts:          time.Now().UnixMilli(),
		Origin:      &MessageOrigin{Source: "pm2", Service: "api", Level: "error"},
	}
	waitForTotal(t, f.clients, 1)

	// the stored record carries no payload copy…
	f.clients.ringMu.RLock()
	stored, ok := f.clients.ring.At(0)
	f.clients.ringMu.RUnlock()
	require.True(t, ok)
	assert.True(t, stored.InlineLen == 0 || len(f.clients.inline[stored.Seq].JsonContent) == 0, "one copy of the line")

	// …and the byte budget reflects the one copy exactly
	bytes := f.clients.Window().Bytes
	assert.Equal(t, int64(len(body))+RECORD_OVERHEAD_BYTES+ORIGIN_OVERHEAD_BYTES, bytes,
		"the budget counts one copy of the line")

	// queries over the derived payload still match
	_, page := f.records(t, "q="+url.QueryEscape(`data.level == "error"`))
	assert.Equal(t, 1, page.Returned)

	// and the record serialisation still carries the json body
	require.NotEmpty(t, page.Items)
	assert.JSONEq(t, body, string(page.Items[0].JSON))
}

// Interned labels share one backing for equal values.
func TestInternedLabelsShareBacking(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	for i := 0; i < 3; i++ {
		f.ch <- Message{
			Id:      fmt.Sprint(i),
			Content: "x",
			Mtype:   MessageTypeStdout,
			Ts:      time.Now().UnixMilli(),
			Origin:  &MessageOrigin{Source: string([]byte{'p', 'm', '2'})}, // distinct backing
		}
	}
	waitForTotal(t, f.clients, 3)

	seen := map[uint32]bool{}
	f.clients.ringMu.RLock()
	f.clients.ring.Range(func(m Row, _ int) bool {
		if m.OriginID != 0 {
			seen[m.OriginID] = true
		}
		return false
	})
	f.clients.ringMu.RUnlock()
	assert.Len(t, seen, 1, "equal labels share one origin id")
}

// With a content store the buffer keeps lean rows: the body lives on disk and
// every reader — the page serialisation, the query filter, the byte budget —
// sees it materialised at its own boundary.
func TestLeanRowsWithContentStore(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	store, err := contentstore.Open(t.TempDir(), 0, 0)
	require.NoError(t, err)
	defer store.Close()
	f.clients.SetContentStore(store)

	body := `{"level":"error","msg":"boom"}`
	f.ch <- Message{
		Id:          "1",
		Content:     body,
		JsonContent: json.RawMessage(body),
		IsJson:      true,
		Mtype:       MessageTypeStdout,
		Ts:          time.Now().UnixMilli(),
		Origin:      &MessageOrigin{Source: "pm2"},
	}
	waitForTotal(t, f.clients, 1)

	// the buffered row is lean: no body resident
	f.clients.ringMu.RLock()
	stored, ok := f.clients.ring.At(0)
	f.clients.ringMu.RUnlock()
	require.True(t, ok)
	assert.Zero(t, stored.InlineLen, "the body is not resident")
	assert.True(t, stored.HasRef())

	// the page still serialises the body and its json
	_, page := f.records(t, "limit=5")
	require.NotEmpty(t, page.Items)
	assert.Equal(t, body, page.Items[0].Content)
	assert.JSONEq(t, body, string(page.Items[0].JSON))

	// queries match over the materialised body
	_, hit := f.records(t, "q="+url.QueryEscape(`data.msg == "boom"`))
	assert.Equal(t, 1, hit.Returned)

	// and the budget bills the row plus its share of the ref, not the body
	assert.Equal(t, RECORD_OVERHEAD_BYTES+ORIGIN_OVERHEAD_BYTES+int64(len(body))/8,
		f.clients.Window().Bytes)
}

// The buffer budgets can be changed at runtime and the meta reports what is
// actually in force.
func TestBufferLimitsAtRuntime(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	base := time.Now().Add(-time.Hour).UnixMilli()
	for i := 0; i < 30; i++ {
		f.ch <- Message{Id: fmt.Sprint(i), Content: "x", Mtype: MessageTypeStdout, Ts: base + int64(i)*1000}
	}
	waitForTotal(t, f.clients, 30)

	rec := httptest.NewRecorder()
	handleV1Buffer(f.clients, "")(rec, httptest.NewRequest(http.MethodPost, "/api/v1/buffer",
		strings.NewReader(`{"records": 10}`)))
	require.Equal(t, http.StatusOK, rec.Code)

	var out map[string]int64
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, int64(10), out["records_limit"])

	assert.Equal(t, 10, f.clients.Window().Count, "the buffer trimmed to the new budget")

	// meta shows the live limit
	rec = httptest.NewRecorder()
	handleV1Meta(&Config{MaxMessageCount: 1000}, f.clients, f.cols)(rec, httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil))
	var meta struct {
		RecordsLimit int64 `json:"records_limit"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &meta))
	assert.Equal(t, int64(10), meta.RecordsLimit, "the live limit, not the boot flag")
}

// Rows that carry the same origin share one object instead of one struct
// per record: the heap profile's second-largest item.
func TestOriginsAreShared(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	base := time.Now().Add(-time.Hour).UnixMilli()
	for i := 0; i < 50; i++ {
		f.ch <- Message{Id: fmt.Sprint(i), Content: "x", Mtype: MessageTypeStdout, Ts: base + int64(i)*1000,
			Origin: &MessageOrigin{File: "/a.log", Source: "pm2", Service: "app", Level: "info"}}
	}
	waitForTotal(t, f.clients, 50)

	seen := map[uint32]bool{}
	f.clients.ringMu.Lock()
	rows := f.clients.ring.Slice(0, f.clients.ring.Len())
	f.clients.ringMu.Unlock()
	for _, row := range rows {
		seen[row.OriginID] = true
	}
	assert.LessOrEqual(t, len(seen), 2, "one shared origin id for identical origins")
}

// A plain tailed file is referenced in place: the buffered rows point at
// their byte region in the pinned source and the body store stays empty.
func TestTailLoadReferencesSourceInPlace(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "app.log")
	body := `{"timestamp":"2026-12-08T22:19:37.651Z","level":"debug","message":"find","context":{"operationName":"insertMany"}}` + "\n" +
		`{"timestamp":"2026-12-08T22:19:38.000Z","level":"info","message":"updateOne"}` + "\n"
	require.NoError(t, os.WriteFile(file, []byte(body), 0644))

	store, err := contentstore.Open(t.TempDir(), 1<<25, 0)
	require.NoError(t, err)
	defer store.Close()

	ch := make(chan Message, 32)
	clients := NewClientsWithBufferShare(ch, 1000, 0, 0.5)
	clients.SetContentStore(store)

	d, err := sources.ParseDescriptor([]byte(`source: custom
detect: [{dir: ` + dir + `}]
read:
  type: tail
  full_read: true
  paths: ["` + file + `"]
parse: {type: json}
`))
	require.NoError(t, err)
	reg := &sources.Registry{}
	reg.Register(d)
	mgr := sources.NewManager(ch, reg)
	mgr.Sources = contentstore.DefaultSources
	defer mgr.Close()

	_, err = mgr.AttachItems("custom", []string{file}, false)
	require.NoError(t, err)

	require.Eventually(t, func() bool { return clients.Window().Count == 2 }, 5*time.Second, 10*time.Millisecond)

	clients.ringMu.RLock()
	rows := clients.ring.Slice(0, clients.ring.Len())
	clients.ringMu.RUnlock()
	require.Len(t, rows, 2)

	for i, row := range rows {
		assert.Less(t, row.Ref.Seg, int32(0), "row %d references its source file", i)
		m := clients.materialize(clients.rowMessage(row))
		assert.True(t, strings.HasPrefix(m.Content, `{"timestamp":`), "row %d reads its full line back, got %q", i, m.Content)
	}

	assert.Zero(t, store.Spilled(), "the body store holds no copy of the tailed lines")
}

// A plain-text source with a layout parser: the funnel turns each line into
// fields, the timestamp column stamps the record, and the columns read the
// parsed values.
func TestLayoutParserRunsAtIngest(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	layout := `{
		"parser": {"tsCode": "(line) => { const m = line.match(/^(\\S+ \\S+) (\\w+) (.*)$/); return m ? { timestamp: m[1], level: m[2], message: m[3] } : {} }"},
		"columns": [
			{"id": "1", "name": "Time", "from": "timestamp", "type": "timestamp"},
			{"id": "2", "name": "Level", "from": "level", "type": "string", "faceted": true},
			{"id": "3", "name": "Message", "from": "message", "type": "string"}
		]
	}`
	loader := columns.NewLoader("")
	loader.SetFallback([]byte(layout))
	f.clients.SetColumnsLoader(loader)

	f.ch <- Message{Id: "1", Content: "2026-12-14 10:04:30 error something broke", Mtype: MessageTypeStdout}
	waitForTotal(t, f.clients, 1)

	f.clients.ringMu.RLock()
	row, ok := f.clients.ring.At(0)
	f.clients.ringMu.RUnlock()
	require.True(t, ok)

	// the parsed timestamp became the record time (UTC wall time as written)
	assert.Equal(t, int64(1797242670000), row.Ts, "the record is stamped with the parsed line time")

	msg := f.clients.rowMessage(row)
	assert.True(t, msg.IsJson, "the line now carries a JSON payload")
	assert.Contains(t, string(msg.JsonContent), `"level":"error"`)
	found := false
	for _, facet := range msg.Facets {
		if facet.Name == "Level" && facet.Value == "error" {
			found = true
		}
	}
	assert.True(t, found, "the facet is indexed from the parsed line")
}
