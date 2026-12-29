package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAISummaries(t *testing.T) {
	cases := []struct {
		body   string
		status int
		want   string
	}{
		{`{"items":[{},{},{}]}`, 200, "3 rows"},
		{`{"signatures":[{}]}`, 200, "1 signatures"},
		{`{"groups":[{},{},{}]}`, 200, "3 series"},
		{`{"facets":{"Level":[],"Origin":[]}}`, 200, "2 facets"},
		{`{"detections":[{},{},{}]}`, 200, "3 sources"},
		{`{"containers":[{},{}]}`, 200, "2 containers"},
		{`{"records":42}`, 200, "42 records"},
		{`{"other":true}`, 200, "14 B"},
		{`not json`, 200, "8 B"},
		{`{"error":"denied"}`, 403, "failed · 403 · {\"error\":\"denied\"}"},
		{``, 404, "failed · 404 · not found"},
		{``, 418, "failed · 418 · error"},
		{fmt.Sprintf(`{"x":%s}`, strings.Repeat("1", 2000)), 200, "2009 B"},
	}
	for _, tc := range cases {
		got := aiSummarize(tc.status, []byte(tc.body))
		if len(tc.body) < 200 {
			assert.Equal(t, tc.want, got, tc.body)
		} else {
			assert.Contains(t, got, " KB")
		}
	}

	assert.Equal(t, "0 B", aiBytesLabel(0))
	assert.Equal(t, "1023 B", aiBytesLabel(1023))
	assert.Equal(t, "1.0 KB", aiBytesLabel(1024))
	assert.Equal(t, "2.0 KB", aiBytesLabel(2048))
	assert.Equal(t, "1.0 MB", aiBytesLabel(1024*1024+500))
}

func TestAITruncateResult(t *testing.T) {
	assert.Equal(t, "short", aiTruncateResult("short", 100))
	long := strings.Repeat("a", 50)
	got := aiTruncateResult(long, 10)
	assert.True(t, strings.HasPrefix(got, strings.Repeat("a", 10)))
	assert.Contains(t, got, "truncated at 10 bytes")

	// a multi-byte rune at the boundary is not split
	multi := strings.Repeat("ż", 20)
	cut := aiTruncateResult(multi, 3)
	assert.True(t, strings.HasPrefix(cut, "ż\n…"), cut)
}

func TestAIValidateView(t *testing.T) {
	require.NoError(t, aiValidateView(map[string]any{"q": `level == "error"`}))
	require.NoError(t, aiValidateView(map[string]any{"q": ""}))
	require.NoError(t, aiValidateView(map[string]any{"from": float64(1000), "to": float64(2000)}))
	require.NoError(t, aiValidateView(map[string]any{"order": "asc"}))
	require.NoError(t, aiValidateView(map[string]any{"facets": []any{"Level:error"}}))
	require.NoError(t, aiValidateView(map[string]any{"record": float64(3)}))
	require.NoError(t, aiValidateView(map[string]any{"reset": true}))

	assert.ErrorContains(t, aiValidateView(map[string]any{"q": "level =="}), "does not parse")
	assert.ErrorContains(t, aiValidateView(map[string]any{"q": 1}), "q must be a string")
	assert.ErrorContains(t, aiValidateView(map[string]any{"q": strings.Repeat("x", 5000)}), "too long")
	assert.ErrorContains(t, aiValidateView(map[string]any{"from": "x"}), "from must be a number")
	assert.ErrorContains(t, aiValidateView(map[string]any{"from": float64(-1)}), "from must be a positive")
	assert.ErrorContains(t, aiValidateView(map[string]any{"to": float64(-1)}), "to must be a positive")
	assert.ErrorContains(t, aiValidateView(map[string]any{"from": float64(2000), "to": float64(1000)}), "from is after to")
	assert.ErrorContains(t, aiValidateView(map[string]any{"order": "sideways"}), "order must be")
	assert.ErrorContains(t, aiValidateView(map[string]any{"facets": "Level:error"}), "facets must be an array")
	assert.ErrorContains(t, aiValidateView(map[string]any{"facets": []any{"no-colon"}}), "each facet selection")
	assert.ErrorContains(t, aiValidateView(map[string]any{"record": float64(1.5)}), "record must be")
	assert.ErrorContains(t, aiValidateView(map[string]any{"reset": "yes"}), "reset must be a boolean")
	assert.ErrorContains(t, aiValidateView(map[string]any{"limit": float64(3)}), "nothing to apply")
}

