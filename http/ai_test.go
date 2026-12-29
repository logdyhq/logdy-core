package http

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- config ------------------------------------------------------------------

func TestParseAIInstances(t *testing.T) {
	instances, err := ParseAIInstances(`{"name":"Local","baseURL":"http://127.0.0.1:11434/v1/","model":"qwen2.5:14b"}`)
	require.NoError(t, err)
	require.Len(t, instances, 1)
	assert.Equal(t, "Local", instances[0].Name)
	assert.Equal(t, "http://127.0.0.1:11434/v1", instances[0].BaseURL, "the trailing slash is trimmed")
	assert.Equal(t, "qwen2.5:14b", instances[0].Model)

	instances, err = ParseAIInstances(`[{"model":"gpt-4o","apiKey":"sk-test"},{"name":"Ollama","baseURL":"http://localhost:11434/v1","model":"llama3"}]`)
	require.NoError(t, err)
	require.Len(t, instances, 2)
	assert.Equal(t, "gpt-4o", instances[0].Name, "the name defaults to the model")
	assert.Equal(t, DefaultAIBaseURL, instances[0].BaseURL, "the endpoint defaults to OpenAI's")
	assert.Equal(t, "sk-test", instances[0].APIKey)

	_, err = ParseAIInstances(`[{"name":"no model"}]`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "model is required")

	_, err = ParseAIInstances(`[{"name":"same","model":"a"},{"name":"same","model":"b"}]`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate")

	instances, err = ParseAIInstances("  ")
	require.NoError(t, err)
	assert.Nil(t, instances)

	_, err = ParseAIInstances(`not json`)
	require.Error(t, err)
}

// The picker gets the names and the models; the key and the endpoint stay on
// the server.
func TestHandleAIConfig(t *testing.T) {
	config := testAPIConfig()
	config.UiPass = "secret"
	config.AIInstances = []AIInstance{
		{Name: "OpenAI", BaseURL: "https://api.openai.com/v1", Model: "gpt-4o", APIKey: "sk-very-secret"},
		{Name: "Local", BaseURL: "http://127.0.0.1:11434/v1", Model: "qwen2.5:14b", ContextTokens: 64000},
	}

	rec := httptest.NewRecorder()
	handleAIConfig(config)(rec, httptest.NewRequest(http.MethodGet, "/api/ai/config?password=secret", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `"name":"OpenAI"`)
	assert.Contains(t, body, `"model":"gpt-4o"`)
	assert.Contains(t, body, `"contextTokens":128000`, "the default context window")
	assert.Contains(t, body, `"contextTokens":64000`, "an instance's configured context window")
	assert.NotContains(t, body, "sk-very-secret", "the key never reaches the browser")
	assert.NotContains(t, body, "api.openai.com", "the endpoint stays server-side")

	rec = httptest.NewRecorder()
	handleAIConfig(config)(rec, httptest.NewRequest(http.MethodGet, "/api/ai/config", nil))
	assert.Equal(t, http.StatusForbidden, rec.Code)

	rec = httptest.NewRecorder()
	handleAIConfig(config)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/config?password=secret", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

// --- provider ----------------------------------------------------------------

type aiRecordedRequest struct {
	Model         string              `json:"model"`
	Messages      []aiProviderMessage `json:"messages"`
	Tools         []aiProviderTool    `json:"tools"`
	Stream        bool                `json:"stream"`
	StreamOptions map[string]any      `json:"stream_options"`
	Auth          string              `json:"-"`
	Path          string              `json:"-"`
	Requested     bool                `json:"-"`
}

// fakeAIProvider is a scripted OpenAI-compatible endpoint: every request pops
// the next scripted stream.
type fakeAIProvider struct {
	t        *testing.T
	mu       sync.Mutex
	streams  []string
	requests []aiRecordedRequest
	server   *httptest.Server
	status   int
	// failFirst makes the first N requests answer status (a transient
	// provider outage to retry through).
	failFirst int
}

// the tests must not wait out the provider backoff
func init() {
	aiProviderRetryDelay = func(int) time.Duration { return 0 }
}

func newFakeAIProvider(t *testing.T, streams ...string) *fakeAIProvider {
	t.Helper()
	p := &fakeAIProvider{t: t, streams: streams}
	p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req aiRecordedRequest
		_ = json.Unmarshal(body, &req)
		req.Auth = r.Header.Get("Authorization")
		req.Path = r.URL.Path

		p.mu.Lock()
		p.requests = append(p.requests, req)
		status := p.status
		if p.failFirst > 0 {
			p.failFirst--
			status = http.StatusInternalServerError
		}
		next := "data: [DONE]\n\n"
		if status == 0 && len(p.streams) > 0 {
			next = p.streams[0]
			p.streams = p.streams[1:]
		}
		p.mu.Unlock()

		if status != 0 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"boom"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(next))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}))
	t.Cleanup(p.server.Close)
	return p
}

