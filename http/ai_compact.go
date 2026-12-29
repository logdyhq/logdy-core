package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
)

// handleAICompact is the copilot's compaction endpoint:
//
//	POST api/ai/compact?password=<ui password>
//
// When the transcript fills a third of the model's context window the browser
// asks the model for a dense summary of the older messages and replaces them
// with it, so the next turns replay the summary instead of the whole history.
// The server stays stateless: the body is the conversation (the same wire
// shape the chat takes), the answer is {summary, usage}.
func handleAICompact(config *Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpError("method not allowed", w, http.StatusMethodNotAllowed)
			return
		}
		if !uiPasswordAllowed(r, w, config.UiPass) {
			return
		}
		if len(config.AIInstances) == 0 {
			httpError("The copilot is not configured: start Logdy with --ai-instances (env LOGDY_AI_INSTANCES), a JSON array of {name, baseURL, model, apiKey}", w, http.StatusServiceUnavailable)
			return
		}

		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, aiMaxTranscriptBytes))
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				httpError("the transcript is too large", w, http.StatusRequestEntityTooLarge)
			} else {
				httpError("reading the request: "+err.Error(), w, http.StatusBadRequest)
			}
			return
		}

		var req aiCompactRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			httpError("the request is not valid JSON: "+err.Error(), w, http.StatusBadRequest)
			return
		}

		inst, ok := config.aiInstanceByName(req.Instance)
		if !ok {
			if req.Instance == "" && len(config.AIInstances) > 0 {
				inst = config.AIInstances[0]
			} else {
				httpError("unknown AI instance: "+req.Instance, w, http.StatusBadRequest)
				return
			}
		}

		transcript := aiCompactTranscript(req.Messages)
		if transcript == "" {
			httpError("there is no conversation to compact", w, http.StatusBadRequest)
			return
		}
		transcript = aiRedactText(config.AIRedact, transcript)
		if len(transcript) > aiCompactTailBytes {
			transcript = "(… the earlier part was omitted)\n" + aiCompactTail(transcript, aiCompactTailBytes)
		}
		if err := aiBudgetError(config); err != nil {
			httpError(err.Error(), w, http.StatusPaymentRequired)
			return
		}

		utils.Logger.WithFields(logrus.Fields{
			"instance":      inst.Name,
			"messages":      len(req.Messages),
			"transcriptLen": len(transcript),
		}).Info("copilot compact")

		result, err := aiChatCompletion(r.Context(), inst, []aiProviderMessage{
			{Role: "system", Content: aiCompactSystemPrompt},
			{Role: "user", Content: "Compact this conversation:\n\n" + transcript},
		}, nil, nil, nil)
		if err != nil {
			utils.Logger.WithFields(logrus.Fields{"instance": inst.Name}).Warnf("copilot compact failed: %v", err)
			httpError(err.Error(), w, http.StatusBadGateway)
			return
		}
		aiRecordUsage(config, inst, result.Usage)
		summary := strings.TrimSpace(result.Text)
		if summary == "" {
			httpError("the model returned an empty summary", w, http.StatusBadGateway)
			return
		}

		utils.Logger.WithFields(logrus.Fields{
			"instance":     inst.Name,
			"messages":     len(req.Messages),
			"summaryBytes": len(summary),
			"input":        result.Usage.Input,
			"output":       result.Usage.Output,
		}).Info("copilot compacted")

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(aiCompactResponse{Summary: summary, Usage: result.Usage})
	}
}

// aiCompactRequest is the POST api/ai/compact body: the conversation to
// summarize, in the same wire shape the chat endpoint takes.
type aiCompactRequest struct {
	Instance string            `json:"instance"`
	Messages []aiClientMessage `json:"messages"`
}

type aiCompactResponse struct {
	Summary string  `json:"summary"`
	Usage   aiUsage `json:"usage"`
}

// aiCompactMaterialBytes caps one tool result in the transcript the summarizer
// reads: the summary is a map of what happened, not a copy of every row.
const aiCompactMaterialBytes = 1800

// aiCompactTailBytes caps the transcript the summarizer reads; a longer
// conversation keeps its newest bytes and the cut is marked.
const aiCompactTailBytes = 320 << 10

const aiCompactSystemPrompt = "You compact a conversation between a user and the Logdy Copilot agent (an assistant inside the Logdy log viewer). " +
	"Write the summary of the conversation so far so the agent can continue with it instead of the full transcript.\n" +
	"Keep every concrete fact: the user's goals and questions, the queries run and their results (exact counts, values, sequences, timestamps), " +
	"the source, file, service, container and record names, the tools called and what they returned, the view changes made, the decisions, " +
	"the user preferences and access level, and anything still open or pending. Never invent facts. " +
	"Answer with the summary itself only — no preamble, no markdown fence."

// aiCompactTranscript renders the conversation as the plain text the
// summarizer reads: speaker labels, the text and the tool calls with their
// (shortened) results.
func aiCompactTranscript(messages []aiClientMessage) string {
	var b strings.Builder
	for _, m := range messages {
		switch m.Role {
		case "user":
			text := strings.TrimSpace(m.Text)
			if text == "" {
				continue
			}
			fmt.Fprintf(&b, "\nUser: %s\n", text)
		case "assistant":
			if text := strings.TrimSpace(m.Text); text != "" {
				fmt.Fprintf(&b, "\nAssistant: %s\n", text)
			}
			for _, call := range m.ToolCalls {
				args := strings.TrimSpace(string(call.Args))
				if args == "" {
					args = "{}"
				}
				fmt.Fprintf(&b, "\nAssistant called %s %s\n", call.Name, args)
				if call.Result == nil {
					b.WriteString("The call is waiting for the user's confirmation.\n")
					continue
				}
				label := "Result"
				if call.IsError {
					label = "Error"
				}
				fmt.Fprintf(&b, "%s: %s\n", label, aiCutTail(*call.Result, aiCompactMaterialBytes))
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// aiCutTail shortens s to at most limit bytes plus an ellipsis, on a rune
// boundary.
func aiCutTail(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "… (truncated)"
}

// aiCompactTail keeps the last limit bytes of s, starting on a rune boundary.
func aiCompactTail(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	start := len(s) - limit
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}
