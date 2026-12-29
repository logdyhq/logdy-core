package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseAIRedact(t *testing.T) {
	rules, err := ParseAIRedact("  ")
	require.NoError(t, err)
	assert.Nil(t, rules)

	rules, err = ParseAIRedact("email, bearer,keyvalue")
	require.NoError(t, err)
	require.Len(t, rules, 3)
	assert.Equal(t, "email", rules[0].Name)
	assert.Equal(t, "bearer", rules[1].Name)
	assert.Equal(t, "keyvalue", rules[2].Name)

	rules, err = ParseAIRedact(`["email",{"name":"token","pattern":"tok_[a-z0-9]{6}"}]`)
	require.NoError(t, err)
	require.Len(t, rules, 2)
	assert.Equal(t, "token", rules[1].Name)

	rules, err = ParseAIRedact(`[{"pattern":"secret-\\d+"}]`)
	require.NoError(t, err)
	assert.Equal(t, "custom", rules[0].Name)

	_, err = ParseAIRedact("email,unknown")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `unknown redaction preset "unknown"`)
	assert.Contains(t, err.Error(), "email")

	_, err = ParseAIRedact(`[{"name":"bad","pattern":"(("}]`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad")

	_, err = ParseAIRedact(`[{"name":"none","pattern":""}]`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pattern is required")

	_, err = ParseAIRedact(`[("` + "not json" + `]`)
	require.Error(t, err)

	_, err = ParseAIRedact(`[1,2]`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "preset name or")

	_, err = ParseAIRedact(`["email","nope"]`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `unknown redaction preset "nope"`)
}

func TestAIRedactTextPresets(t *testing.T) {
	rules, err := ParseAIRedact("email,bearer,basic,jwt,aws,keyvalue,privatekey")
	require.NoError(t, err)

	cases := map[string]struct{ in, want string }{
		"email": {"mail me at john.doe@example.com now", "mail me at [REDACTED:email] now"},
		"bearer": {
			"Authorization: Bearer abcdefgh12345678",
			"Authorization: [REDACTED:bearer]",
		},
		"basic": {
			"Authorization: Basic dXNlcjpwYXNz",
			"Authorization: [REDACTED:basic]",
		},
		"jwt": {
			"token eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijklmnop",
			"token [REDACTED:jwt]",
		},
		"aws": {
			"key AKIAIOSFODNN7EXAMPLE here",
			"key [REDACTED:aws] here",
		},
		"keyvalue": {
			`password=hunter2 user`,
			`[REDACTED:keyvalue] user`,
		},
		"keyvalue-quoted": {
			`{"token": "abc12345"}`,
			`{"[REDACTED:keyvalue]}`,
		},
		"privatekey": {
			"-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----",
			"[REDACTED:privatekey]",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := aiRedactText(rules, tc.in)
			assert.Equal(t, tc.want, got)
		})
	}

	// ordinary text is left alone
	plain := "level=error host trader-out.log path /var/log/app.log 12:00:01"
	assert.Equal(t, plain, aiRedactText(rules, plain))

	// custom rules, in order, with a literal placeholder (no $1 expansion)
	custom, err := ParseAIRedact(`[{"name":"tok$1","pattern":"tok_[a-z]+"}]`)
	require.NoError(t, err)
	assert.Equal(t, "x [REDACTED:tok$1] y", aiRedactText(custom, "x tok_abc y"))
}

