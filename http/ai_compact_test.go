package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAICompactTranscript(t *testing.T) {
	ok := "a summary"
	messages := []aiClientMessage{
		{Role: "user", Text: "what failed?"},
		{Role: "assistant", Text: "Let me check.", ToolCalls: []aiClientToolCall{
			{ID: "c1", Name: "records", Args: json.RawMessage(`{"limit":3}`), Result: &ok},
			{ID: "c2", Name: "buffer_reset"},
		}},
	}
	got := aiCompactTranscript(messages)
	assert.Contains(t, got, "User: what failed?")
	assert.Contains(t, got, "Assistant: Let me check.")
	assert.Contains(t, got, `Assistant called records {"limit":3}`)
	assert.Contains(t, got, "Result: a summary")
	assert.Contains(t, got, "Assistant called buffer_reset {}")
	assert.Contains(t, got, "waiting for the user's confirmation")

	// an error result is labelled, and a huge result is shortened
	long := strings.Repeat("x", aiCompactMaterialBytes*2)
	errText := "boom"
	got = aiCompactTranscript([]aiClientMessage{
		{Role: "assistant", ToolCalls: []aiClientToolCall{{Name: "records", Result: &long}}},
		{Role: "assistant", ToolCalls: []aiClientToolCall{{Name: "records", Result: &errText, IsError: true}}},
	})
	assert.Contains(t, got, "Error: boom")
	assert.Contains(t, got, "… (truncated)")
	assert.Less(t, len(got), len(long))
	assert.Equal(t, "", aiCompactTranscript([]aiClientMessage{{Role: "user", Text: "  "}}))
}

func TestAICompactCutRunes(t *testing.T) {
	assert.Equal(t, "short", aiCutTail("short", 10))
	assert.Equal(t, "abc", aiCompactTail("abc", 10))
	s := strings.Repeat("ż", 10) // 2 bytes per rune
	assert.True(t, utf8.ValidString(aiCutTail(s, 5)))
	assert.True(t, utf8.ValidString(aiCompactTail(s, 5)))
	assert.True(t, strings.HasSuffix(aiCutTail(s, 5), "… (truncated)"))
	assert.LessOrEqual(t, len(aiCompactTail(s, 5)), 6, "the tail starts on a rune boundary near the limit")
}

func TestHandleAICompact(t *testing.T) {
	provider := newFakeAIProvider(t, aiSSEStep("The user asked what failed; the records tool found 3 errors."))
	config := aiChatConfig(provider.instance("OpenAI"))
	config.UiPass = "secret"

	raw, _ := json.Marshal(aiCompactRequest{Instance: "OpenAI", Messages: []aiClientMessage{{Role: "user", Text: "what failed?"}}})
	rec := httptest.NewRecorder()
	handleAICompact(config)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/compact?password=secret", strings.NewReader(string(raw))))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp aiCompactResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, "The user asked what failed; the records tool found 3 errors.", resp.Summary)

	requests := provider.recorded()
	require.Len(t, requests, 1)
	require.Len(t, requests[0].Messages, 2)
	assert.Equal(t, "system", requests[0].Messages[0].Role)
	assert.Contains(t, requests[0].Messages[0].Content, "compact a conversation")
	assert.Contains(t, requests[0].Messages[1].Content, "User: what failed?")
	assert.Empty(t, requests[0].Tools, "the summarizer gets no tools")

	// errors: method, password, instance, empty conversation, invalid JSON
	rec = httptest.NewRecorder()
	handleAICompact(config)(rec, httptest.NewRequest(http.MethodGet, "/api/ai/compact?password=secret", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	handleAICompact(config)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/compact", strings.NewReader("{}")))
	assert.Equal(t, http.StatusForbidden, rec.Code)

	rec = httptest.NewRecorder()
	handleAICompact(config)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/compact?password=secret", strings.NewReader("not json")))
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	badInstance, _ := json.Marshal(aiCompactRequest{Instance: "nope", Messages: []aiClientMessage{{Role: "user", Text: "hi"}}})
	rec = httptest.NewRecorder()
	handleAICompact(config)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/compact?password=secret", strings.NewReader(string(badInstance))))
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	empty, _ := json.Marshal(aiCompactRequest{Instance: "OpenAI", Messages: []aiClientMessage{{Role: "user", Text: " "}}})
	rec = httptest.NewRecorder()
	handleAICompact(config)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/compact?password=secret", strings.NewReader(string(empty))))
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// no instances configured
	rec = httptest.NewRecorder()
	unconfigured := testAPIConfig()
	unconfigured.UiPass = "secret"
	handleAICompact(unconfigured)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/compact?password=secret", strings.NewReader(string(raw))))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)

	// a provider failure answers 502
	failing := newFakeAIProvider(t)
	failing.status = http.StatusInternalServerError
	rec = httptest.NewRecorder()
	handleAICompact(aiChatConfig(failing.instance("OpenAI")))(rec, httptest.NewRequest(http.MethodPost, "/api/ai/compact?password=secret", strings.NewReader(string(raw))))
	assert.Equal(t, http.StatusBadGateway, rec.Code)

	// an empty summary is refused
	blank := newFakeAIProvider(t, aiSSEStep("   "))
	rec = httptest.NewRecorder()
	handleAICompact(aiChatConfig(blank.instance("OpenAI")))(rec, httptest.NewRequest(http.MethodPost, "/api/ai/compact?password=secret", strings.NewReader(string(raw))))
	assert.Equal(t, http.StatusBadGateway, rec.Code)

	// the transcript keeps its newest bytes when it is too long for the summarizer
	provider2 := newFakeAIProvider(t, aiSSEStep("sum"))
	huge := strings.Repeat("a", aiCompactTailBytes+100)
	body, _ := json.Marshal(aiCompactRequest{Instance: "OpenAI", Messages: []aiClientMessage{{Role: "user", Text: huge}}})
	rec = httptest.NewRecorder()
	handleAICompact(aiChatConfig(provider2.instance("OpenAI")))(rec, httptest.NewRequest(http.MethodPost, "/api/ai/compact?password=secret", strings.NewReader(string(body))))
	require.Equal(t, http.StatusOK, rec.Code)
	reqs := provider2.recorded()
	require.Len(t, reqs, 1)
	assert.Contains(t, reqs[0].Messages[1].Content, "earlier part was omitted")
	assert.Less(t, len(reqs[0].Messages[1].Content), aiCompactTailBytes+100)
}
