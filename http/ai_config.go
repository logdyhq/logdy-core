package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// AIInstance is one OpenAI-compatible endpoint the copilot may talk to.
//
// The instances come from the server's configuration (--ai-instances, env
// LOGDY_AI_INSTANCES), never from the browser: the key stays on the server and
// the UI only picks one by name. That is the whole contract the picker in the
// copilot header needs.
type AIInstance struct {
	// Name is what the picker shows. Optional: the model name is used.
	Name string `json:"name"`
	// BaseURL is the OpenAI-compatible root, e.g. https://api.openai.com/v1.
	// Optional: OpenAI's endpoint.
	BaseURL string `json:"baseURL"`
	// Model is the model name sent to the endpoint. Required.
	Model string `json:"model"`
	// APIKey is sent as Authorization: Bearer. Optional for local servers.
	APIKey string `json:"apiKey"`
	// ContextTokens is the model's context window, as the UI reports it. Optional:
	// DefaultAIContextTokens when the configuration does not name one.
	ContextTokens int `json:"contextTokens"`
	// PriceIn and PriceOut are the model's price in USD per million tokens
	// (prompt and completion). Optional: without them the usage ledger counts
	// tokens but no cost, and --ai-budget cannot price the day.
	PriceIn  float64 `json:"priceIn,omitempty"`
	PriceOut float64 `json:"priceOut,omitempty"`
}

// DefaultAIBaseURL is the OpenAI-compatible endpoint used when an instance
// does not name one.
const DefaultAIBaseURL = "https://api.openai.com/v1"

// DefaultAIContextTokens is the context window assumed for an instance that
// does not configure contextTokens. Only the indicator's denominator: the
// provider's own usage report is what says how full the window is.
const DefaultAIContextTokens = 128000

// ContextWindow is the instance's context window, or the default.
func (i AIInstance) ContextWindow() int {
	if i.ContextTokens > 0 {
		return i.ContextTokens
	}
	return DefaultAIContextTokens
}

// ParseAIInstances reads --ai-instances / LOGDY_AI_INSTANCES: a JSON array of
// {name, baseURL, model, apiKey}, or a single object for the one-instance
// case. A missing baseURL means OpenAI's endpoint; a missing name means the
// model's.
func ParseAIInstances(raw string) ([]AIInstance, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}

	list := []AIInstance{}
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		var one AIInstance
		if err2 := json.Unmarshal([]byte(raw), &one); err2 != nil {
			return nil, fmt.Errorf("must be a JSON array of {name, baseURL, model, apiKey}: %v", err)
		}
		list = []AIInstance{one}
	}

	out := make([]AIInstance, 0, len(list))
	seen := map[string]bool{}
	for i, inst := range list {
		inst.Name = strings.TrimSpace(inst.Name)
		inst.BaseURL = strings.TrimRight(strings.TrimSpace(inst.BaseURL), "/")
		inst.Model = strings.TrimSpace(inst.Model)
		inst.APIKey = strings.TrimSpace(inst.APIKey)
		if inst.BaseURL == "" {
			inst.BaseURL = DefaultAIBaseURL
		}
		if inst.Model == "" {
			return nil, fmt.Errorf("entry %d: model is required", i)
		}
		if inst.Name == "" {
			inst.Name = inst.Model
		}
		if seen[inst.Name] {
			return nil, fmt.Errorf("duplicate instance name %q", inst.Name)
		}
		seen[inst.Name] = true
		out = append(out, inst)
	}

	return out, nil
}

// aiInstanceByName looks an instance up by the name the picker published.
func (c *Config) aiInstanceByName(name string) (AIInstance, bool) {
	for _, inst := range c.AIInstances {
		if inst.Name == name {
			return inst, true
		}
	}
	return AIInstance{}, false
}

// aiInstanceInfo is the public half of an instance: what the picker may see.
// The key and the endpoint stay on the server.
type aiInstanceInfo struct {
	Name          string `json:"name"`
	Model         string `json:"model"`
	ContextTokens int    `json:"contextTokens"`
}

type aiConfigResponse struct {
	Instances []aiInstanceInfo `json:"instances"`
	// Usage is today's ledger and the daily budget (--ai-budget).
	Usage aiUsageInfo `json:"usage"`
}

// handleAIConfig answers the copilot picker:
//
//	GET api/ai/config?password=<ui password>
//
// Same credential as the rest of the UI endpoints; with no password configured
// it is the same-origin page only.
func handleAIConfig(config *Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			httpError("method not allowed", w, http.StatusMethodNotAllowed)
			return
		}
		if !uiPasswordAllowed(r, w, config.UiPass) {
			return
		}

		resp := aiConfigResponse{Instances: make([]aiInstanceInfo, 0, len(config.AIInstances))}
		for _, inst := range config.AIInstances {
			resp.Instances = append(resp.Instances, aiInstanceInfo{Name: inst.Name, Model: inst.Model, ContextTokens: inst.ContextWindow()})
		}
		resp.Usage = aiUsageInfoFor(config)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}
