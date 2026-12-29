package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func aiStoreTestConfig(t *testing.T) *Config {
	t.Helper()
	config := testAPIConfig()
	config.UiPass = "secret"
	config.AIDir = t.TempDir()
	config.AIMemory = true
	config.AISessions = true
	return config
}

func TestAIMemoryParseAndCheck(t *testing.T) {
	assert.Equal(t, []string{"one", "two", "three", "plain"}, aiMemoryParse("- one\n* two\n\n• three\nplain\n-"))
	assert.Equal(t, []string{}, aiMemoryParse("  \n "))
	assert.Equal(t, "- one\n- two", aiMemoryText([]string{"one", "two"}))
	assert.Equal(t, "", aiMemoryText(nil))

	require.NoError(t, aiMemoryCheck([]string{"a"}))
	many := make([]string, aiMemoryMaxPoints)
	for i := range many {
		many[i] = "point"
	}
	require.NoError(t, aiMemoryCheck(many))
	require.Error(t, aiMemoryCheck(append(many, "one more")))
	assert.Contains(t, aiMemoryCheck(append(many, "one more")).Error(), "max 20")

	huge := strings.Repeat("x", aiMemoryMaxBytes+1)
	require.Error(t, aiMemoryCheck([]string{huge}))
	require.Error(t, aiMemoryCheck([]string{" "}))
}

func TestAIMemoryStoreApply(t *testing.T) {
	config := aiStoreTestConfig(t)
	store := aiStoreFor(config)

	assert.Equal(t, []string{}, store.readMemory().Points)

	m, err := store.applyMemory("replace", "- first\n- second")
	require.NoError(t, err)
	assert.Equal(t, []string{"first", "second"}, m.Points)
	assert.NotZero(t, m.UpdatedAt)

	m, err = store.applyMemory("append", "- third")
	require.NoError(t, err)
	assert.Equal(t, []string{"first", "second", "third"}, m.Points)

	// the file is what a fresh store reads
	assert.Equal(t, m.Points, aiStore{dir: config.AIDir}.readMemory().Points)

	_, err = store.applyMemory("squash", "- x")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mode")

	// the budget holds on append and replace
	many := make([]string, aiMemoryMaxPoints)
	for i := range many {
		many[i] = "p"
	}
	_, err = store.applyMemory("replace", "- "+strings.Join(many, "\n- "))
	require.NoError(t, err)
	_, err = store.applyMemory("append", "- overflow")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max 20")
	assert.Len(t, store.readMemory().Points, aiMemoryMaxPoints)
}