func (p *fakeAIProvider) instance(name string) AIInstance {
	return AIInstance{Name: name, BaseURL: p.server.URL + "/v1", Model: "test-model", APIKey: "sk-test"}
}

func (p *fakeAIProvider) recorded() []aiRecordedRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]aiRecordedRequest, len(p.requests))
	copy(out, p.requests)
	return out
}

// aiSSEStep renders one assistant step: text deltas, then tool-call deltas
// (with the arguments deliberately split across chunks), then the finish.
func aiSSEStep(text string, calls ...aiProviderToolCall) string {
	var b strings.Builder
	write := func(v any) {
		raw, _ := json.Marshal(v)
		b.WriteString("data: " + string(raw) + "\n\n")
	}

	for _, chunk := range chunkString(text) {
		write(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": chunk}}}})
	}
	for i, call := range calls {
		args := call.Function.Arguments
		half := len(args) / 2
		write(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{
			map[string]any{"index": i, "id": call.ID, "type": "function", "function": map[string]any{"name": call.Function.Name, "arguments": args[:half]}},
		}}}}})
		write(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{
			map[string]any{"index": i, "function": map[string]any{"arguments": args[half:]}},
		}}}}})
	}
	finish := "stop"
	if len(calls) > 0 {
		finish = "tool_calls"
	}
	write(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{}, "finish_reason": finish}}})
	b.WriteString("data: [DONE]\n\n")
	return b.String()
}

func chunkString(s string) []string {
	if s == "" {
		return nil
	}
	runes := []rune(s)
	if len(runes) < 4 {
		return []string{s}
	}
	mid := len(runes) / 2
	return []string{string(runes[:mid]), string(runes[mid:])}
}

func TestAIChatCompletionStreamsText(t *testing.T) {
	provider := newFakeAIProvider(t, aiSSEStep("Hello from the model"))
	inst := provider.instance("OpenAI")

	var deltas []string
	result, err := aiChatCompletion(t.Context(), inst, []aiProviderMessage{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "hi"},
	}, []aiProviderTool{{Type: "function", Function: aiProviderToolDef{Name: "records", Parameters: map[string]any{"type": "object"}}}}, func(delta string) {
		deltas = append(deltas, delta)
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "Hello from the model", result.Text)
	assert.Empty(t, result.ToolCalls)
	assert.Equal(t, []string{"Hello from the model"}, []string{strings.Join(deltas, "")})

	requests := provider.recorded()
	require.Len(t, requests, 1)
	assert.Equal(t, "test-model", requests[0].Model)
	assert.Equal(t, "Bearer sk-test", requests[0].Auth)
	assert.True(t, requests[0].Stream)
	assert.Equal(t, "/v1/chat/completions", requests[0].Path)
	require.Len(t, requests[0].Tools, 1)
	assert.Equal(t, "records", requests[0].Tools[0].Function.Name)
}

func TestAIChatCompletionAssemblesToolCallDeltas(t *testing.T) {
	provider := newFakeAIProvider(t, aiSSEStep("", aiProviderToolCall{
		ID:       "call_1",
		Function: aiProviderFunction{Name: "records", Arguments: `{"limit":3,"q":"level == \"error\""}`},
	}))
	inst := provider.instance("OpenAI")

	result, err := aiChatCompletion(t.Context(), inst, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil, nil)
	require.NoError(t, err)
	require.Len(t, result.ToolCalls, 1)
	assert.Equal(t, "call_1", result.ToolCalls[0].ID)
	assert.Equal(t, "records", result.ToolCalls[0].Function.Name)
	assert.JSONEq(t, `{"limit":3,"q":"level == \"error\""}`, result.ToolCalls[0].Function.Arguments)
}

func TestAIChatCompletionErrorStatus(t *testing.T) {
	provider := newFakeAIProvider(t)
	provider.status = http.StatusUnauthorized
	inst := provider.instance("OpenAI")

	_, err := aiChatCompletion(t.Context(), inst, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "401")
	assert.Contains(t, err.Error(), "boom")
}

func TestAIChatCompletionAcceptsPlainJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"whole answer"},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	result, err := aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "whole answer", result.Text)
}

// --- the loop ----------------------------------------------------------------