func TestAISummarizeView(t *testing.T) {
	assert.Equal(t, "view", aiSummarizeView(map[string]any{}))
	assert.Equal(t, `view · q level == 1`, aiSummarizeView(map[string]any{"q": "level == 1"}))
	assert.Equal(t, "view · cleared the query", aiSummarizeView(map[string]any{"q": " "}))
	assert.Contains(t, aiSummarizeView(map[string]any{"from": float64(0), "to": float64(0)}), "window")
	assert.Contains(t, aiSummarizeView(map[string]any{"to": float64(0)}), "window ends")
	assert.Equal(t, "view · order asc", aiSummarizeView(map[string]any{"order": "asc"}))
	assert.Equal(t, "view · 2 facets", aiSummarizeView(map[string]any{"facets": []any{"A:1", "B:2"}}))
	assert.Equal(t, "view · record #7", aiSummarizeView(map[string]any{"record": float64(7)}))
	assert.Equal(t, "view · reset filters", aiSummarizeView(map[string]any{"reset": true}))
}

func TestAIConfirmCopy(t *testing.T) {
	assert.Equal(t, "Reset the buffer?", aiConfirmTitle("buffer_reset", nil))
	assert.Contains(t, aiConfirmDetail("buffer_reset", nil), "removes every record")

	assert.Equal(t, "Detach source nginx?", aiConfirmTitle("sources_detach", map[string]any{"source": "nginx"}))
	assert.Contains(t, aiConfirmDetail("sources_detach", map[string]any{"source": "nginx"}), "Stops reading nginx")
	assert.Equal(t, "Detach the source?", aiConfirmTitle("sources_detach", nil))
	assert.Contains(t, aiConfirmDetail("sources_detach", nil), "Stops reading the source")

	assert.Equal(t, "Save the layout?", aiConfirmTitle("config_save", nil))
	assert.Contains(t, aiConfirmDetail("config_save", nil), "Replaces the saved configuration")
	assert.Equal(t, "Change the buffer limits?", aiConfirmTitle("buffer_limits", nil))
	assert.Contains(t, aiConfirmDetail("buffer_limits", nil), "record or byte budget")

	assert.Equal(t, "Run mystery?", aiConfirmTitle("mystery", nil))
	assert.Contains(t, aiConfirmDetail("mystery", map[string]any{"x": 1}), `Arguments: {"x":1}`)
	assert.Contains(t, aiConfirmDetail("mystery", map[string]any{"x": strings.Repeat("y", 400)}), "…")
}

func TestAIArgumentsJSON(t *testing.T) {
	assert.Equal(t, "", aiArgumentsJSON("  "))
	assert.Equal(t, `{"a":1}`, aiArgumentsJSON(` {"a":1} `))
}

func TestAIChatProviderShapes(t *testing.T) {
	// a non-stream answer that carries tool calls
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"wait","tool_calls":[{"id":"c1","type":"function","function":{"name":"records","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`))
	}))
	defer server.Close()

	var streamed []string
	result, err := aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, func(delta string) { streamed = append(streamed, delta) })
	require.NoError(t, err)
	assert.Equal(t, "wait", result.Text)
	assert.Equal(t, []string{"wait"}, streamed)
	require.Len(t, result.ToolCalls, 1)
	assert.Equal(t, "records", result.ToolCalls[0].Function.Name)
}

func TestAIChatProviderErrorShapes(t *testing.T) {
	bad := func(body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		}))
	}

	server := bad(`{"error":{"message":"quota exceeded"}}`)
	_, err := aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "quota exceeded")
	server.Close()

	server = bad(`{"choices":[]}`)
	_, err = aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no choices")
	server.Close()

	server = bad(`not json`)
	_, err = aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a completion")
	server.Close()

	// an error chunk inside the stream
	stream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"error\":{\"message\":\"overloaded\"}}\n\n"))
	}))
	_, err = aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: stream.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "overloaded")
	stream.Close()

	// an unreadable chunk inside the stream
	stream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {oops\n\n"))
	}))
	_, err = aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: stream.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unreadable stream chunk")
	stream.Close()
}

