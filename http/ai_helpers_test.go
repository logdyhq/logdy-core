package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/logdyhq/logdy-core/sources"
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
	result, err := aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, func(delta string) { streamed = append(streamed, delta) }, nil)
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
	_, err := aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "quota exceeded")
	server.Close()

	server = bad(`{"choices":[]}`)
	_, err = aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no choices")
	server.Close()

	server = bad(`not json`)
	_, err = aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a completion")
	server.Close()

	// an error chunk inside the stream
	stream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"error\":{\"message\":\"overloaded\"}}\n\n"))
	}))
	_, err = aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: stream.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "overloaded")
	stream.Close()

	// an unreadable chunk inside the stream
	stream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {oops\n\n"))
	}))
	_, err = aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: stream.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil, nil)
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
func TestAIChatPaginatesBigResults(t *testing.T) {
	// One record so large that a page cannot hold its row: the JSON paging
	// gives up and the answer is paged by bytes, with the "$page" block on the
	// first line. tool_page fetches the next slice.
	provider := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "records", Arguments: `{"limit":100}`}}),
		aiSSEStep("", aiProviderToolCall{ID: "c2", Function: aiProviderFunction{Name: "tool_page", Arguments: `{"tool":"records","args":{"limit":100},"page":2}`}}),
		aiSSEStep("done"),
	)
	f := newHandlersFixture(t)
	big := map[string]any{"level": "error", "msg": strings.Repeat("x", 500)}
	line, _ := json.Marshal(big)
	f.ingest(strings.Repeat(string(line)+"\n", 100))

	events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "big"}},
	})

	var first, second aiEvent
	for _, ev := range events {
		if ev.T != aiEventTool {
			continue
		}
		switch ev.Name {
		case "records":
			first = ev
		case "tool_page":
			second = ev
		}
	}
	require.NotEmpty(t, first.Result)
	require.NotEmpty(t, second.Result)
	assert.LessOrEqual(t, len(first.Result), aiMaxToolResultBytes)
	assert.LessOrEqual(t, len(second.Result), aiMaxToolResultBytes)
	// a text page: the "$page" block on its own line, then the bytes
	header := func(content string) aiPageInfo {
		nl := strings.IndexByte(content, '\n')
		require.Greater(t, nl, 0)
		var head struct {
			Page aiPageInfo `json:"$page"`
		}
		require.NoError(t, json.Unmarshal([]byte(content[:nl]), &head))
		return head.Page
	}
	h1, h2 := header(first.Result), header(second.Result)
	assert.Equal(t, 1, h1.Page)
	assert.Equal(t, 2, h2.Page)
	assert.Equal(t, h1.Pages, h2.Pages)
	assert.Greater(t, h1.Pages, 1)
	assert.Equal(t, h1.LastByte, h2.FirstByte, "page 2 starts where page 1 stopped")
	assert.Equal(t, h1.NextPage, 2)
	assert.Greater(t, len(first.Result)-strings.IndexByte(first.Result, '\n')-1, 1000)
	assert.Contains(t, first.Summary, "page 1/")
	assert.Contains(t, second.Summary, "page 2/")
}

func TestAIPageJSON(t *testing.T) {
	items := make([]map[string]any, 0, 300)
	for i := 0; i < 300; i++ {
		items = append(items, map[string]any{"seq": i + 1, "content": strings.Repeat("x", 200), "n": i})
	}
	body, _ := json.Marshal(map[string]any{"items": items, "next_after_seq": 300, "returned": 300, "truncated": false})
	require.Greater(t, len(body), aiMaxToolResultBytes)

	var all []any
	page := 1
	var info aiPageInfo
	for {
		content, got, err := aiPageResult("records", map[string]any{"limit": 300}, body, page)
		require.NoError(t, err)
		info = got
		assert.LessOrEqual(t, len(content), aiMaxToolResultBytes)
		var doc struct {
			Items     []map[string]any `json:"items"`
			NextAfter int              `json:"next_after_seq"`
			Returned  int              `json:"returned"`
			Page      aiPageInfo       `json:"$page"`
		}
		require.NoError(t, json.Unmarshal([]byte(content), &doc), "every page is valid JSON")
		assert.Equal(t, 300, doc.NextAfter, "the other fields stay in every page")
		assert.Equal(t, 300, doc.Returned)
		assert.Equal(t, page, doc.Page.Page)
		assert.Equal(t, got.Pages, doc.Page.Pages)
		assert.Equal(t, len(doc.Items), doc.Page.LastItem-doc.Page.FirstItem+1)
		assert.Equal(t, "records", doc.Page.Tool)
		for _, it := range doc.Items {
			all = append(all, it)
		}
		if page == got.Pages {
			break
		}
		page++
	}
	assert.Len(t, all, 300, "the pages carry every item once")
	assert.Greater(t, info.Pages, 1)
	assert.Equal(t, 300, info.TotalItems)

	first, _, err := aiPageResult("records", map[string]any{"limit": 300}, body, 1)
	require.NoError(t, err)
	assert.Contains(t, first, `"args":{"limit":300}`)
	assert.Contains(t, first, `"next_page":2`)

	// the page number is checked
	_, _, err = aiPageResult("records", nil, body, 0)
	require.Error(t, err)
	_, _, err = aiPageResult("records", nil, body, info.Pages+1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "out of range")
}