// chatEvents runs one chat request through the handler and returns the parsed
// SSE frames.
func chatEvents(t *testing.T, config *Config, clients *ClientsStruct, body any) []aiEvent {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	handleAIChat(config, clients)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/chat", strings.NewReader(string(raw))))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var events []aiEvent
	for _, line := range strings.Split(rec.Body.String(), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev aiEvent
		require.NoError(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev))
		events = append(events, ev)
	}
	return events
}

func aiChatConfig(inst AIInstance) *Config {
	config := testAPIConfig()
	config.AIInstances = []AIInstance{inst}
	return config
}

func aiEventTypes(events []aiEvent) []string {
	out := make([]string, 0, len(events))
	for _, ev := range events {
		out = append(out, ev.T)
	}
	return out
}

func TestAIChatTextOnlyTurn(t *testing.T) {
	provider := newFakeAIProvider(t, aiSSEStep("All good here."))
	f := newHandlersFixture(t)
	f.ingest(linesWithLevel()...)

	events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "anything failing?"}},
	})

	assert.Equal(t, []string{"text", "text", "done"}, aiEventTypes(events))
	assert.Equal(t, "All good here.", events[0].D+events[1].D)
	assert.Equal(t, 1, events[len(events)-1].Steps)

	requests := provider.recorded()
	require.Len(t, requests, 1)
	require.NotEmpty(t, requests[0].Messages)
	assert.Equal(t, "system", requests[0].Messages[0].Role)
	assert.Contains(t, requests[0].Messages[0].Content, "Logdy Copilot")
	assert.Contains(t, requests[0].Messages[0].Content, "Access: FULL")
	assert.Equal(t, "user", requests[0].Messages[1].Role)
	assert.Equal(t, "anything failing?", requests[0].Messages[1].Content)

	toolNames := map[string]bool{}
	for _, tool := range requests[0].Tools {
		toolNames[tool.Function.Name] = true
	}
	assert.True(t, toolNames["records"])
	assert.True(t, toolNames["ui_view"], "the view tool is offered next to the table's tools")
}

func TestAIChatToolCallEmitsWidgetAndLoops(t *testing.T) {
	provider := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "call_1", Function: aiProviderFunction{Name: "records", Arguments: `{"limit":2}`}}),
		aiSSEStep("Two rows."),
	)
	f := newHandlersFixture(t)
	f.ingest(linesWithLevel()...)

	events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "show me rows"}},
	})

	// running → ok → widget → text → done
	var statuses []string
	for _, ev := range events {
		if ev.T == aiEventTool {
			statuses = append(statuses, ev.Status)
		}
	}
	assert.Equal(t, []string{"running", "ok"}, statuses)

	var widget *aiEvent
	for i := range events {
		if events[i].T == aiEventWidget {
			widget = &events[i]
		}
	}
	require.NotNil(t, widget, "the records tool renders its widget")
	assert.Equal(t, "records", widget.Kind)
	assert.Equal(t, "call_1", widget.CallID)
	assert.Equal(t, float64(2), widget.Props["limit"])

	var okEvent aiEvent
	for _, ev := range events {
		if ev.T == aiEventTool && ev.Status == "ok" {
			okEvent = ev
		}
	}
	require.NotEmpty(t, okEvent.Result)
	var page recordsResponse
	require.NoError(t, json.Unmarshal([]byte(okEvent.Result), &page), "the tool result is the API's records page")
	assert.Equal(t, 2, page.Returned)
	assert.Contains(t, okEvent.Summary, "rows")
	assert.Equal(t, "text", events[len(events)-2].T)

	requests := provider.recorded()
	require.Len(t, requests, 2)
	second := requests[1].Messages
	require.Len(t, second, 4)
	assert.Equal(t, "assistant", second[2].Role)
	require.Len(t, second[2].ToolCalls, 1)
	assert.Equal(t, "records", second[2].ToolCalls[0].Function.Name)
	assert.Equal(t, "tool", second[3].Role)
	assert.Equal(t, "call_1", second[3].ToolCallID)
	assert.Contains(t, second[3].Content, "items")
}