func TestAISessionStore(t *testing.T) {
	config := aiStoreTestConfig(t)
	store := aiStoreFor(config)

	require.Equal(t, 0, len(mustList(t, store)))
	session := aiSession{ID: "s1", Title: "first", Messages: []json.RawMessage{json.RawMessage(`{"role":"user"}`)}, CreatedAt: 1, UpdatedAt: 5}
	require.NoError(t, store.writeSession(session))

	sessions := mustList(t, store)
	require.Len(t, sessions, 1)
	assert.Equal(t, "s1", sessions[0].ID)
	assert.Equal(t, "first", sessions[0].Title)
	assert.Len(t, sessions[0].Messages, 1)

	got, found, err := store.readSession("s1")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "first", got.Title)

	_, found, err = store.readSession("missing")
	require.NoError(t, err)
	assert.False(t, found)

	// invalid ids and invalid conversations are refused
	require.Error(t, store.writeSession(aiSession{ID: "../escape"}))
	_, _, err = store.readSession("../escape")
	require.Error(t, err)
	require.Error(t, store.writeSession(aiSession{ID: "s2", Messages: make([]json.RawMessage, aiMaxSessionMessages+1)}))

	deleted, err := store.deleteSession("s1")
	require.NoError(t, err)
	assert.True(t, deleted)
	deleted, err = store.deleteSession("s1")
	require.NoError(t, err)
	assert.False(t, deleted)

	// the session cap holds
	for i := 0; i < aiMaxSessions; i++ {
		require.NoError(t, store.writeSession(aiSession{ID: sessionID(i)}))
	}
	err = store.writeSession(aiSession{ID: "one-too-many"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max 30")
}

func sessionID(i int) string {
	return "s" + string(rune('a'+i%26)) + string(rune('0'+i/26))
}

func mustList(t *testing.T, store aiStore) []aiSession {
	t.Helper()
	sessions, err := store.listSessions()
	require.NoError(t, err)
	return sessions
}

func TestHandleAISessions(t *testing.T) {
	config := aiStoreTestConfig(t)
	handler := handleAISessions(config)

	// empty list
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/api/ai/sessions?password=secret", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var list aiSessionsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	assert.True(t, list.Enabled)
	assert.Empty(t, list.Sessions)

	// store one
	body := `{"id":"s1","title":"chat","messages":[{"role":"user","parts":[{"t":"text","text":"hi"}]}],"createdAt":1,"updatedAt":2}`
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPut, "/api/ai/sessions/s1?password=secret", strings.NewReader(body)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/api/ai/sessions?password=secret", nil))
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Sessions, 1)
	assert.Equal(t, "chat", list.Sessions[0].Title)
	assert.Len(t, list.Sessions[0].Messages, 1)

	// auth and method checks
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/api/ai/sessions", nil))
	assert.Equal(t, http.StatusForbidden, rec.Code)

	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/api/ai/sessions?password=secret", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPut, "/api/ai/sessions/s2?password=secret", strings.NewReader("not json")))
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPut, "/api/ai/sessions/bad%2Fid?password=secret", strings.NewReader(body)))
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// delete
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodDelete, "/api/ai/sessions/s1?password=secret", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/api/ai/sessions?password=secret", nil))
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	assert.Empty(t, list.Sessions)

	// disabled: the list says so and writes are refused
	config.AISessions = false
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/api/ai/sessions?password=secret", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	assert.False(t, list.Enabled)
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPut, "/api/ai/sessions/s1?password=secret", strings.NewReader(body)))
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodDelete, "/api/ai/sessions/s1?password=secret", nil))
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestHandleAIMemory(t *testing.T) {
	config := aiStoreTestConfig(t)
	handler := handleAIMemory(config)

	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/api/ai/memory?password=secret", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var view aiMemoryResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
	assert.True(t, view.Enabled)
	assert.Empty(t, view.Points)
	assert.Equal(t, aiMemoryMaxPoints, view.MaxPoints)
	assert.Equal(t, aiMemoryMaxBytes, view.MaxBytes)

	// replace then append, through the endpoint
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/api/ai/memory?password=secret", strings.NewReader(`{"mode":"replace","content":"- prefers desc\n- host trader"}`)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
	assert.Equal(t, []string{"prefers desc", "host trader"}, view.Points)
	assert.Equal(t, "- prefers desc\n- host trader", view.Text)

	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/api/ai/memory?password=secret", strings.NewReader(`{"mode":"append","content":"- third"}`)))
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
	assert.Len(t, view.Points, 3)

	// errors: auth, method, bad json, bad mode, over budget
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/api/ai/memory", nil))
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPut, "/api/ai/memory?password=secret", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/api/ai/memory?password=secret", strings.NewReader("nope")))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/api/ai/memory?password=secret", strings.NewReader(`{"mode":"boil","content":"x"}`)))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	tooMany := make([]string, aiMemoryMaxPoints+1)
	for i := range tooMany {
		tooMany[i] = "p"
	}
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/api/ai/memory?password=secret", strings.NewReader(`{"mode":"replace","content":"- `+strings.Join(tooMany, "\n- ")+`"}`)))
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// delete clears
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodDelete, "/api/ai/memory?password=secret", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
	assert.Empty(t, view.Points)

	// disabled: GET says so, writes are refused
	config.AIMemory = false
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/api/ai/memory?password=secret", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
	assert.False(t, view.Enabled)
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/api/ai/memory?password=secret", strings.NewReader(`{"mode":"replace","content":"- x"}`)))
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodDelete, "/api/ai/memory?password=secret", nil))
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestAIChatMemoryToolAndPrompt(t *testing.T) {
	provider := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "memory_update", Arguments: `{"mode":"replace","content":"- prefers desc order\n- host is trader"}`}}),
		aiSSEStep("Saved."),
		aiSSEStep("Second turn."),
	)
	f := newHandlersFixture(t)
	config := aiChatConfig(provider.instance("OpenAI"))
	config.AIDir = t.TempDir()
	config.AIMemory = true
	config.AISessions = true

	events := chatEvents(t, config, f.clients, aiChatTurnRequest{Instance: "OpenAI", Messages: []aiClientMessage{{Role: "user", Text: "remember: I prefer newest first"}}})
	var memoryEvent *aiEvent
	var toolEvent *aiEvent
	for i := range events {
		if events[i].T == aiEventMemory {
			memoryEvent = &events[i]
		}
		if events[i].T == aiEventTool && events[i].Name == aiMemoryToolName {
			toolEvent = &events[i]
		}
	}
	require.NotNil(t, memoryEvent)
	assert.Equal(t, []string{"prefers desc order", "host is trader"}, memoryEvent.Points)
	require.NotNil(t, toolEvent)
	assert.Equal(t, "ok", toolEvent.Status)
	assert.Contains(t, toolEvent.Summary, "2 points")
	assert.Contains(t, toolEvent.Result, `"ok":true`)

	// the stored memory and the instructions are in the next turn's prompt
	events = chatEvents(t, config, f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{
			{Role: "user", Text: "what do I prefer?"},
			{Role: "assistant", Text: "Saved."},
		},
	})
	assert.Equal(t, aiEventText, events[0].T)

	requests := provider.recorded()
	require.GreaterOrEqual(t, len(requests), 2)
	prompt := requests[len(requests)-1].Messages[0].Content
	assert.Contains(t, prompt, "Memory (shared notes kept across conversations")
	assert.Contains(t, prompt, "- prefers desc order")
	assert.Contains(t, prompt, "- host is trader")
	assert.Contains(t, prompt, aiMemoryToolName)
	// the tool is offered to the model
	names := make([]string, 0, len(requests[0].Tools))
	for _, tool := range requests[0].Tools {
		names = append(names, tool.Function.Name)
	}
	assert.Contains(t, names, aiMemoryToolName)

	// disabled: no prompt section and no tool
	provider2 := newFakeAIProvider(t, aiSSEStep("hi"))
	disabled := aiChatConfig(provider2.instance("OpenAI"))
	disabled.AIDir = t.TempDir()
	disabled.AIMemory = false
	chatEvents(t, disabled, f.clients, aiChatTurnRequest{Instance: "OpenAI", Messages: []aiClientMessage{{Role: "user", Text: "hi"}}})
	reqs := provider2.recorded()
	require.NotEmpty(t, reqs)
	assert.NotContains(t, reqs[0].Messages[0].Content, "Memory (shared notes")
	for _, tool := range reqs[0].Tools {
		assert.NotEqual(t, aiMemoryToolName, tool.Function.Name)
	}
}