func TestAIPageText(t *testing.T) {
	body := []byte(strings.Repeat("line ż and more\n", 1000))
	_, first, err := aiPageResult("log_download", map[string]any{"limit": 10}, body, 1)
	require.NoError(t, err)
	assert.Greater(t, first.Pages, 1)
	assert.Equal(t, 0, first.FirstByte)

	joined := ""
	prev := 0
	for page := 1; page <= first.Pages; page++ {
		content, info, err := aiPageResult("log_download", nil, body, page)
		require.NoError(t, err)
		assert.LessOrEqual(t, len(content), aiMaxToolResultBytes)
		assert.Equal(t, prev, info.FirstByte)
		assert.Equal(t, page, info.Page)
		assert.Equal(t, first.Pages, info.Pages)
		prev = info.LastByte
		nl := strings.IndexByte(content, '\n')
		require.Greater(t, nl, 0)
		var head struct {
			Page aiPageInfo `json:"$page"`
		}
		require.NoError(t, json.Unmarshal([]byte(content[:nl]), &head))
		assert.Equal(t, page, head.Page.Page)
		joined += content[nl+1:]
	}
	assert.Equal(t, string(body), joined, "the pages join back into the original text")
	assert.Equal(t, len(body), prev)

	// a map of arrays cannot be sliced by an array item list and is text-paged
	_, info, err := aiPageResult("facets", nil, []byte(`{"facets":{"level":[`+strings.Repeat(`{"value":"x","count":1},`, 1800)+`{"value":"y","count":1}]}}`), 1)
	require.NoError(t, err)
	assert.Greater(t, info.Pages, 1)
}

func TestAIChatPagesBigResults(t *testing.T) {
	provider := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "records", Arguments: `{"limit":300}`}}),
		aiSSEStep("", aiProviderToolCall{ID: "c2", Function: aiProviderFunction{Name: "tool_page", Arguments: `{"tool":"records","args":{"limit":300},"page":2}`}}),
		aiSSEStep("done"),
	)
	f := newHandlersFixture(t)
	for i := 0; i < 300; i++ {
		line, _ := json.Marshal(map[string]any{"level": "error", "msg": strings.Repeat("x", 200), "n": i})
		f.ingest(string(line))
	}

	events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "the errors"}},
	})

	var first, second aiEvent
	for _, ev := range events {
		if ev.T != aiEventTool {
			continue
		}
		switch ev.Name {
		case "records":
			first = ev
		case "tool_page":
			second = ev
		}
	}
	require.NotEmpty(t, first.Result)
	require.NotEmpty(t, second.Result)
	assert.LessOrEqual(t, len(first.Result), aiMaxToolResultBytes)
	assert.LessOrEqual(t, len(second.Result), aiMaxToolResultBytes)

	var p1, p2 struct {
		Page  aiPageInfo        `json:"$page"`
		Items []json.RawMessage `json:"items"`
	}
	require.NoError(t, json.Unmarshal([]byte(first.Result), &p1))
	require.NoError(t, json.Unmarshal([]byte(second.Result), &p2))
	assert.Equal(t, 1, p1.Page.Page)
	assert.Equal(t, 2, p2.Page.Page)
	assert.Equal(t, p1.Page.NextPage, 2)
	assert.Equal(t, p1.Page.Pages, p2.Page.Pages)
	assert.Greater(t, p1.Page.Pages, 1)
	assert.Greater(t, len(p1.Items), 0)
	assert.Less(t, len(p1.Items), 300, "page 1 is a slice of the rows")
	assert.Equal(t, p1.Page.LastItem+1, p2.Page.FirstItem, "page 2 continues the items")
	assert.Contains(t, first.Summary, "page 1/")
	assert.Contains(t, second.Summary, "records")
	assert.Contains(t, second.Summary, "page 2/")

	// the model's last request carries both pages as tool results
	requests := provider.recorded()
	require.GreaterOrEqual(t, len(requests), 3)
	var contents string
	for _, msg := range requests[len(requests)-1].Messages {
		if msg.Role == "tool" {
			contents += msg.Content
		}
	}
	assert.Contains(t, contents, `"first_item":1`)
	assert.Contains(t, contents, `"page":2`)
}