// The loop's edge cases: bad arguments, an unknown tool, a tool the read-only
// permission refuses, a pending call without an answer, and the step cap.
func TestAIChatLoopEdgeCases(t *testing.T) {
	t.Run("unknown tool and bad arguments", func(t *testing.T) {
		provider := newFakeAIProvider(t,
			aiSSEStep("",
				aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "nope", Arguments: `{}`}},
				aiProviderToolCall{ID: "c2", Function: aiProviderFunction{Name: "records", Arguments: `{"bogus":1}`}},
				aiProviderToolCall{ID: "c3", Function: aiProviderFunction{Name: "records", Arguments: `not json`}},
			),
			aiSSEStep("done"),
		)
		f := newHandlersFixture(t)
		events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
			Instance: "OpenAI",
			Messages: []aiClientMessage{{Role: "user", Text: "x"}},
		})

		var errorsSeen []string
		for _, ev := range events {
			if ev.T == aiEventTool && ev.IsError {
				errorsSeen = append(errorsSeen, ev.Summary)
			}
		}
		assert.Len(t, errorsSeen, 3)
		assert.Contains(t, errorsSeen[0], "unknown tool")
		assert.Contains(t, errorsSeen[1], "failed")
		assert.Equal(t, "bad arguments", errorsSeen[2])

		// no widget for the failed calls
		for _, ev := range events {
			assert.NotEqual(t, aiEventWidget, ev.T)
		}
	})

	t.Run("pending call without an answer pauses again", func(t *testing.T) {
		provider := newFakeAIProvider(t, aiSSEStep("", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "buffer_reset", Arguments: `{}`}}))
		f := newHandlersFixture(t)
		f.ingest(linesWithLevel()...)

		events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
			Instance: "OpenAI",
			Messages: []aiClientMessage{
				{Role: "user", Text: "clear"},
				{Role: "assistant", ToolCalls: []aiClientToolCall{{ID: "c1", Name: "buffer_reset", Args: json.RawMessage(`{}`)}}},
			},
		})
		assert.Equal(t, []string{"confirm", "awaiting"}, aiEventTypes(events))
		assert.Empty(t, provider.recorded(), "the model is not called while the answer is missing")
	})

	t.Run("a pending read-only tool is blocked on resume", func(t *testing.T) {
		provider := newFakeAIProvider(t, aiSSEStep("ok"))
		f := newHandlersFixture(t)
		f.ingest(linesWithLevel()...)

		events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
			Instance:   "OpenAI",
			Permission: "read",
			Messages: []aiClientMessage{
				{Role: "user", Text: "ingest"},
				{Role: "assistant", ToolCalls: []aiClientToolCall{{ID: "c1", Name: "log_ingest", Args: json.RawMessage(`{"logs":[{"log":"x"}]}`)}}},
			},
			Approvals: map[string]bool{"c1": true},
		})
		assert.Equal(t, "blocked", events[0].Status)
		assert.Contains(t, events[0].Result, "read-only")
	})

	t.Run("a spent segment asks for the next one instead of failing", func(t *testing.T) {
		streams := make([]string, aiMaxSteps+1)
		for i := range streams {
			streams[i] = aiSSEStep("", aiProviderToolCall{ID: fmt.Sprintf("c%d", i), Function: aiProviderFunction{Name: "records", Arguments: `{"limit":1}`}})
		}
		provider := newFakeAIProvider(t, streams...)
		f := newHandlersFixture(t)
		f.ingest(linesWithLevel()...)

		events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
			Instance: "OpenAI",
			Messages: []aiClientMessage{{Role: "user", Text: "loop"}},
		})
		last := events[len(events)-1]
		assert.Equal(t, aiEventContinue, last.T)
		assert.Equal(t, aiMaxSteps, last.Steps)
		assert.Equal(t, aiMaxSteps, last.Calls)
		for _, ev := range events {
			assert.NotEqual(t, aiEventError, ev.T, "a long turn continues, it does not fail")
		}
	})

	t.Run("the next segment replays the transcript and carries on", func(t *testing.T) {
		provider := newFakeAIProvider(t, aiSSEStep("all done"))
		f := newHandlersFixture(t)

		calls := make([]aiClientToolCall, 0, aiMaxSteps)
		for i := 0; i < aiMaxSteps; i++ {
			result := "{}"
			calls = append(calls, aiClientToolCall{ID: fmt.Sprintf("c%d", i), Name: "records", Args: json.RawMessage(`{"limit":1}`), Result: &result})
		}
		events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
			Instance: "OpenAI",
			Messages: []aiClientMessage{
				{Role: "user", Text: "investigate"},
				{Role: "assistant", ToolCalls: calls},
			},
		})
		assert.Equal(t, []string{"text", "text", "done"}, aiEventTypes(events))

		requests := provider.recorded()
		require.Len(t, requests, 1)
		// system + user + the assistant's calls + one tool result each
		assert.Len(t, requests[0].Messages, 2+1+aiMaxSteps)
	})

	t.Run("an unparsable provider argument error is reported", func(t *testing.T) {
		// the model answers with an unknown tool that is actually not a tool:
		// the records tool with a bad JSON argument string from the provider
		provider := newFakeAIProvider(t, aiSSEStep("", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "records", Arguments: `{"limit":`}}))
		f := newHandlersFixture(t)
		events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
			Instance: "OpenAI",
			Messages: []aiClientMessage{{Role: "user", Text: "bad"}},
		})
		var last aiEvent
		for _, ev := range events {
			if ev.T == aiEventTool && ev.Status == "error" {
				last = ev
			}
		}
		assert.Contains(t, last.Result, "not valid JSON")
	})
}