func TestAIChatMemoryToolErrors(t *testing.T) {
	provider := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "memory_update", Arguments: `{"mode":"append","content":"- ok"}`}}),
		aiSSEStep("", aiProviderToolCall{ID: "c2", Function: aiProviderFunction{Name: "memory_update", Arguments: `{"mode":"boil","content":"- x"}`}}),
		aiSSEStep("", aiProviderToolCall{ID: "c3", Function: aiProviderFunction{Name: "memory_update", Arguments: `not json`}}),
		aiSSEStep("done"),
	)
	f := newHandlersFixture(t)
	config := aiChatConfig(provider.instance("OpenAI"))
	config.AIDir = t.TempDir()
	config.AIMemory = true

	events := chatEvents(t, config, f.clients, aiChatTurnRequest{Instance: "OpenAI", Messages: []aiClientMessage{{Role: "user", Text: "notes"}}})
	var results []string
	for _, ev := range events {
		if ev.T == aiEventTool && ev.Name == aiMemoryToolName && ev.Status != "running" {
			results = append(results, ev.Result)
		}
	}
	require.Len(t, results, 3)
	assert.Contains(t, results[0], `"ok":true`)
	assert.Contains(t, results[1], "mode must be")
	assert.Contains(t, results[2], "not valid JSON")
	assert.Equal(t, []string{"ok"}, aiStoreFor(config).readMemory().Points, "only the valid update landed")

	// memory disabled: the tool refuses
	provider2 := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "memory_update", Arguments: `{"mode":"replace","content":"- x"}`}}),
		aiSSEStep("done"),
	)
	config = aiChatConfig(provider2.instance("OpenAI"))
	config.AIDir = t.TempDir()
	config.AIMemory = false
	events = chatEvents(t, config, f.clients, aiChatTurnRequest{Instance: "OpenAI", Messages: []aiClientMessage{{Role: "user", Text: "notes"}}})
	var disabled string
	for _, ev := range events {
		if ev.T == aiEventTool && ev.Name == aiMemoryToolName {
			disabled = ev.Result
		}
	}
	assert.Contains(t, disabled, "disabled")
}