func TestAIChatPageRefusals(t *testing.T) {
	provider := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "tool_page", Arguments: `{"tool":"buffer_reset","args":{},"page":1}`}}),
		aiSSEStep("", aiProviderToolCall{ID: "c2", Function: aiProviderFunction{Name: "tool_page", Arguments: `{"tool":"records","args":{"limit":1},"page":99}`}}),
		aiSSEStep("", aiProviderToolCall{ID: "c3", Function: aiProviderFunction{Name: "tool_page", Arguments: `{"tool":"nope","args":{},"page":1}`}}),
		aiSSEStep("", aiProviderToolCall{ID: "c4", Function: aiProviderFunction{Name: "tool_page", Arguments: `{"tool":"records","args":{"limit":1},"page":0}`}}),
		aiSSEStep("done"),
	)
	f := newHandlersFixture(t)
	f.ingest(linesWithLevel()...)

	events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "pages"}},
	})
	var errs []string
	for _, ev := range events {
		if ev.T == aiEventTool && ev.Name == "tool_page" && ev.Status == "error" {
			errs = append(errs, ev.Result)
		}
	}
	require.Len(t, errs, 4)
	assert.Contains(t, errs[0], "only read-only tools can be paged")
	assert.Contains(t, errs[1], "out of range")
	assert.Contains(t, errs[2], "unknown tool")
	assert.Contains(t, errs[3], "positive integer")
}

func TestAIChatProviderTransportErrors(t *testing.T) {
	// an endpoint that is not reachable
	_, err := aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: "http://127.0.0.1:1", Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil, nil)
	require.Error(t, err)

	// a success status whose error body is empty
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	_, err = aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Internal Server Error")
	server.Close()

	// a proxy that answered the stream with one JSON document containing the frames
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	result, err := aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil, nil)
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
	prompt := aiSystemPrompt(aiUIContext{Q: `level == "error"`, From: 1700000000000, To: 1700003600000, Order: "asc", Rows: 12}, aiPermissionRead, nil, false)
	assert.Contains(t, prompt, "`level == \"error\"`")
	assert.Contains(t, prompt, "window:")
	assert.Contains(t, prompt, "- order: asc")
	assert.Contains(t, prompt, "rows on screen: 12")
	assert.Contains(t, prompt, "READ-ONLY")

	prompt = aiSystemPrompt(aiUIContext{}, aiPermissionFull, nil, false)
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
	_, err := aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: "http://[::1", Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil, nil)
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

