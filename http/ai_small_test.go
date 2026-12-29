package http

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAIStatusTextAndSummarize(t *testing.T) {
	assert.Equal(t, "bad request", aiHTTPStatusText(400))
	assert.Equal(t, "unauthorized", aiHTTPStatusText(401))
	assert.Equal(t, "forbidden", aiHTTPStatusText(403))
	assert.Equal(t, "not found", aiHTTPStatusText(404))
	assert.Equal(t, "conflict", aiHTTPStatusText(409))
	assert.Equal(t, "rate limited", aiHTTPStatusText(429))
	assert.Equal(t, "server error", aiHTTPStatusText(500))
	assert.Equal(t, "service unavailable", aiHTTPStatusText(503))
	assert.Equal(t, "error", aiHTTPStatusText(418))

	assert.Equal(t, "failed · 500 · server error", aiSummarize(500, nil))
	long := strings.Repeat("x", 200)
	assert.Equal(t, "failed · 409 · "+strings.Repeat("x", 140)+"…", aiSummarize(409, []byte(long)))
	assert.Equal(t, "failed · 400 · bad thing", aiSummarize(400, []byte("  bad thing  ")))
}

func TestAIPageToolRejectsBadCalls(t *testing.T) {
	provider := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: aiPageToolName, Arguments: `not json`}}),
		aiSSEStep("", aiProviderToolCall{ID: "c2", Function: aiProviderFunction{Name: aiPageToolName, Arguments: `{"tool":"nope","args":{},"page":1}`}}),
		aiSSEStep("", aiProviderToolCall{ID: "c3", Function: aiProviderFunction{Name: aiPageToolName, Arguments: `{"tool":"buffer_reset","args":{},"page":1}`}}),
		aiSSEStep("", aiProviderToolCall{ID: "c4", Function: aiProviderFunction{Name: aiPageToolName, Arguments: `{"tool":"records","args":{},"page":0}`}}),
		aiSSEStep("", aiProviderToolCall{ID: "c5", Function: aiProviderFunction{Name: aiPageToolName, Arguments: `{"tool":"records","args":{"q":"((("},"page":1}`}}),
		aiSSEStep("", aiProviderToolCall{ID: "c6", Function: aiProviderFunction{Name: aiPageToolName, Arguments: `{"tool":"records","args":{},"page":99}`}}),
		aiSSEStep("done"),
	)
	f := newHandlersFixture(t)
	config := aiChatConfig(provider.instance("OpenAI"))
	events := chatEvents(t, config, f.clients, aiChatTurnRequest{Instance: "OpenAI", Messages: []aiClientMessage{{Role: "user", Text: "q"}}})
	var results []string
	for _, ev := range events {
		if ev.T == aiEventTool && ev.Name == aiPageToolName && ev.Status != "running" {
			results = append(results, ev.Result)
		}
	}
	require.Len(t, results, 6, "one result per call: %v", results)
	assert.Contains(t, results[0], "not valid JSON")
	assert.Contains(t, results[1], "unknown tool to page")
	assert.Contains(t, results[2], "only read-only tools can be paged")
	assert.Contains(t, results[3], "page must be a positive integer")
	assert.Contains(t, results[4], "failed")
	assert.Contains(t, results[5], "out of range")
}
