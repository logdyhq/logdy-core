package http

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/columns"
	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func layoutLoader(t *testing.T, tsHandler string) *columns.Loader {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, columns.DEFAULT_CONFIG_FILE)

	body, err := json.Marshal(map[string]any{
		"name": "delivery test",
		"columns": []map[string]any{
			{"id": "level", "name": "Level", "handlerTsCode": tsHandler},
		},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, body, 0o644))

	return columns.NewLoader(path)
}

func jsonLine(line string) Message {
	return Message{
		Id:          line,
		Content:     line,
		JsonContent: []byte(line),
		IsJson:      true,
		Mtype:       MessageTypeStdout,
		Ts:          1700000000000,
	}
}

func TestDeliveryRendersColumnsForLiveMessages(t *testing.T) {
	setBulkWindow(t, 5)

	ch := make(chan Message, 8)
	clients := NewClients(ch, 100)
	clients.SetColumnsLoader(layoutLoader(t, `(line: Message): CellHandler => ({ text: line.json_content.level.toUpperCase() })`))

	client := clients.Join(0, true)

	ch <- jsonLine(`{"level":"warn"}`)

	select {
	case batch := <-client.ch:
		require.Len(t, batch, 1)
		require.NotNil(t, batch[0].Columns)
		assert.Equal(t, "WARN", batch[0].Columns["level"].Text)
	case <-time.After(2 * time.Second):
		t.Fatal("message was not delivered")
	}
}

func TestLoadDeliversRenderedColumns(t *testing.T) {
	setBulkWindow(t, 5)

	ch := make(chan Message, 8)
	clients := NewClients(ch, 100)
	clients.SetColumnsLoader(layoutLoader(t, `(line: Message): CellHandler => ({ text: line.json_content.level } )`))

	for _, level := range []string{"info", "error", "warn"} {
		ch <- jsonLine(`{"level":"` + level + `"}`)
	}
	waitForTotal(t, clients, 3)

	client := clients.Join(0, false)
	clients.Load(client.id, 1, 2, true)

	select {
	case batch := <-client.ch:
		require.Len(t, batch, 2)
		assert.Equal(t, "info", batch[0].Columns["level"].Text)
		assert.Equal(t, "error", batch[1].Columns["level"].Text)
	case <-time.After(2 * time.Second):
		t.Fatal("load did not deliver")
	}
}

// Rendering on delivery must not put cells into the buffer: that is what keeps
// the column feature free for the memory budget.
func TestBufferDoesNotStoreRenderedColumns(t *testing.T) {
	ch := make(chan Message, 8)
	clients := NewClients(ch, 100)
	clients.SetColumnsLoader(layoutLoader(t, `(line: Message): CellHandler => ({ text: "x" })`))

	ch <- jsonLine(`{"level":"warn"}`)
	waitForTotal(t, clients, 1)

	for _, msg := range clients.Snapshot(0, -1) {
		assert.Nil(t, msg.Columns, "buffered messages should carry no rendered cells")
	}
}

func TestDeliveryWithoutLoaderLeavesColumnsEmpty(t *testing.T) {
	setBulkWindow(t, 5)

	ch := make(chan Message, 8)
	clients := NewClients(ch, 100)
	client := clients.Join(0, true)

	ch <- jsonLine(`{"level":"warn"}`)

	select {
	case batch := <-client.ch:
		require.Len(t, batch, 1)
		assert.Nil(t, batch[0].Columns)
	case <-time.After(2 * time.Second):
		t.Fatal("message was not delivered")
	}
}

func TestJoinWithZeroTailDeliversNothing(t *testing.T) {
	setBulkWindow(t, 5)

	ch := make(chan Message, 8)
	clients := NewClients(ch, 100)

	ch <- jsonLine(`{"level":"info"}`)
	waitForTotal(t, clients, 1)

	client := clients.Join(0, false)

	select {
	case batch := <-client.ch:
		t.Fatalf("join with tail 0 delivered %d messages", len(batch))
	case <-time.After(50 * time.Millisecond):
	}
}

func TestJoinTailDeliversTheNewestMessages(t *testing.T) {
	setBulkWindow(t, 5)

	ch := make(chan Message, 8)
	clients := NewClients(ch, 100)

	for _, level := range []string{"a", "b", "c", "d"} {
		ch <- jsonLine(`{"level":"` + level + `"}`)
	}
	waitForTotal(t, clients, 4)

	client := clients.Join(2, false)

	select {
	case batch := <-client.ch:
		require.Len(t, batch, 2)
		assert.Equal(t, `{"level":"c"}`, batch[0].Content)
		assert.Equal(t, `{"level":"d"}`, batch[1].Content)
	case <-time.After(2 * time.Second):
		t.Fatal("join tail was not delivered")
	}
}