func TestAICompactSourcesList(t *testing.T) {
	body := `{
		"detections": [
			{"source":"journald","matched":true,"readable":true,"hits":[{"target":"/run/log/journal"}],"candidates":["/run/log/journal"],
			 "items":[{"id":"nginx.service","kind":"unit","label":"nginx.service"},{"id":"pm2-trader.service","kind":"unit","label":"pm2-trader.service"}]},
			{"source":"pm2","matched":true,"readable":true,
			 "items":[{"id":"/root/.pm2/logs/trader-out.log","kind":"file","label":"trader-out.log","size":1234},
			          {"id":"/root/.pm2/logs/trader-out__2026-12-28_00-00-00.log","kind":"file","label":"trader-out__2026-12-28_00-00-00.log","size":99}]}
		],
		"attachments": [{"source":"pm2","items":["/root/.pm2/logs/trader-out.log"],"lines":20416,"follow":true}]
	}`

	out, ok := aiCompactSourcesList([]byte(body))
	require.True(t, ok)

	var got struct {
		Sources []struct {
			Source   string   `json:"source"`
			Matched  bool     `json:"matched"`
			Readable bool     `json:"readable"`
			Attached bool     `json:"attached"`
			Items    []string `json:"items"`
		} `json:"sources"`
		Attachments []struct {
			Source string   `json:"source"`
			Items  []string `json:"items"`
			Lines  uint64   `json:"lines"`
		} `json:"attachments"`
	}
	require.NoError(t, json.Unmarshal(out, &got))
	require.Len(t, got.Sources, 2)
	assert.Equal(t, "journald", got.Sources[0].Source)
	assert.Equal(t, []string{"nginx.service", "pm2-trader.service"}, got.Sources[0].Items)
	assert.False(t, got.Sources[0].Attached)
	assert.Equal(t, "pm2", got.Sources[1].Source)
	assert.True(t, got.Sources[1].Attached)
	assert.Equal(t, []string{
		"/root/.pm2/logs/trader-out.log",
		"/root/.pm2/logs/trader-out__2026-12-28_00-00-00.log",
	}, got.Sources[1].Items)
	require.Len(t, got.Attachments, 1)
	assert.Equal(t, []string{"/root/.pm2/logs/trader-out.log"}, got.Attachments[0].Items)
	assert.Equal(t, uint64(20416), got.Attachments[0].Lines)

	// the bulk is gone
	assert.NotContains(t, string(out), "candidates")
	assert.NotContains(t, string(out), "hits")
	assert.NotContains(t, string(out), `"size"`)

	_, ok = aiCompactSourcesList([]byte(`{"items":[]}`))
	assert.False(t, ok)
	_, ok = aiCompactSourcesList([]byte(`not json`))
	assert.False(t, ok)
}

type fixedSources struct {
	detections []sources.Detection
	attached   []sources.AttachmentInfo
}

func (f fixedSources) Detect() []sources.Detection           { return f.detections }
func (f fixedSources) Attachments() []sources.AttachmentInfo { return f.attached }
func (f fixedSources) Attach(string) (*sources.AttachmentInfo, error) {
	return nil, fmt.Errorf("not in this test")
}
func (f fixedSources) AttachItems(string, []string, bool) (*sources.AttachmentInfo, error) {
	return nil, fmt.Errorf("not in this test")
}
func (f fixedSources) AttachWithOptions(string, []string, sources.AttachOptions) (*sources.AttachmentInfo, error) {
	return nil, fmt.Errorf("not in this test")
}
func (f fixedSources) Detach(string) bool { return false }
func (f fixedSources) DetachAll()         {}
func (f fixedSources) FieldStats(string, string) sources.FieldStats {
	return sources.FieldStats{}
}
func (f fixedSources) LoadProgress() sources.LoadProgress { return sources.LoadProgress{} }

func TestAIChatSeesEverySourcesItem(t *testing.T) {
	// The raw API answer is over the 16 KiB tool-result cap, so before the
	// compact form the model never saw the later items (pm2's rotated files).
	items := make([]sources.Item, 0, 100)
	for i := 0; i < 100; i++ {
		id := fmt.Sprintf("/root/.pm2/logs/data-ingestion-worker-out-%03d__2026-12-28_00-00-00.log", i)
		items = append(items, sources.Item{ID: id, Kind: "file", Label: fmt.Sprintf("data-ingestion-worker-out-%03d__2026-12-28_00-00-00.log", i), Size: 12345678})
	}
	last := items[len(items)-1].ID

	src := fixedSources{
		detections: []sources.Detection{
			{Source: "journald", Matched: true, Readable: true, Items: []sources.Item{{ID: "nginx.service", Kind: "unit", Label: "nginx.service"}}},
			{Source: "pm2", Matched: true, Readable: true, Items: items, Candidates: []string{"/root/.pm2/logs/*-out.log"}},
		},
		attached: []sources.AttachmentInfo{{Source: "pm2", Items: []string{items[0].ID}, Lines: 20416, Follow: true}},
	}

	provider := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "sources_list", Arguments: `{}`}}),
		aiSSEStep("listing"),
	)
	f := newHandlersFixture(t)
	config := aiChatConfig(provider.instance("OpenAI"))
	config.Sources = src

	events := chatEvents(t, config, f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "which pm2 files are there?"}},
	})

	var tool aiEvent
	for _, ev := range events {
		if ev.T == aiEventTool && ev.Status == "ok" {
			tool = ev
		}
	}
	require.NotEmpty(t, tool.Result)
	assert.Less(t, len(tool.Result), aiMaxToolResultBytes, "the compact list fits the cap")
	assert.Contains(t, tool.Result, last, "the last item is in the result the model sees")
	assert.Contains(t, tool.Result, `"attached":true`)
	assert.Contains(t, tool.Summary, "2 sources")

	requests := provider.recorded()
	require.Len(t, requests, 2)
	var toolMessage string
	for _, msg := range requests[1].Messages {
		if msg.Role == "tool" {
			toolMessage = msg.Content
		}
	}
	assert.Contains(t, toolMessage, last, "the model's conversation carries the whole list")
}

