package http

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	. "github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The row followers share one buffer: the hub marshals each batch once and
// every follower's writer is handed the same bytes.
func TestRowFollowersShareOneBatchMarshal(t *testing.T) {
	setBulkWindow(t, 5)
	f := newHandlersFixture(t)

	a := f.clients.Join(0, true)
	b := f.clients.Join(0, true)
	require.NotNil(t, a)
	require.NotNil(t, b)

	f.ingest("one", "two", "three")

	read := func(cl *Client) []byte {
		select {
		case p := <-cl.payloadCh:
			return p
		case <-time.After(2 * time.Second):
			t.Fatal("no payload batch arrived")
			return nil
		}
	}
	pa, pb := read(a), read(b)
	require.NotEmpty(t, pa)
	assert.Equal(t, reflect.ValueOf(pa).Pointer(), reflect.ValueOf(pb).Pointer(),
		"the followers share the marshaled batch instead of marshaling it each")

	var bulk MessageBulk
	require.NoError(t, json.Unmarshal(pa, &bulk))
	require.Len(t, bulk.Messages, 3)
	assert.Equal(t, "one", bulk.Messages[0].Content)
	assert.Equal(t, "three", bulk.Messages[2].Content)

	require.Eventually(t, func() bool {
		return a.cursorSeq.Load() == 3 && b.cursorSeq.Load() == 3
	}, time.Second, 5*time.Millisecond, "the cursor moved past the delivered rows")
}

// A client that closed is never sent to on the payload queue.
func TestDeliverPayloadSkipsAClosedClient(t *testing.T) {
	setBulkWindow(t, 5)
	f := newHandlersFixture(t)

	cl := f.clients.Join(0, true)
	f.clients.Close(cl.id)
	require.Eventually(t, func() bool {
		cl.deliverMu.Lock()
		defer cl.deliverMu.Unlock()
		return cl.closed
	}, time.Second, 5*time.Millisecond, "the client's flush loop marks it closed")

	cl.deliverPayload([]byte(`{}`), 1, 5)
	assert.Equal(t, int64(0), cl.droppedRows.Load(), "nothing is counted for a closed client")
}
