package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func aiUsageTestConfig(t *testing.T) *Config {
	t.Helper()
	config := testAPIConfig()
	config.UiPass = "secret"
	config.AIDir = t.TempDir()
	return config
}

func TestAIUsageLedger(t *testing.T) {
	config := aiUsageTestConfig(t)
	inst := AIInstance{Name: "OpenAI", Model: "m", PriceIn: 2, PriceOut: 10}

	// no ledger yet
	assert.Equal(t, aiUsageDay{}, aiStoreFor(config).usageToday())

	// a completion priced by the instance's priceIn/priceOut (USD per 1M tokens)
	aiRecordUsage(config, inst, aiUsage{Input: 1_000_000, Output: 500_000, Cached: 200_000})
	day := aiStoreFor(config).usageToday()
	assert.Equal(t, 1_000_000, day.Input)
	assert.Equal(t, 500_000, day.Output)
	assert.Equal(t, 200_000, day.Cached)
	assert.Equal(t, 1, day.Calls)
	assert.InDelta(t, 7.0, day.Cost, 1e-9)
	require.Contains(t, day.Instances, "OpenAI")
	assert.Equal(t, 1_000_000, day.Instances["OpenAI"].Input)

	// an instance without prices counts tokens, no cost
	aiRecordUsage(config, AIInstance{Name: "Local", Model: "m"}, aiUsage{Input: 100, Output: 20})
	day = aiStoreFor(config).usageToday()
	assert.Equal(t, 2, day.Calls)
	assert.InDelta(t, 7.0, day.Cost, 1e-12)
	assert.Equal(t, 100, day.Instances["Local"].Input)
	assert.Zero(t, day.Instances["Local"].Cost)

	// the file is under AIDir
	raw, err := os.ReadFile(filepath.Join(config.AIDir, "usage.json"))
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"days"`)
	assert.Contains(t, string(raw), `"OpenAI"`)

	// a zero usage is not recorded
	aiRecordUsage(config, inst, aiUsage{})
	assert.Equal(t, 2, aiStoreFor(config).usageToday().Calls)

	// an empty AIDir keeps no ledger at all
	permissive := aiUsageTestConfig(t)
	permissive.AIDir = ""
	aiRecordUsage(permissive, inst, aiUsage{Input: 10})
	_, ok := aiUsageStore(permissive)
	assert.False(t, ok)
}

func TestAIUsagePrunesOldDays(t *testing.T) {
	config := aiUsageTestConfig(t)
	store := aiStoreFor(config)
	old := map[string]any{
		"days": map[string]any{
			"2000-01-01":   map[string]any{"input": 5, "calls": 1, "cost": 1.5},
			aiTodayKey():   map[string]any{"input": 7, "calls": 1, "cost": 0.5},
			"not-a-date":   map[string]any{"input": 1},
			"2001-02-03 4": map[string]any{"input": 1},
		},
	}
	raw, _ := json.Marshal(old)
	require.NoError(t, os.WriteFile(store.usagePath(), raw, 0o600))

	// today's existing tally is kept and the old days are pruned on the next write
	aiRecordUsage(config, AIInstance{Name: "OpenAI"}, aiUsage{Input: 3})
	day := store.usageToday()
	assert.Equal(t, 10, day.Input)
	assert.Equal(t, 2, day.Calls)
	assert.InDelta(t, 0.5, day.Cost, 1e-12)

	data, err := os.ReadFile(store.usagePath())
	require.NoError(t, err)
	var file aiUsageFile
	require.NoError(t, json.Unmarshal(data, &file))
	assert.Len(t, file.Days, 1)
	assert.NotContains(t, file.Days, "2000-01-01")

	// a corrupt file reads as an empty ledger
	require.NoError(t, os.WriteFile(store.usagePath(), []byte("{not json"), 0o600))
	assert.Equal(t, aiUsageDay{}, store.usageToday())
}

func TestAIBudgetSpendsAndStops(t *testing.T) {
	usageChunk := `{"choices":[],"usage":{"prompt_tokens":10000,"completion_tokens":0}}`
	step := strings.Replace(aiSSEStep("", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "meta", Arguments: `{}`}}),
		"data: [DONE]", "data: "+usageChunk+"\n\ndata: [DONE]", 1)
	provider := newFakeAIProvider(t, step, aiSSEStep("never reached"))
	f := newHandlersFixture(t)

	inst := provider.instance("OpenAI")
	inst.PriceIn = 1 // $1 per 1M tokens: the 10k-token step costs $0.01
	config := aiChatConfig(inst)
	config.AIDir = t.TempDir()
	config.AIBudget = 0.005

	events := chatEvents(t, config, f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "q"}},
	})

	// the usage event carries the completion's price
	var usage *aiEvent
	for i := range events {
		if events[i].T == aiEventUsage {
			usage = &events[i]
		}
	}
	require.NotNil(t, usage)
	assert.InDelta(t, 0.01, usage.Cost, 1e-9)

	// the next completion would exceed the budget: the turn stops with an error
	last := events[len(events)-1]
	assert.Equal(t, aiEventError, last.T)
	assert.Contains(t, last.Message, "daily budget")
	assert.Contains(t, last.Message, "$0.0050")

	// only the first model call happened
	assert.Len(t, provider.recorded(), 1)
	assert.Equal(t, 1, aiStoreFor(config).usageToday().Calls)

	// the compaction endpoint is refused as well while the budget is spent
	rec := compactTestRequest(t, config, []byte(`{"instance":"OpenAI","messages":[{"role":"user","text":"hi"}]}`))
	assert.Equal(t, http.StatusPaymentRequired, rec.Code)
	assert.Contains(t, rec.Body.String(), "daily budget")
}

func TestAIBudgetErrorAndConfigUsage(t *testing.T) {
	config := aiUsageTestConfig(t)
	require.NoError(t, aiBudgetError(config)) // no budget, no ledger

	config.AIBudget = 1
	require.NoError(t, aiBudgetError(config))
	aiRecordUsage(config, AIInstance{Name: "OpenAI", PriceIn: 2, PriceOut: 2}, aiUsage{Input: 500_000})
	assert.InDelta(t, 1.0, aiStoreFor(config).usageToday().Cost, 1e-9)
	err := aiBudgetError(config)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "daily budget")

	// a budget with no ledger directory does not trigger
	bare := &Config{AIBudget: 5}
	require.NoError(t, aiBudgetError(bare))
	assert.Equal(t, aiUsageInfo{Day: aiTodayKey(), Budget: 5}, aiUsageInfoFor(bare))

	// a ledger path that cannot be written only warns: the turn still runs
	blocked := aiUsageTestConfig(t)
	require.NoError(t, os.MkdirAll(filepath.Join(blocked.AIDir, "usage.json"), 0o700))
	aiRecordUsage(blocked, AIInstance{Name: "OpenAI", PriceIn: 1}, aiUsage{Input: 1000})
	assert.Equal(t, aiUsageDay{}, aiStoreFor(blocked).usageToday())

	// the config endpoint carries today's numbers and the budget
	config.AIInstances = []AIInstance{{Name: "OpenAI", Model: "m", PriceIn: 2, PriceOut: 2}}
	rec := httptest.NewRecorder()
	handleAIConfig(config)(rec, httptest.NewRequest(http.MethodGet, "/api/ai/config?password=secret", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var resp struct {
		Usage aiUsageInfo `json:"usage"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Equal(t, aiTodayKey(), resp.Usage.Day)
	assert.Equal(t, 500_000, resp.Usage.Input)
	assert.Equal(t, 1, resp.Usage.Calls)
	assert.InDelta(t, 1.0, resp.Usage.Cost, 1e-9)
	assert.InDelta(t, 1.0, resp.Usage.Budget, 1e-9)
}

