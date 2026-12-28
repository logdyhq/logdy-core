package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// handleAIChat is the copilot's turn endpoint:
//
//	POST api/ai/chat?password=<ui password>
//
// The body is the whole transcript (aiChatTurnRequest); the answer is a
// server-sent-events stream of typed frames (aiEvent). The loop is stateless:
// the transcript the browser sends is the state, so a reload or a second tab
// can continue the same conversation, and a pending confirmation is simply a
// tool call without a result that the next request answers in approvals.
func handleAIChat(config *Config, clients *ClientsStruct) http.HandlerFunc {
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

		r.Body = http.MaxBytesReader(w, r.Body, aiMaxTranscriptBytes)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				httpError("the transcript is too large", w, http.StatusRequestEntityTooLarge)
			} else {
				httpError("reading the request: "+err.Error(), w, http.StatusBadRequest)
			}
			return
		}

		var req aiChatTurnRequest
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

		permission := strings.ToLower(strings.TrimSpace(req.Permission))
		if permission != aiPermissionRead {
			permission = aiPermissionFull
		}

		flusher, canFlush := w.(http.Flusher)
		if !canFlush {
			httpError("streaming is not supported by this server", w, http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()

		send := func(ev aiEvent) bool {
			payload, err := json.Marshal(ev)
			if err != nil {
				return false
			}
			if _, err := io.WriteString(w, "data: "+string(payload)+"\n\n"); err != nil {
				return false
			}
			flusher.Flush()
			return true
		}

		creds := MCPCredentials{
			Bearer:   bearerToken(r),
			Password: r.URL.Query().Get("password"),
		}

		newAICopilot(config, clients, creds, inst, permission, send).run(r.Context(), &req)
	}
}