// aiSSEStepThinking renders a step that streams reasoning_content first (in
// two deltas) and then the text.
func aiSSEStepThinking(reasoning, text string) string {
	half := len(reasoning) / 2
	chunks := []map[string]any{
		{"choices": []any{map[string]any{"delta": map[string]any{"reasoning_content": reasoning[:half]}}}},
		{"choices": []any{map[string]any{"delta": map[string]any{"reasoning_content": reasoning[half:]}}}},
		{"choices": []any{map[string]any{"delta": map[string]any{"content": text}}}},
		{"choices": []any{map[string]any{"delta": map[string]any{}, "finish_reason": "stop"}}},
	}
	var b strings.Builder
	for _, chunk := range chunks {
		raw, _ := json.Marshal(chunk)
		b.WriteString("data: " + string(raw) + "\n\n")
	}
	b.WriteString("data: [DONE]\n\n")
	return b.String()
}

func TestAIChatStreamsReasoningAsThinking(t *testing.T) {
	provider := newFakeAIProvider(t, aiSSEStepThinking("Let me check the buffer first.", "Nothing is failing."))
	f := newHandlersFixture(t)

	events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "anything wrong?"}},
	})
	types := aiEventTypes(events)
	assert.Equal(t, []string{aiEventThinking, aiEventThinking, aiEventText, aiEventDone}, types)

	var thinking, text string
	for _, ev := range events {
		switch ev.T {
		case aiEventThinking:
			thinking += ev.D
		case aiEventText:
			text += ev.D
		}
	}
	assert.Equal(t, "Let me check the buffer first.", thinking)
	assert.Equal(t, "Nothing is failing.", text)

	// the reasoning is progress for the user, never replayed to the model
	requests := provider.recorded()
	require.Len(t, requests, 1)
	raw, _ := json.Marshal(requests[0].Messages)
	assert.NotContains(t, string(raw), "reasoning")
	assert.NotContains(t, string(raw), "Let me check")
}

func TestAIChatRetriesTransientProviderFailures(t *testing.T) {
	provider := newFakeAIProvider(t, aiSSEStep("All good."))
	provider.failFirst = 1
	f := newHandlersFixture(t)

	events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "hi"}},
	})
	types := aiEventTypes(events)
	assert.Equal(t, aiEventDone, types[len(types)-1])
	assert.NotContains(t, types, aiEventError)
	assert.Len(t, provider.recorded(), 2, "the 500 was retried once")

	// when every attempt fails the turn reports the last error
	failing := newFakeAIProvider(t, aiSSEStep("never"))
	failing.failFirst = aiProviderAttempts
	events = chatEvents(t, aiChatConfig(failing.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "hi"}},
	})
	last := events[len(events)-1]
	assert.Equal(t, aiEventError, last.T)
	assert.Contains(t, last.Message, "500")
	assert.Len(t, failing.recorded(), aiProviderAttempts, "no more than aiProviderAttempts tries")
}

func TestAIChatCompletionShapesReasoning(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"hi","reasoning_content":"a thought","tool_calls":[]},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	var thinking []string
	result, err := aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil, func(delta string) { thinking = append(thinking, delta) })
	require.NoError(t, err)
	assert.Equal(t, "hi", result.Text)
	assert.Equal(t, "a thought", result.Reasoning)
	assert.Equal(t, []string{"a thought"}, thinking)
}