// A destructive operation pauses the turn with a confirm card; the next
// request carries the user's answer and the loop continues from the transcript.
func TestAIChatConfirmPausesAndResumes(t *testing.T) {
	provider := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "call_reset", Function: aiProviderFunction{Name: "buffer_reset", Arguments: `{}`}}),
		aiSSEStep("The buffer is empty."),
	)
	f := newHandlersFixture(t)
	f.ingest(linesWithLevel()...)
	config := aiChatConfig(provider.instance("OpenAI"))

	events := chatEvents(t, config, f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "clear it"}},
	})

	assert.Equal(t, []string{"tool", "confirm", "awaiting"}, aiEventTypes(events))
	assert.Equal(t, "Reset the buffer?", events[1].Title)
	assert.NotEmpty(t, events[1].Detail)
	assert.Equal(t, "call_reset", events[1].CallID)
	require.Len(t, provider.recorded(), 1, "the model is not called again before the answer")

	// The transcript the browser sends with the answer: the assistant message
	// with the pending call (no result), plus the approval.
	transcript := []aiClientMessage{
		{Role: "user", Text: "clear it"},
		{Role: "assistant", ToolCalls: []aiClientToolCall{{ID: "call_reset", Name: "buffer_reset", Args: json.RawMessage(`{}`)}}},
	}
	events = chatEvents(t, config, f.clients, aiChatTurnRequest{
		Instance:  "OpenAI",
		Messages:  transcript,
		Approvals: map[string]bool{"call_reset": true},
	})

	assert.Equal(t, []string{"tool", "text", "text", "done"}, aiEventTypes(events))
	assert.Equal(t, "ok", events[0].Status)
	assert.Equal(t, "The buffer is empty.", events[1].D+events[2].D)

	requests := provider.recorded()
	require.Len(t, requests, 2)
	require.Len(t, requests[1].Messages, 4)
	assert.Equal(t, "assistant", requests[1].Messages[2].Role)
	require.Len(t, requests[1].Messages[2].ToolCalls, 1)
	assert.Equal(t, "tool", requests[1].Messages[3].Role)
	assert.Contains(t, requests[1].Messages[3].Content, "reset")

	// The buffer was really reset.
	metaStatus, metaBody := MCPDispatch(config, f.clients, MCPCredentials{})(mustOperationByID(t, "meta"), nil, nil)
	assert.Equal(t, http.StatusOK, metaStatus)
	assert.Contains(t, string(metaBody), `"records":0`)
}

func TestAIChatDeclinedConfirmContinues(t *testing.T) {
	provider := newFakeAIProvider(t, aiSSEStep("Left it alone."))
	f := newHandlersFixture(t)
	f.ingest(linesWithLevel()...)
	config := aiChatConfig(provider.instance("OpenAI"))

	events := chatEvents(t, config, f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{
			{Role: "user", Text: "clear it"},
			{Role: "assistant", ToolCalls: []aiClientToolCall{{ID: "call_reset", Name: "buffer_reset", Args: json.RawMessage(`{}`)}}},
		},
		Approvals: map[string]bool{"call_reset": false},
	})

	assert.Equal(t, []string{"tool", "text", "text", "done"}, aiEventTypes(events))
	assert.Equal(t, "denied", events[0].Status)
	assert.Equal(t, "Left it alone.", events[1].D+events[2].D)

	requests := provider.recorded()
	require.Len(t, requests, 1)
	require.Len(t, requests[0].Messages, 4)
	assert.Equal(t, "tool", requests[0].Messages[3].Role)
	assert.Contains(t, requests[0].Messages[3].Content, "declined")

	// The buffer still has its rows.
	metaStatus, body := MCPDispatch(config, f.clients, MCPCredentials{})(mustOperationByID(t, "meta"), nil, nil)
	assert.Equal(t, http.StatusOK, metaStatus)
	assert.Contains(t, string(body), `"records":5`)
}

// In read-only access the mutating operations answer a tool-level error and
// the model is told what to say.
func TestAIChatReadOnlyBlocksWrites(t *testing.T) {
	provider := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "call_ingest", Function: aiProviderFunction{Name: "log_ingest", Arguments: `{"logs":[{"log":"x"}]}`}}),
		aiSSEStep("Switch to Full access."),
	)
	f := newHandlersFixture(t)
	f.ingest(linesWithLevel()...)
	config := aiChatConfig(provider.instance("OpenAI"))

	events := chatEvents(t, config, f.clients, aiChatTurnRequest{
		Instance:   "OpenAI",
		Permission: "read",
		Messages:   []aiClientMessage{{Role: "user", Text: "inject a log"}},
	})

	var blocked aiEvent
	for _, ev := range events {
		if ev.T == aiEventTool && ev.Status == "blocked" {
			blocked = ev
		}
	}
	require.NotEmpty(t, blocked.Result, "the read-only refusal is a tool result")
	assert.Contains(t, blocked.Result, "read-only")
	assert.True(t, blocked.IsError)

	requests := provider.recorded()
	require.Len(t, requests, 2)
	assert.Contains(t, requests[0].Messages[0].Content, "READ-ONLY")
	toolMsg := requests[1].Messages[len(requests[1].Messages)-1]
	assert.Equal(t, "tool", toolMsg.Role)
	assert.Contains(t, toolMsg.Content, "read-only")

	// The ingest never ran: the buffer is unchanged.
	_, body := MCPDispatch(config, f.clients, MCPCredentials{})(mustOperationByID(t, "meta"), nil, nil)
	assert.Contains(t, string(body), `"records":5`)
}