func TestAIStoreEdgeCases(t *testing.T) {
	config := aiStoreTestConfig(t)
	store := aiStoreFor(config)

	// the default directory when --ai-dir is not set
	assert.Equal(t, "logdy-ai", aiStoreFor(&Config{}).dir)
	assert.Equal(t, 0, len(mustList(t, store)), "a missing sessions dir is an empty list")

	// junk in the sessions directory is skipped, not fatal
	require.NoError(t, os.MkdirAll(store.sessionsDir(), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(store.sessionsDir(), "notes.txt"), []byte("x"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(store.sessionsDir(), "broken.json"), []byte("{not json"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(store.sessionsDir(), "subdir"), 0o700))
	require.NoError(t, store.writeSession(aiSession{ID: "good", Title: "ok"}))
	sessions := mustList(t, store)
	require.Len(t, sessions, 1)
	assert.Equal(t, "good", sessions[0].ID)

	// a corrupt session file is an error when read directly
	_, _, err := store.readSession("broken")
	require.Error(t, err)

	// a corrupt memory file reads as an empty list
	require.NoError(t, os.WriteFile(store.memoryFile(), []byte("{nope"), 0o600))
	assert.Equal(t, []string{}, store.readMemory().Points)

	// a memory file that cannot be written (the path is a directory) fails
	blocked := aiStore{dir: t.TempDir()}
	require.NoError(t, os.Mkdir(blocked.memoryFile(), 0o700))
	_, err = blocked.writeMemory([]string{"x"})
	require.Error(t, err)

	// the store's directory that is actually a file fails everything
	fileDir := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, os.WriteFile(fileDir, []byte("x"), 0o600))
	_, err = aiStore{dir: fileDir}.writeMemory([]string{"x"})
	require.Error(t, err)
}

func TestHandleAISessionsErrors(t *testing.T) {
	config := aiStoreTestConfig(t)
	handler := handleAISessions(config)

	// a method the item endpoint does not take
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPatch, "/api/ai/sessions/s1?password=secret", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	// an oversized conversation is refused before it is parsed
	huge := `{"id":"s1","messages":[` + strings.Repeat(`{"x":1},`, aiMaxSessionMessages-1) + `{"x":1}],"title":"big"}`
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPut, "/api/ai/sessions/s1?password=secret", strings.NewReader(huge)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	tooMany := `{"id":"s1","messages":[` + strings.Repeat(`{"x":1},`, aiMaxSessionMessages) + `{"x":1}],"title":"big"}`
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPut, "/api/ai/sessions/s1?password=secret", strings.NewReader(tooMany)))
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// a sessions directory that is a file makes the listing fail loudly
	broken := aiStoreTestConfig(t)
	require.NoError(t, os.WriteFile(filepath.Join(broken.AIDir, "sessions"), []byte("x"), 0o600))
	rec = httptest.NewRecorder()
	handleAISessions(broken)(rec, httptest.NewRequest(http.MethodGet, "/api/ai/sessions?password=secret", nil))
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestHandleAIMemoryOversized(t *testing.T) {
	config := aiStoreTestConfig(t)
	rec := httptest.NewRecorder()
	body := `{"mode":"replace","content":"` + strings.Repeat("x", aiMemoryMaxBytes*2+8192) + `"}`
	handleAIMemory(config)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/memory?password=secret", strings.NewReader(body)))
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
}

func TestAIChatMemoryToolDefaultsAndNilConfig(t *testing.T) {
	provider := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "memory_update", Arguments: `{"content":"- solo"}`}}),
		aiSSEStep("done"),
	)
	f := newHandlersFixture(t)
	config := aiChatConfig(provider.instance("OpenAI"))
	config.AIDir = t.TempDir()
	config.AIMemory = true
	chatEvents(t, config, f.clients, aiChatTurnRequest{Instance: "OpenAI", Messages: []aiClientMessage{{Role: "user", Text: "note"}}})
	assert.Equal(t, []string{"solo"}, aiStoreFor(config).readMemory().Points, "a missing mode replaces by default")

	// a copilot with no config has memory off and says so
	copilot := &aiCopilot{send: func(aiEvent) bool { return true }}
	content, proceed := copilot.resolveMemoryCall(aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: aiMemoryToolName, Arguments: `{"mode":"replace","content":"- x"}`}}, map[string]any{}, `{"mode":"replace","content":"- x"}`, true)
	assert.Contains(t, content, "disabled")
	assert.True(t, proceed)
}

func TestAISessionsEndpointEdgeCases(t *testing.T) {
	config := aiStoreTestConfig(t)
	handler := handleAISessions(config)

	// an empty title becomes "New chat"
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPut, "/api/ai/sessions/s-notitle?password=secret", strings.NewReader(`{"messages":[]}`)))
	require.Equal(t, http.StatusOK, rec.Code)
	got, found, err := aiStoreFor(config).readSession("s-notitle")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "New chat", got.Title)

	// DELETE of an invalid id is a 400
	rec = httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodDelete, "/api/ai/sessions/bad%2Fid?password=secret", nil))
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// an oversized conversation is refused with 413 before parsing
	rec = httptest.NewRecorder()
	big := strings.Repeat("x", aiMaxSessionBytes+128<<10)
	handler(rec, httptest.NewRequest(http.MethodPut, "/api/ai/sessions/s-huge?password=secret", strings.NewReader(big)))
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
}