func TestAIReasoningVariants(t *testing.T) {
	// some providers send "reasoning" (a string) instead of reasoning_content
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"reasoning\":\"a thought\"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"done\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	defer server.Close()
	var thinking []string
	result, err := aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil, func(delta string) { thinking = append(thinking, delta) })
	require.NoError(t, err)
	assert.Equal(t, "done", result.Text)
	assert.Equal(t, "a thought", result.Reasoning)
	assert.Equal(t, []string{"a thought"}, thinking)

	assert.Equal(t, "", aiReasoningText("", json.RawMessage(`{"x":1}`)), "an object in reasoning is ignored")
	assert.Equal(t, "", aiReasoningText("", nil))
	assert.Equal(t, "t", aiReasoningText("", json.RawMessage(`"t"`)))
	assert.Equal(t, "c", aiReasoningText("c", json.RawMessage(`"r"`)), "reasoning_content wins")
}

func TestAIPageEmptyText(t *testing.T) {
	content, info, err := aiPageResult("log_download", nil, nil, 1)
	require.NoError(t, err)
	assert.Equal(t, 1, info.Pages)
	assert.Equal(t, 0, info.TotalBytes)
	assert.Contains(t, content, `"pages":1`)
	assert.Contains(t, content, `"tool":"log_download"`)
	_, _, err = aiPageResult("log_download", nil, nil, 2)
	require.Error(t, err)
}

func TestAISystemPromptTeachesTheQueryLanguage(t *testing.T) {
	prompt := aiSystemPrompt(aiUIContext{}, aiPermissionFull, nil, false)
	assert.Contains(t, prompt, "Query language (Breser)")
	assert.Contains(t, prompt, "origin.file")
	assert.Contains(t, prompt, "origin.service")
	assert.Contains(t, prompt, "There is no field:value syntax")
	assert.Contains(t, prompt, "@contains")
	assert.Contains(t, prompt, "query error: parsing errors")
}

func TestAIChatReportsUsage(t *testing.T) {
	usageChunk := `{"choices":[],"usage":{"prompt_tokens":120,"completion_tokens":35,"prompt_tokens_details":{"cached_tokens":64}}}`
	step := strings.Replace(aiSSEStep("Hi there."), "data: [DONE]", "data: "+usageChunk+"\n\ndata: [DONE]", 1)
	provider := newFakeAIProvider(t, step)
	f := newHandlersFixture(t)

	events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "hi"}},
	})
	var usage *aiEvent
	for i := range events {
		if events[i].T == aiEventUsage {
			usage = &events[i]
		}
	}
	require.NotNil(t, usage)
	assert.Equal(t, 120, usage.Input, "the prompt")
	assert.Equal(t, 35, usage.Output, "the answer")
	assert.Equal(t, 64, usage.Cached, "the cached share of the prompt")
	assert.Equal(t, 120, usage.Context, "the context the model saw")
	assert.Equal(t, DefaultAIContextTokens, usage.Window)

	// DeepSeek reports the cached part as prompt_cache_hit_tokens; the window
	// comes from the instance's configuration when it names one
	deepseek := `{"choices":[],"usage":{"prompt_tokens":200,"completion_tokens":10,"prompt_cache_hit_tokens":128}}`
	step = strings.Replace(aiSSEStep("ok"), "data: [DONE]", "data: "+deepseek+"\n\ndata: [DONE]", 1)
	provider = newFakeAIProvider(t, step)
	inst := provider.instance("OpenAI")
	inst.ContextTokens = 64000
	events = chatEvents(t, aiChatConfig(inst), f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "hi"}},
	})
	usage = nil
	for i := range events {
		if events[i].T == aiEventUsage {
			usage = &events[i]
		}
	}
	require.NotNil(t, usage)
	assert.Equal(t, 200, usage.Input)
	assert.Equal(t, 10, usage.Output)
	assert.Equal(t, 128, usage.Cached)
	assert.Equal(t, 64000, usage.Window)

	// the request asks for the usage of a streamed answer
	requests := provider.recorded()
	require.NotEmpty(t, requests)
	assert.Equal(t, true, requests[0].StreamOptions["include_usage"])
}