// Read-only still allows the read tools.
func TestAIChatReadOnlyAllowsReads(t *testing.T) {
	provider := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "call_1", Function: aiProviderFunction{Name: "records", Arguments: `{"limit":1}`}}),
		aiSSEStep("One row."),
	)
	f := newHandlersFixture(t)
	f.ingest(linesWithLevel()...)

	events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance:   "OpenAI",
		Permission: "read",
		Messages:   []aiClientMessage{{Role: "user", Text: "show one"}},
	})

	var status string
	for _, ev := range events {
		if ev.T == aiEventTool && ev.Status != "running" {
			status = ev.Status
		}
	}
	assert.Equal(t, "ok", status)
}

func TestAIChatViewToolEmitsViewEvent(t *testing.T) {
	provider := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "call_view", Function: aiProviderFunction{
			Name:      "ui_view",
			Arguments: `{"q":"level == \"error\"","from":1700000000000,"to":1700003600000,"order":"desc"}`,
		}}),
		aiSSEStep("Narrowed the view."),
	)
	f := newHandlersFixture(t)
	f.ingest(linesWithLevel()...)

	events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "show errors"}},
	})

	var view *aiEvent
	for i := range events {
		if events[i].T == aiEventView {
			view = &events[i]
		}
	}
	require.NotNil(t, view)
	assert.Equal(t, "ui_view", view.Kind)
	assert.Equal(t, "level == \"error\"", view.Props["q"])
	assert.Equal(t, "desc", view.Props["order"])
	assert.Equal(t, float64(1700000000000), view.Props["from"])

	var okEvent aiEvent
	for _, ev := range events {
		if ev.T == aiEventTool && ev.Status == "ok" {
			okEvent = ev
		}
	}
	require.NotNil(t, view)
	assert.Contains(t, okEvent.Summary, "q level")
}

func TestAIChatViewToolRejectsBadQuery(t *testing.T) {
	provider := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "call_view", Function: aiProviderFunction{Name: "ui_view", Arguments: `{"q":"level =="}`}}),
		aiSSEStep("That query is not valid."),
	)
	f := newHandlersFixture(t)
	f.ingest(linesWithLevel()...)

	events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "show errors"}},
	})

	var viewCount, errorCount int
	for _, ev := range events {
		if ev.T == aiEventView {
			viewCount++
		}
		if ev.T == aiEventTool && ev.Status == "error" {
			errorCount++
			assert.Contains(t, ev.Result, "does not parse")
		}
	}
	assert.Zero(t, viewCount, "an invalid query is never sent to the browser")
	assert.Equal(t, 1, errorCount)
}

func TestAIChatRequiresConfigurationAndCredentials(t *testing.T) {
	f := newHandlersFixture(t)

	rec := httptest.NewRecorder()
	handleAIChat(testAPIConfig(), f.clients)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/chat", strings.NewReader(`{}`)))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)

	config := testAPIConfig()
	config.UiPass = "secret"
	config.AIInstances = []AIInstance{{Name: "OpenAI", BaseURL: "http://127.0.0.1:1", Model: "m"}}
	rec = httptest.NewRecorder()
	handleAIChat(config, f.clients)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/chat", strings.NewReader(`{}`)))
	assert.Equal(t, http.StatusForbidden, rec.Code)

	rec = httptest.NewRecorder()
	handleAIChat(config, f.clients)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/chat?password=wrong", strings.NewReader(`{}`)))
	assert.Equal(t, http.StatusForbidden, rec.Code)

	rec = httptest.NewRecorder()
	handleAIChat(config, f.clients)(rec, httptest.NewRequest(http.MethodGet, "/api/ai/chat?password=secret", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

func TestAIChatUnknownInstance(t *testing.T) {
	config := aiChatConfig(AIInstance{Name: "OpenAI", BaseURL: "http://127.0.0.1:1", Model: "m"})
	rec := httptest.NewRecorder()
	handleAIChat(config, newHandlersFixture(t).clients)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/chat", strings.NewReader(`{"instance":"Nope"}`)))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "unknown AI instance")
}

// --- helpers -----------------------------------------------------------------

func mustOperationByID(t *testing.T, id string) APIOperation {
	t.Helper()
	for _, op := range apiOperationTable {
		if op.ID == id {
			return op
		}
	}
	t.Fatalf("no operation %q", id)
	return APIOperation{}
}