func TestAIRedactProviderMessages(t *testing.T) {
	rules, err := ParseAIRedact("email,keyvalue")
	require.NoError(t, err)
	reasoning := "I saw ops@example.com in the log"
	msgs := []aiProviderMessage{
		{Role: "system", Content: "context: contact ops@example.com"},
		{Role: "user", Content: "look at password=hunter2"},
		{Role: "assistant", Content: "the line says support@example.com", ReasoningContent: &reasoning, ToolCalls: []aiProviderToolCall{
			{ID: "c1", Type: "function", Function: aiProviderFunction{Name: "records", Arguments: `{"q":"email == \"ops@example.com\""}`}},
		}},
		{Role: "tool", ToolCallID: "c1", Content: `{"records":[{"content":"password=hunter2 ops@example.com"}]}`},
	}
	aiRedactProviderMessages(rules, msgs)

	assert.Equal(t, "context: contact [REDACTED:email]", msgs[0].Content)
	assert.Equal(t, "look at [REDACTED:keyvalue]", msgs[1].Content)
	assert.Equal(t, "the line says [REDACTED:email]", msgs[2].Content)
	require.NotNil(t, msgs[2].ReasoningContent)
	assert.Equal(t, "I saw [REDACTED:email] in the log", *msgs[2].ReasoningContent)
	assert.Equal(t, `{"q":"email == \"[REDACTED:email]\""}`, msgs[2].ToolCalls[0].Function.Arguments)
	assert.Equal(t, `{"records":[{"content":"[REDACTED:keyvalue] [REDACTED:email]"}]}`, msgs[3].Content)
}

// The provider never sees a secret from a tool result or an attached record,
// while the tool event the user's own UI receives still carries the raw log.
func TestAIChatRedactsBeforeTheProvider(t *testing.T) {
	provider := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "records", Arguments: `{"limit":5}`}}),
		aiSSEStep("Done."),
	)
	f := newHandlersFixture(t)
	f.ingest(`{"level":"error","message":"failed login password=hunter2 for ops@example.com"}`)

	config := aiChatConfig(provider.instance("OpenAI"))
	config.AIRedact, _ = ParseAIRedact("email,keyvalue")

	events := chatEvents(t, config, f.clients, aiChatTurnRequest{
		Instance:   "OpenAI",
		Messages:   []aiClientMessage{{Role: "user", Text: "what failed? mail support@example.com"}},
		Context:    aiUIContext{Records: []aiContextRecord{{Seq: 5, Text: "record text: contact ops@example.com"}}},
		Permission: aiPermissionFull,
	})

	requests := provider.recorded()
	require.Len(t, requests, 2)
	// the first call already has the attached record redacted in the prompt
	first := requests[0].Messages[0].Content
	assert.Contains(t, first, "[REDACTED:email]")
	assert.NotContains(t, first, "ops@example.com")
	assert.NotContains(t, first, "support@example.com")
	// the tool result the model reads is redacted
	var toolContent string
	for _, msg := range requests[1].Messages {
		if msg.Role == "tool" {
			toolContent = msg.Content
			break
		}
	}
	require.NotEmpty(t, toolContent)
	assert.Contains(t, toolContent, "[REDACTED:email]")
	assert.Contains(t, toolContent, "[REDACTED:keyvalue]")
	assert.NotContains(t, toolContent, "hunter2")
	assert.NotContains(t, toolContent, "ops@example.com")
	// the user's own transcript still has the raw record text in the event
	var rawResult string
	for _, ev := range events {
		if ev.T == aiEventTool && ev.Name == "records" && ev.Status != "running" {
			rawResult = ev.Result
		}
	}
	assert.Contains(t, rawResult, "hunter2", "the UI's tool event keeps the raw log")
}

func TestAICompactRedactsTheTranscript(t *testing.T) {
	provider := newFakeAIProvider(t, aiSSEStep("summary"))
	config := aiChatConfig(provider.instance("OpenAI"))
	config.AIRedact, _ = ParseAIRedact("email")

	raw, _ := aiCompactRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "why does ops@example.com fail?"}},
	}.marshal()
	rec := compactTestRequest(t, config, raw)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	requests := provider.recorded()
	require.Len(t, requests, 1)
	body := requests[0].Messages[1].Content
	assert.Contains(t, body, "[REDACTED:email]")
	assert.NotContains(t, strings.ToLower(body), "ops@example.com")
}

// helpers used by the redaction tests

func (r aiCompactRequest) marshal() ([]byte, error) { return json.Marshal(r) }

func compactTestRequest(t *testing.T, config *Config, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handleAICompact(config)(rec, httptest.NewRequest(http.MethodPost, "/api/ai/compact", strings.NewReader(string(body))))
	return rec
}