func TestAIMemoryEndpointEdgeCases(t *testing.T) {
	config := aiStoreTestConfig(t)
	handler := handleAIMemory(config)

	// a POST with no mode replaces by default
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/api/ai/memory?password=secret", strings.NewReader(`{"content":"- default mode"}`)))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var view aiMemoryResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
	assert.Equal(t, []string{"default mode"}, view.Points)

	// a DELETE that cannot write answers 500
	blocked := aiStoreTestConfig(t)
	require.NoError(t, os.MkdirAll(blocked.AIDir, 0o700))
	require.NoError(t, os.Mkdir(filepath.Join(blocked.AIDir, "memory.json"), 0o700))
	rec = httptest.NewRecorder()
	handleAIMemory(blocked)(rec, httptest.NewRequest(http.MethodDelete, "/api/ai/memory?password=secret", nil))
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestAIStoreSortingAndDefaults(t *testing.T) {
	config := aiStoreTestConfig(t)
	store := aiStoreFor(config)
	require.NoError(t, store.writeSession(aiSession{ID: "b", UpdatedAt: 10, Archived: true}))
	require.NoError(t, store.writeSession(aiSession{ID: "a", UpdatedAt: 10}))
	require.NoError(t, store.writeSession(aiSession{ID: "c", UpdatedAt: 20}))
	sessions := mustList(t, store)
	require.Len(t, sessions, 3)
	assert.Equal(t, "c", sessions[0].ID, "newest first")
	assert.Equal(t, "a", sessions[1].ID, "ties sort by id")
	assert.Equal(t, "b", sessions[2].ID)
	assert.True(t, sessions[2].Archived)

	// a session file without an id takes the file's name
	require.NoError(t, os.WriteFile(filepath.Join(store.sessionsDir(), "nameless.json"), []byte(`{"title":"x"}`), 0o600))
	sessions = mustList(t, store)
	require.Len(t, sessions, 4)
	found := false
	for _, session := range sessions {
		if session.ID == "nameless" {
			found = true
		}
	}
	assert.True(t, found)
}

type aiErrReader struct{}

func (aiErrReader) Read([]byte) (int, error) { return 0, errors.New("body broke") }

func TestAIStoreFailureBranches(t *testing.T) {
	config := aiStoreTestConfig(t)
	store := aiStoreFor(config)

	// a message that cannot be marshalled (invalid raw JSON) fails validation
	require.Error(t, store.writeSession(aiSession{ID: "bad-raw", Messages: []json.RawMessage{[]byte("{broken")}}))
	require.NoError(t, store.writeSession(aiSession{ID: "fine"}))
	// an oversized conversation fails validation
	huge := json.RawMessage(`"` + strings.Repeat("x", aiMaxSessionBytes+1) + `"`)
	err := store.writeSession(aiSession{ID: "huge", Messages: []json.RawMessage{huge}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max")

	// a session file without an id or messages gets both defaults on read
	require.NoError(t, os.WriteFile(filepath.Join(store.sessionsDir(), "plain.json"), []byte(`{"title":"x"}`), 0o600))
	got, found, err := store.readSession("plain")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "plain", got.ID)
	assert.NotNil(t, got.Messages)

	// a session path that is a directory is a read error, not a missing session
	require.NoError(t, os.Mkdir(filepath.Join(store.sessionsDir(), "folder.json"), 0o700))
	_, _, err = store.readSession("folder")
	require.Error(t, err)

	// a delete that cannot remove the path reports the error
	require.NoError(t, os.MkdirAll(filepath.Join(store.sessionsDir(), "locked.json", "child"), 0o700))
	_, err = store.deleteSession("locked")
	require.Error(t, err)

	// a memory file with null points reads as an empty list, and a nil write clears it
	require.NoError(t, os.WriteFile(store.memoryFile(), []byte(`{"points":null}`), 0o600))
	assert.Equal(t, []string{}, store.readMemory().Points)
	m, err := store.writeMemory(nil)
	require.NoError(t, err)
	assert.Equal(t, []string{}, m.Points)

	// a body that cannot be read is a 400 on both endpoints
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/ai/memory?password=secret", nil)
	req.Body = io.NopCloser(aiErrReader{})
	handleAIMemory(config)(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/ai/sessions/s1?password=secret", nil)
	req.Body = io.NopCloser(aiErrReader{})
	handleAISessions(config)(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}