func TestAIUsageWireShapes(t *testing.T) {
	assert.Equal(t, aiUsage{}, (*aiUsageWire)(nil).usage())
	u := (&aiUsageWire{PromptTokens: 9, CompletionTokens: 2}).usage()
	assert.Equal(t, aiUsage{Input: 9, Output: 2}, u)
	u = (&aiUsageWire{PromptTokens: 9, PromptCacheHitTokens: 4}).usage()
	assert.Equal(t, 4, u.Cached)
	details := &aiUsageWire{PromptTokens: 9, PromptCacheHitTokens: 4, PromptTokensDetails: &struct {
		CachedTokens int `json:"cached_tokens"`
	}{CachedTokens: 6}}
	assert.Equal(t, 6, details.usage().Cached, "OpenAI's details win over the DeepSeek field")
	inst := AIInstance{}
	assert.Equal(t, DefaultAIContextTokens, inst.ContextWindow())
	inst.ContextTokens = 32000
	assert.Equal(t, 32000, inst.ContextWindow())
}

// aiSSEStepThinkingCall is aiSSEStepThinking plus tool calls: reasoning deltas,
// then the call deltas, then the finish.
func aiSSEStepThinkingCall(reasoning string, calls ...aiProviderToolCall) string {
	var b strings.Builder
	if reasoning != "" {
		raw, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"reasoning_content": reasoning}}}})
		b.WriteString("data: " + string(raw) + "\n\n")
	}
	for _, call := range calls {
		args := call.Function.Arguments
		first, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{
			map[string]any{"index": 0, "id": call.ID, "type": "function", "function": map[string]any{"name": call.Function.Name, "arguments": args[:1]}},
		}}}}})
		b.WriteString("data: " + string(first) + "\n\n")
		rest, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{
			map[string]any{"index": 0, "function": map[string]any{"arguments": args[1:]}},
		}}}}})
		b.WriteString("data: " + string(rest) + "\n\n")
	}
	finish, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{}, "finish_reason": "stop"}}})
	b.WriteString("data: " + string(finish) + "\n\ndata: [DONE]\n\n")
	return b.String()
}

func aiPointerText(t *testing.T, msg aiProviderMessage) string {
	t.Helper()
	require.NotNil(t, msg.ReasoningContent, "the assistant message carries reasoning_content")
	return *msg.ReasoningContent
}

func TestAIChatReplaysTranscriptReasoning(t *testing.T) {
	provider := newFakeAIProvider(t, aiSSEStep("ok"))
	f := newHandlersFixture(t)
	config := aiChatConfig(provider.instance("OpenAI"))
	meta := `{"records":0}`
	chatEvents(t, config, f.clients, aiChatTurnRequest{Instance: "OpenAI", Messages: []aiClientMessage{
		{Role: "user", Text: "what failed?"},
		{Role: "assistant", Text: "Checking.", Reasoning: "I should read meta first.", ToolCalls: []aiClientToolCall{
			{ID: "c1", Name: "meta", Args: json.RawMessage(`{}`), Result: &meta},
		}},
		{Role: "user", Text: "and then?"},
	}})
	requests := provider.recorded()
	require.Len(t, requests, 1)
	var assistant *aiProviderMessage
	for i := range requests[0].Messages {
		if requests[0].Messages[i].Role == "assistant" {
			assistant = &requests[0].Messages[i]
		}
	}
	require.NotNil(t, assistant)
	assert.Equal(t, "I should read meta first.", aiPointerText(t, *assistant))
	assert.Equal(t, "Checking.", assistant.Content)
}

func TestAIChatThinkingModeFillsEmptyReasoning(t *testing.T) {
	provider := newFakeAIProvider(t, aiSSEStep("ok"))
	f := newHandlersFixture(t)
	config := aiChatConfig(provider.instance("OpenAI"))
	meta := `{}`
	chatEvents(t, config, f.clients, aiChatTurnRequest{Instance: "OpenAI", Messages: []aiClientMessage{
		{Role: "user", Text: "q"},
		{Role: "assistant", Text: "a", ToolCalls: []aiClientToolCall{{ID: "c1", Name: "meta", Result: &meta}}},
		{Role: "assistant", Text: "b", Reasoning: "thought", ToolCalls: []aiClientToolCall{{ID: "c2", Name: "meta", Result: &meta}}},
		{Role: "user", Text: "q2"},
	}})
	requests := provider.recorded()
	require.Len(t, requests, 1)
	var assistants []aiProviderMessage
	for _, msg := range requests[0].Messages {
		if msg.Role == "assistant" {
			assistants = append(assistants, msg)
		}
	}
	require.Len(t, assistants, 2)
	assert.Equal(t, "", aiPointerText(t, assistants[0]), "a thinking-mode conversation fills the empty reasoning")
	assert.Equal(t, "thought", aiPointerText(t, assistants[1]))
}

