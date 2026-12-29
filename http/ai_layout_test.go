package http

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The copilot has to know the layout document it saves: the facet flag is
// "faceted" on the column (there is no "facets" flag and no settings.facets —
// the loader ignores both).
func TestAIPromptTeachesTheLayoutSchema(t *testing.T) {
	prompt := aiSystemPrompt(aiUIContext{}, aiPermissionFull, nil, false)
	assert.Contains(t, prompt, "Layout (logdy.config.json")
	assert.Contains(t, prompt, `"faceted": true`)
	assert.Contains(t, prompt, `There is no "facets" flag on a column and no settings.facets`)
	assert.Contains(t, prompt, "handlerTsCode")
	assert.Contains(t, prompt, "parser.tsCode")
	assert.Contains(t, prompt, "facetedColumns")
}

func TestAILayoutSaveNotes(t *testing.T) {
	body := []byte(`{"location":"logdy.config.json"}`)

	// a misnamed facet flag: the loader would ignore it, so the model is told
	layout := `{"columns":[{"name":"level","facets":true},{"name":"msg","faceted":true,"from":"msg","type":"string"}],"settings":{"facets":["level"]}}`
	noted, ok := aiLayoutSaveNotes(map[string]any{"layout": layout}, body)
	require.True(t, ok)
	var out map[string]any
	require.NoError(t, json.Unmarshal(noted, &out))
	assert.Equal(t, "logdy.config.json", out["location"], "the handler's own result is kept")
	assert.Equal(t, []any{"msg"}, out["facetedColumns"], "only the column with the real flag becomes a facet")
	warnings, _ := out["warnings"].([]any)
	require.Len(t, warnings, 2)
	joined, _ := json.Marshal(warnings)
	assert.Contains(t, string(joined), `column \"level\": \"facets\" is ignored`)
	assert.Contains(t, string(joined), "settings.facets is ignored")

	// the right shape: no warnings, the facets are listed
	noted, ok = aiLayoutSaveNotes(map[string]any{"layout": `{"columns":[{"name":"level","faceted":true},{"name":"msg","faceted":true}]}`}, body)
	require.True(t, ok)
	out = nil
	require.NoError(t, json.Unmarshal(noted, &out))
	assert.Equal(t, []any{"level", "msg"}, out["facetedColumns"])
	assert.NotContains(t, out, "warnings")

	// a "facet" (singular) column key is reported too, as is an unknown top-level key
	noted, ok = aiLayoutSaveNotes(map[string]any{"layout": `{"columns":[{"name":"x","facet":true}],"facets":["x"]}`}, body)
	require.True(t, ok)
	out = nil
	require.NoError(t, json.Unmarshal(noted, &out))
	joined, _ = json.Marshal(out["warnings"])
	assert.Contains(t, string(joined), `column \"x\": \"facet\" is ignored`)
	assert.Contains(t, string(joined), `unknown top-level key \"facets\" is ignored`)

	// nothing to say: the body reaches the model unchanged
	_, ok = aiLayoutSaveNotes(map[string]any{"layout": `{"columns":[{"name":"raw"}],"settings":{"middlewares":[]}}`}, body)
	assert.False(t, ok)

	// not a layout, or no layout at all
	_, ok = aiLayoutSaveNotes(map[string]any{"layout": `not json`}, body)
	assert.False(t, ok)
	_, ok = aiLayoutSaveNotes(map[string]any{}, body)
	assert.False(t, ok)
}

// A config_save whose layout used the misnamed flag still saves (the loader
// ignores unknown keys), so the tool result has to say what it ignored and
// which columns became facets — the model gets that in the next request.
func TestAIChatConfigSaveReportsIgnoredKeys(t *testing.T) {
	previous, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(t.TempDir()))
	t.Cleanup(func() { _ = os.Chdir(previous) })

	layout := `{"name":"service","columns":[{"name":"level","facets":true,"handlerTsCode":"(line: Message): CellHandler => ({text: JSON.parse(line.content).level})"},{"name":"msg","faceted":true,"from":"msg","type":"string"}],"settings":{"facets":["level"],"middlewares":[]}}`
	args, err := json.Marshal(map[string]any{"layout": layout})
	require.NoError(t, err)
	provider := newFakeAIProvider(t,
		aiSSEStep("", aiProviderToolCall{ID: "c1", Function: aiProviderFunction{Name: "config_save", Arguments: string(args)}}),
		aiSSEStep("Saved."),
	)
	f := newHandlersFixture(t)
	events := chatEvents(t, aiChatConfig(provider.instance("OpenAI")), f.clients, aiChatTurnRequest{
		Instance:  "OpenAI",
		Messages:  []aiClientMessage{{Role: "user", Text: "add facet columns"}},
		Approvals: map[string]bool{"c1": true},
	})

	var result string
	for _, ev := range events {
		if ev.T == aiEventTool && ev.Name == "config_save" && ev.Status == "ok" {
			result = ev.Result
		}
	}
	require.NotEmpty(t, result)
	assert.Contains(t, result, `"facetedColumns":["msg"]`)
	assert.Contains(t, result, `\"facets\" is ignored`)
	assert.Contains(t, result, "settings.facets is ignored")

	// the file really was written, and the next provider request carries the
	// annotated tool result so the model can fix the flag
	written, err := os.ReadFile(LOGDY_CONFIG_ENV_FILE)
	require.NoError(t, err)
	assert.Equal(t, layout, string(written))
	requests := provider.recorded()
	require.Len(t, requests, 2)
	var toolContent string
	for _, msg := range requests[1].Messages {
		if msg.Role == "tool" {
			toolContent = msg.Content
		}
	}
	assert.Contains(t, toolContent, "settings.facets is ignored")
}