func TestAIChatAttachedRecordsPrompt(t *testing.T) {
	prompt := aiSystemPrompt(aiUIContext{Records: []aiContextRecord{
		{Seq: 22451, Ts: 1700000000000, Source: "/var/log/app.log", Text: "level=error boom"},
		{Seq: 22452, Text: strings.Repeat("x", 4000)},
	}}, aiPermissionFull, nil, false)
	assert.Contains(t, prompt, "Records the user attached to this message")
	assert.Contains(t, prompt, "record #22451")
	assert.Contains(t, prompt, "/var/log/app.log")
	assert.Contains(t, prompt, "  level=error boom")
	assert.Contains(t, prompt, strings.Repeat("x", 100))
	assert.Contains(t, prompt, "…", "a long attached record is truncated")

	// at most aiContextMaxRecords are listed
	many := make([]aiContextRecord, 0, aiContextMaxRecords+2)
	for i := 0; i < aiContextMaxRecords+2; i++ {
		many = append(many, aiContextRecord{Seq: int64(i + 1), Text: "line"})
	}
	prompt = aiSystemPrompt(aiUIContext{Records: many}, aiPermissionRead, nil, false)
	assert.Contains(t, prompt, "and more attached records")
	assert.NotContains(t, prompt, "record #7")

	// a chat request passes the attached records into the provider's prompt
	provider := newFakeAIProvider(t, aiSSEStep("ok"))
	f := newHandlersFixture(t)
	config := aiChatConfig(provider.instance("OpenAI"))
	chatEvents(t, config, f.clients, aiChatTurnRequest{
		Instance: "OpenAI",
		Messages: []aiClientMessage{{Role: "user", Text: "why does this fail?"}},
		Context:  aiUIContext{Q: `level == "error"`, Records: []aiContextRecord{{Seq: 9, Source: "trader-out.log", Text: "boom happened"}}},
	})
	requests := provider.recorded()
	require.Len(t, requests, 1)
	system := requests[0].Messages[0].Content
	assert.Contains(t, system, "record #9")
	assert.Contains(t, system, "boom happened")
	assert.Contains(t, system, "trader-out.log")
}
