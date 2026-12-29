package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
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

		// The browser holds the transcript; the server log is where a turn can
		// be followed after the fact: what was asked of which model, every tool
		// call with its outcome, the confirmations, and why a turn stopped.
		// The API key is never part of it.
		started := time.Now()
		utils.Logger.WithFields(logrus.Fields{
			"instance":   inst.Name,
			"model":      inst.Model,
			"permission": permission,
			"messages":   len(req.Messages),
			"rows":       req.Context.Rows,
			"q":          req.Context.Q,
		}).Info("copilot turn")

		sendLogged := func(ev aiEvent) bool {
			switch ev.T {
			case aiEventTool:
				if ev.Status != "running" {
					fields := logrus.Fields{
						"instance": inst.Name,
						"tool":     ev.Name,
						"status":   ev.Status,
						"summary":  ev.Summary,
					}
					if len(ev.Args) > 0 {
						fields["args"] = aiTruncateLog(string(ev.Args), 200)
					}
					if ev.IsError {
						utils.Logger.WithFields(fields).Warn("copilot tool")
					} else {
						utils.Logger.WithFields(fields).Info("copilot tool")
					}
				}
			case aiEventConfirm:
				utils.Logger.WithFields(logrus.Fields{
					"instance": inst.Name,
					"tool":     ev.Name,
					"title":    ev.Title,
				}).Info("copilot waits for confirmation")
			case aiEventContinue:
				utils.Logger.WithFields(logrus.Fields{
					"instance": inst.Name,
					"steps":    ev.Steps,
					"calls":    ev.Calls,
				}).Info("copilot continues")
			case aiEventError:
				utils.Logger.WithFields(logrus.Fields{
					"instance": inst.Name,
					"error":    ev.Message,
				}).Warn("copilot turn stopped")
			case aiEventDone:
				utils.Logger.WithFields(logrus.Fields{
					"instance": inst.Name,
					"steps":    ev.Steps,
					"took":     time.Since(started).Round(time.Millisecond).String(),
				}).Info("copilot turn done")
			}
			return send(ev)
		}

		creds := MCPCredentials{
			Bearer:   bearerToken(r),
			Password: r.URL.Query().Get("password"),
		}

		newAICopilot(config, clients, creds, inst, permission, sendLogged).run(r.Context(), &req)
		utils.Logger.WithFields(logrus.Fields{
			"instance": inst.Name,
			"took":     time.Since(started).Round(time.Millisecond).String(),
		}).Info("copilot turn finished")
	}
}

// aiTruncateLog keeps a log field short: the journal should show what a tool
// was asked, not a whole result or a long argument.
func aiTruncateLog(text string, max int) string {
	if len(text) <= max {
		return text
	}
	runes := []rune(text)
	if len(runes) <= max {
		return text
	}
	return string(runes[:max]) + "…"
}