// The tool result budget cuts a big page and tells the model so.
func TestAIChatTruncatesBigResults(t *testing.T) {
	provider := newFakeAIProvider(t, aiSSEStep("", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "records", Arguments: `{"limit":100}`}}), aiSSEStep("done"))
	f := newHandlersFixture(t)
	big := map[string]any{"level": "error", "msg": strings.Repeat("x", 500)}
	line, _ := json.Marshal(big)
	f.ingest(strings.Repeat(string(line)+"\n", 100))

	events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "big"}},
	})
	var toolEvent aiEvent
	for _, ev := range events {
		if ev.T == aiEventTool && ev.Status == "ok" {
			toolEvent = ev
		}
	}
	require.NotEmpty(t, toolEvent.Result)
	assert.Contains(t, toolEvent.Result, "truncated at")
}

func TestAIChatProviderTransportErrors(t *testing.T) {
	// an endpoint that is not reachable
	_, err := aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: "http://127.0.0.1:1", Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil)
	require.Error(t, err)

	// a success status whose error body is empty
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	_, err = aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Internal Server Error")
	server.Close()

	// a proxy that answered the stream with one JSON document containing the frames
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	result, err := aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "hi", result.Text)
	server.Close()
}

func TestAIChatProviderErrorEvent(t *testing.T) {
	provider := newFakeAIProvider(t)
	provider.status = http.StatusInternalServerError
	f := newHandlersFixture(t)

	events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "hi"}},
	})
	require.Len(t, events, 1)
	assert.Equal(t, aiEventError, events[0].T)
	assert.Contains(t, events[0].Message, "500")
}

func TestAIChatViewToolBadJSON(t *testing.T) {
	provider := newFakeAIProvider(t, aiSSEStep("", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "ui_view", Arguments: `not json`}}), aiSSEStep("done"))
	f := newHandlersFixture(t)
	events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "view"}},
	})
	var errEvent aiEvent
	for _, ev := range events {
		if ev.T == aiEventTool && ev.Status == "error" {
			errEvent = ev
		}
		assert.NotEqual(t, aiEventView, ev.T, "a broken view call is never applied")
	}
	assert.Contains(t, errEvent.Result, "view arguments are not valid JSON")
}

func TestAISystemPrompt(t *testing.T) {
	prompt := aiSystemPrompt(aiUIContext{Q: `level == "error"`, From: 1700000000000, To: 1700003600000, Order: "asc", Rows: 12}, aiPermissionRead)
	assert.Contains(t, prompt, "`level == \"error\"`")
	assert.Contains(t, prompt, "window:")
	assert.Contains(t, prompt, "- order: asc")
	assert.Contains(t, prompt, "rows on screen: 12")
	assert.Contains(t, prompt, "READ-ONLY")

	prompt = aiSystemPrompt(aiUIContext{}, aiPermissionFull)
	assert.Contains(t, prompt, "(no query — the whole buffer)")
	assert.Contains(t, prompt, "the whole buffer")
	assert.Contains(t, prompt, "- order: desc")
	assert.Contains(t, prompt, "Access: FULL")
}

