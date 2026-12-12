package http

import (
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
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
	assert.Empty(t, stored.JsonContent, "one copy of the line")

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
	f.clients.ring.Range(func(m Message, _ int) bool {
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
	assert.Empty(t, stored.Content, "the body is not resident")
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