func TestAIChatReplaysInTurnReasoning(t *testing.T) {
	provider := newFakeAIProvider(t,
		aiSSEStepThinkingCall("let me read meta", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "meta", Arguments: "{}"}}),
		aiSSEStep("All done."),
	)
	f := newHandlersFixture(t)
	config := aiChatConfig(provider.instance("OpenAI"))
	events := chatEvents(t, config, f.clients, aiChatTurnRequest{Instance: "OpenAI", Messages: []aiClientMessage{{Role: "user", Text: "q"}}})
	assert.Equal(t, aiEventDone, events[len(events)-1].T)
	requests := provider.recorded()
	require.Len(t, requests, 2)
	var assistant *aiProviderMessage
	for i := range requests[1].Messages {
		if requests[1].Messages[i].Role == "assistant" {
			assistant = &requests[1].Messages[i]
		}
	}
	require.NotNil(t, assistant)
	assert.Equal(t, "let me read meta", aiPointerText(t, *assistant))
}

func TestAIChatRetriesReasoningRejection(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		n := len(bodies)
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"The ` + "`reasoning_content`" + ` in the thinking mode must be passed back to the API."}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(aiSSEStep("ok")))
	}))
	defer server.Close()

	f := newHandlersFixture(t)
	config := aiChatConfig(AIInstance{Name: "x", BaseURL: server.URL, Model: "m"})
	meta := `{}`
	events := chatEvents(t, config, f.clients, aiChatTurnRequest{Instance: "x", Messages: []aiClientMessage{
		{Role: "user", Text: "q"},
		{Role: "assistant", Text: "a", ToolCalls: []aiClientToolCall{{ID: "c1", Name: "meta", Result: &meta}}},
		{Role: "user", Text: "q2"},
	}})
	assert.Equal(t, aiEventDone, events[len(events)-1].T)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, bodies, 2, "the rejection was retried once")
	var first, second struct {
		Messages []aiProviderMessage `json:"messages"`
	}
	require.NoError(t, json.Unmarshal([]byte(bodies[0]), &first))
	require.NoError(t, json.Unmarshal([]byte(bodies[1]), &second))
	for _, msg := range first.Messages {
		if msg.Role == "assistant" {
			assert.Nil(t, msg.ReasoningContent, "the first attempt had no reasoning to send")
		}
	}
	found := false
	for _, msg := range second.Messages {
		if msg.Role == "assistant" {
			found = true
			require.NotNil(t, msg.ReasoningContent)
			assert.Equal(t, "", *msg.ReasoningContent)
		}
	}
	assert.True(t, found)
}

func TestAIStreamHasReasoningFlag(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"x\",\"reasoning_content\":\"\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	defer server.Close()
	result, err := aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil, nil)
	require.NoError(t, err)
	assert.True(t, result.HasReasoning, "an empty reasoning_content field still marks thinking mode")

	server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	defer server2.Close()
	result, err = aiChatCompletion(t.Context(), AIInstance{Name: "x", BaseURL: server2.URL, Model: "m"}, []aiProviderMessage{{Role: "user", Content: "hi"}}, nil, nil, nil)
	require.NoError(t, err)
	assert.False(t, result.HasReasoning)

	msgs := []aiProviderMessage{{Role: "system"}, {Role: "assistant", Content: "a"}, {Role: "user"}, {Role: "assistant", Content: "b", ReasoningContent: strPtr("keep")}}
	aiFillReasoning(msgs)
	assert.Equal(t, "", *msgs[1].ReasoningContent)
	assert.Equal(t, "keep", *msgs[3].ReasoningContent)
	assert.Nil(t, msgs[0].ReasoningContent, "only assistant messages get the field")
	assert.True(t, aiReasoningError(errors.New(`400: The reasoning_content in the thinking mode must be passed back`)))
	assert.False(t, aiReasoningError(errors.New("500: boom")))
}

func strPtr(s string) *string { return &s }