func TestAIChatReplaysTranscriptWithResults(t *testing.T) {
	provider := newFakeAIProvider(t, aiSSEStep("continuing"))
	f := newHandlersFixture(t)
	f.ingest(linesWithLevel()...)

	events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{
			{Role: "user", Text: "show me"},
			{Role: "assistant", Text: "looking", ToolCalls: []aiClientToolCall{
				{ID: "c1", Name: "records", Args: json.RawMessage(`{"limit":1}`), Result: ptr("{}")},
				{ID: "c2", Name: "records", Args: json.RawMessage(`{"limit":1}`), Result: ptr("")},
			}},
			{Role: "assistant", Text: "continuing"},
		},
	})
	assert.Equal(t, []string{"text", "text", "done"}, aiEventTypes(events))
	requests := provider.recorded()
	require.Len(t, requests, 1)
	require.Len(t, requests[0].Messages, 6)
	assert.Equal(t, "looking", requests[0].Messages[2].Content)
	require.Len(t, requests[0].Messages[2].ToolCalls, 2)
	assert.Equal(t, "{}", requests[0].Messages[3].Content)
	assert.Equal(t, "ok", requests[0].Messages[4].Content, "an empty result is sent as ok, never as an empty tool message")
}

func ptr(value string) *string { return &value }

func TestAIChatRequestErrors(t *testing.T) {
	f := newHandlersFixture(t)
	config := aiChatConfig(AIInstance{Name: "Fake", BaseURL: "http://127.0.0.1:1/v1", Model: "m"})

	rec := httptest.NewRecorder()
	handleAIChat(config, f.clients)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/chat", strings.NewReader(`not json`)))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "not valid JSON")

	big := `{"instance":"Fake","messages":[{"role":"user","text":"` + strings.Repeat("x", aiMaxTranscriptBytes+10) + `"}]}`
	rec = httptest.NewRecorder()
	handleAIChat(config, f.clients)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/chat", strings.NewReader(big)))
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)

	// a ResponseWriter without Flush cannot stream
	rec = httptest.NewRecorder()
	handleAIChat(config, f.clients)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/chat", strings.NewReader(`{"messages":[]}`)))
	assert.Equal(t, http.StatusOK, rec.Code, "the recorder flushes; the no-flush path is below")

	var noFlush struct{ http.ResponseWriter }
	noFlush.ResponseWriter = httptest.NewRecorder()
	handleAIChat(config, f.clients)(noFlush, httptest.NewRequest(http.MethodPost, "/api/ai/chat", strings.NewReader(`{"messages":[]}`)))
	// the embedded writer does not implement Flusher through the wrapper type
	recorder := noFlush.ResponseWriter.(*httptest.ResponseRecorder)
	assert.Equal(t, http.StatusInternalServerError, recorder.Code)
}

func TestAIChatProviderBadURL(t *testing.T) {
	_, err := aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: "http://[::1", Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil)
	require.Error(t, err)
}

func TestAITruncateLog(t *testing.T) {
	assert.Equal(t, "short", aiTruncateLog("short", 10))
	assert.Equal(t, "0123456789…", aiTruncateLog("0123456789abcdef", 10))
	// a rune is not split
	assert.Equal(t, "żżż…", aiTruncateLog("żżżżż", 3))
	assert.Equal(t, "żżżżż", aiTruncateLog("żżżżż", 20))
}

func TestAICallsSinceUser(t *testing.T) {
	calls := func(n int) []aiClientToolCall {
		out := make([]aiClientToolCall, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, aiClientToolCall{ID: fmt.Sprintf("c%d", i), Name: "records", Args: json.RawMessage(`{}`)})
		}
		return out
	}
	messages := []aiClientMessage{
		{Role: "user", Text: "a"},
		{Role: "assistant", ToolCalls: calls(3)},
		{Role: "user", Text: "b"},
		{Role: "assistant", ToolCalls: calls(2)},
	}
	assert.Equal(t, 2, aiCallsSinceUser(messages), "only the calls after the last user message")
	assert.Equal(t, 3, aiCallsSinceUser(messages[:2]))
	assert.Equal(t, 0, aiCallsSinceUser(nil))
}

