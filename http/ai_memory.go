package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// The copilot's shared memory: a short bullet list the agent keeps across
// conversations and the user can see and edit. It lives on the server
// (AIDir/memory.json) so every browser — and the agent's own tool — reads and
// writes the same list. --ai-memory=false turns it off: no prompt section, no
// tool, and the endpoint answers "disabled".

// aiMemoryToolName is the AI-only tool that lets the agent manage the memory.
const aiMemoryToolName = "memory_update"

var aiMemoryTool = aiProviderTool{
	Type: "function",
	Function: aiProviderToolDef{
		Name: aiMemoryToolName,
		Description: "Save durable notes to the shared memory kept across conversations — at most 20 points of one line each, " +
			"16 KiB in total. Use mode \"append\" to add points to the list, or mode \"replace\" to rewrite the whole list " +
			"(needed to consolidate when an append would exceed the budget). The user can see and edit the same list; " +
			"never store secrets.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"mode":    map[string]any{"type": "string", "enum": []string{"replace", "append"}, "description": "\"append\" adds the points to the current list, \"replace\" rewrites it."},
				"content": map[string]any{"type": "string", "description": "The points as a bullet list, one short point per line."},
			},
			"required":             []string{"mode", "content"},
			"additionalProperties": false,
		},
	},
}

// aiMemoryResponse is the memory as the browser sees it.
type aiMemoryResponse struct {
	Enabled   bool     `json:"enabled"`
	Points    []string `json:"points"`
	Text      string   `json:"text"`
	UpdatedAt int64    `json:"updatedAt"`
	MaxPoints int      `json:"maxPoints"`
	MaxBytes  int      `json:"maxBytes"`
}

func aiMemoryView(memory aiMemory) aiMemoryResponse {
	points := memory.Points
	if points == nil {
		points = []string{}
	}
	return aiMemoryResponse{
		Points: points, Text: aiMemoryText(points), UpdatedAt: memory.UpdatedAt,
		MaxPoints: aiMemoryMaxPoints, MaxBytes: aiMemoryMaxBytes,
	}
}

// handleAIMemory is the copilot's shared memory endpoint:
//
//	GET    api/ai/memory?password=<ui password>          → the list
//	POST   api/ai/memory?password=<ui password>          → {mode, content}: replace or append
//	DELETE api/ai/memory?password=<ui password>          → clear the list
//
// Same credential as the rest of the copilot's endpoints. With
// --ai-memory=false GET reports enabled:false and writes are refused.
func handleAIMemory(config *Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !uiPasswordAllowed(r, w, config.UiPass) {
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPost && r.Method != http.MethodDelete {
			httpError("method not allowed", w, http.StatusMethodNotAllowed)
			return
		}
		store := aiStoreFor(config)
		if r.Method == http.MethodGet {
			view := aiMemoryView(aiMemory{})
			view.Enabled = config.AIMemory
			if config.AIMemory {
				view = aiMemoryView(store.readMemory())
				view.Enabled = true
			} else {
				view.Enabled = false
			}
			aiWriteJSON(w, view)
			return
		}
		if !config.AIMemory {
			httpError("the copilot memory is disabled on this server (--ai-memory=false)", w, http.StatusForbidden)
			return
		}
		if r.Method == http.MethodDelete {
			memory, err := store.writeMemory([]string{})
			if err != nil {
				httpError(err.Error(), w, http.StatusInternalServerError)
				return
			}
			view := aiMemoryView(memory)
			view.Enabled = true
			aiWriteJSON(w, view)
			return
		}

		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, aiMemoryMaxBytes*2+4096))
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				httpError("the memory update is too large", w, http.StatusRequestEntityTooLarge)
			} else {
				httpError("reading the request: "+err.Error(), w, http.StatusBadRequest)
			}
			return
		}
		var req struct {
			Mode    string `json:"mode"`
			Content string `json:"content"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			httpError("the request is not valid JSON: "+err.Error(), w, http.StatusBadRequest)
			return
		}
		if req.Mode == "" {
			req.Mode = "replace"
		}
		memory, err := store.applyMemory(req.Mode, req.Content)
		if err != nil {
			httpError(err.Error(), w, http.StatusBadRequest)
			return
		}
		view := aiMemoryView(memory)
		view.Enabled = true
		aiWriteJSON(w, view)
	}
}

// resolveMemoryCall is the memory_update tool, resolved on the server like the
// view tool: it writes the shared memory and tells the browser what the list
// became (the `memory` event), so its panel stays current.
func (c *aiCopilot) resolveMemoryCall(call aiProviderToolCall, args map[string]any, argsJSON string, decoded bool) (string, bool) {
	fail := func(message, summary string) (string, bool) {
		content := fmt.Sprintf(`{"error":%q}`, message)
		c.send(aiEvent{T: aiEventTool, CallID: call.ID, Name: aiMemoryToolName, Args: aiEventArgs(argsJSON), Status: "error", IsError: true, Summary: summary, Result: content})
		return content, true
	}
	if !decoded {
		return fail("the memory_update arguments are not valid JSON", "bad arguments")
	}
	if c.config == nil || !c.config.AIMemory {
		return fail("the copilot memory is disabled on this server (--ai-memory=false)", "disabled")
	}
	mode, _ := args["mode"].(string)
	if mode == "" {
		mode = "replace"
	}
	content, _ := args["content"].(string)
	memory, err := aiStoreFor(c.config).applyMemory(mode, content)
	if err != nil {
		return fail(err.Error(), "not saved")
	}
	text := aiMemoryText(memory.Points)
	result := fmt.Sprintf(`{"ok":true,"mode":%q,"points":%d,"bytes":%d}`, mode, len(memory.Points), len(text))
	summary := fmt.Sprintf("memory saved · %d point%s", len(memory.Points), pluralS(len(memory.Points)))
	c.send(aiEvent{T: aiEventMemory, CallID: call.ID, Points: memory.Points})
	c.send(aiEvent{T: aiEventTool, CallID: call.ID, Name: aiMemoryToolName, Args: aiEventArgs(argsJSON), Status: "ok", Summary: summary, Result: result})
	return result, true
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// aiMemoryPromptSection is the system-prompt appendix the agent reads: the
// current list (when there is one) and the rules for keeping it.
func aiMemoryPromptSection(points []string) string {
	var b strings.Builder
	b.WriteString("\nMemory (shared notes kept across conversations — you manage them with " + aiMemoryToolName + "; the user can read and edit the same list):\n")
	if len(points) == 0 {
		b.WriteString("(empty — nothing stored yet)\n")
	} else {
		b.WriteString(aiMemoryText(points) + "\n")
	}
	b.WriteString("Keep notes worth carrying to later conversations: user preferences and standing instructions, facts about this installation " +
		"(hosts, sources, layouts, query patterns), corrections and open threads. Save them with " + aiMemoryToolName + ": mode \"append\" adds points, " +
		"mode \"replace\" rewrites the whole list. At most " + fmt.Sprint(aiMemoryMaxPoints) + " points and 16 KiB; one short line per point; " +
		"never store secrets or passwords; keep the list current — drop what is stale.\n")
	return b.String()
}
