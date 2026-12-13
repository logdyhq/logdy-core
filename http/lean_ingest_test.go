package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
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
	assert.True(t, stored.Inline == nil || len(stored.Inline.JsonContent) == 0, "one copy of the line")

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

	seen := map[string]string{}
	f.clients.ringMu.RLock()
	defer f.clients.ringMu.RUnlock()
	f.clients.ring.Range(func(m Row, _ int) bool {
		require.NotNil(t, m.Origin)
		addr := fmt.Sprintf("%d", reflect.ValueOf(m.Origin.Source).Pointer())
		if first, ok := seen[addr]; ok {
			assert.Equal(t, first, m.Origin.Source)
		}
		seen[addr] = m.Origin.Source
		return false
	})
	assert.Len(t, seen, 1, "equal labels share one backing")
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
	assert.Nil(t, stored.Inline, "the body is not resident")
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

	seen := map[*MessageOrigin]bool{}
	f.clients.ringMu.Lock()
	rows := f.clients.ring.Slice(0, f.clients.ring.Len())
	f.clients.ringMu.Unlock()
	for _, row := range rows {
		seen[row.Origin] = true
	}
	assert.LessOrEqual(t, len(seen), 2, "one shared origin object for identical origins")
}