func TestAITrimToolResults(t *testing.T) {
	msgs := []aiProviderMessage{{Role: "system"}, {Role: "user"}}
	for i := 0; i < aiKeepToolResults+2; i++ {
		content := fmt.Sprintf(`{"items":[{},{},{}],"i":%d,"pad":%q}`, i, strings.Repeat("x", 500))
		msgs = append(msgs, aiProviderMessage{Role: "tool", ToolCallID: fmt.Sprintf("c%d", i), Content: content})
	}
	aiTrimToolResults(msgs)

	first := msgs[2].Content
	assert.Contains(t, first, `"trimmed":true`)
	assert.Contains(t, first, "3 rows")
	assert.Contains(t, first, "call the tool again")
	assert.Contains(t, msgs[3].Content, `"trimmed":true`)
	// the newest results stay whole
	assert.Contains(t, msgs[4].Content, `"pad"`)
	assert.Contains(t, msgs[len(msgs)-1].Content, `"pad"`)

	// an error body is summarized by its message, not as a byte count
	errorBody, _ := json.Marshal(map[string]any{"error": "unknown argument " + strings.Repeat("x", 200) + " for tool records"})
	errorsOnly := []aiProviderMessage{{Role: "user"}}
	for i := 0; i < aiKeepToolResults+1; i++ {
		errorsOnly = append(errorsOnly, aiProviderMessage{Role: "tool", Content: string(errorBody)})
	}
	aiTrimToolResults(errorsOnly)
	assert.Contains(t, errorsOnly[1].Content, "failed: unknown argument")
	assert.Contains(t, errorsOnly[1].Content, "trimmed")

	// a short result is not touched
	short := []aiProviderMessage{{Role: "user"}}
	for i := 0; i < aiKeepToolResults+3; i++ {
		short = append(short, aiProviderMessage{Role: "tool", Content: "ok"})
	}
	aiTrimToolResults(short)
	assert.Equal(t, "ok", short[1].Content)

	// running twice changes nothing (the trimmed form is recognized)
	aiTrimToolResults(msgs)
	assert.Equal(t, first, msgs[2].Content)
}

func TestAITurnBudget(t *testing.T) {
	calls := func(n int) []aiClientToolCall {
		out := make([]aiClientToolCall, 0, n)
		for i := 0; i < n; i++ {
			result := "{}"
			out = append(out, aiClientToolCall{ID: fmt.Sprintf("c%d", i), Name: "records", Args: json.RawMessage(`{"limit":1}`), Result: &result})
		}
		return out
	}

	t.Run("the transcript's calls since the user message spend the budget", func(t *testing.T) {
		provider := newFakeAIProvider(t, aiSSEStep("never"))
		f := newHandlersFixture(t)

		events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
			Instance: "OpenAI",
			Messages: []aiClientMessage{
				{Role: "user", Text: "long"},
				{Role: "assistant", ToolCalls: calls(aiMaxToolCalls)},
			},
		})
		require.Len(t, events, 1)
		assert.Equal(t, aiEventError, events[0].T)
		assert.Contains(t, events[0].Message, fmt.Sprintf("%d tool calls", aiMaxToolCalls))
		assert.Contains(t, events[0].Message, "send another message")
		assert.Empty(t, provider.recorded(), "the budget stops the turn before another model call")
	})

	t.Run("a new user message starts a new budget", func(t *testing.T) {
		provider := newFakeAIProvider(t, aiSSEStep("ok"))
		f := newHandlersFixture(t)

		events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
			Instance: "OpenAI",
			Messages: []aiClientMessage{
				{Role: "user", Text: "long"},
				{Role: "assistant", ToolCalls: calls(aiMaxToolCalls)},
				{Role: "user", Text: "carry on"},
			},
		})
		types := aiEventTypes(events)
		assert.Equal(t, aiEventDone, types[len(types)-1])
		assert.NotContains(t, types, aiEventError)
		assert.Len(t, provider.recorded(), 1)
	})

	t.Run("the budget leaves room for a long investigation", func(t *testing.T) {
		assert.GreaterOrEqual(t, aiMaxToolCalls, 100)
		assert.GreaterOrEqual(t, aiMaxSteps, 16)
	})
}
