package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// The copilot's conversations live on the server now (AIDir/sessions/<id>.json)
// instead of the browser: the transcript is still the state, the browser still
// replays it to the model, but the files are the source of truth — so the same
// history shows up in every browser pointed at this server.
//
//	GET    api/ai/sessions?password=<ui password>        → {enabled, sessions: [...]}  (full transcripts)
//	PUT    api/ai/sessions/<id>?password=<ui password>   → store one conversation
//	DELETE api/ai/sessions/<id>?password=<ui password>   → remove it
//
// Same credential as the rest of the copilot's endpoints. With
// --ai-sessions=false the list is empty, writes are refused, and the browser
// keeps the transcript in memory only.

type aiSessionsResponse struct {
	Enabled  bool        `json:"enabled"`
	Sessions []aiSession `json:"sessions"`
}

func handleAISessions(config *Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !uiPasswordAllowed(r, w, config.UiPass) {
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, config.HttpPathPrefix+"api/ai/sessions")
		rest = strings.TrimPrefix(rest, "/")
		store := aiStoreFor(config)

		if rest == "" {
			if r.Method != http.MethodGet {
				httpError("method not allowed", w, http.StatusMethodNotAllowed)
				return
			}
			if !config.AISessions {
				aiWriteJSON(w, aiSessionsResponse{Enabled: false, Sessions: []aiSession{}})
				return
			}
			sessions, err := store.listSessions()
			if err != nil {
				httpError("reading the conversations: "+err.Error(), w, http.StatusInternalServerError)
				return
			}
			aiWriteJSON(w, aiSessionsResponse{Enabled: true, Sessions: sessions})
			return
		}

		id := rest
		switch r.Method {
		case http.MethodPut, http.MethodPost:
			if !config.AISessions {
				httpError("conversation storage is disabled on this server (--ai-sessions=false)", w, http.StatusForbidden)
				return
			}
			if !aiSessionIDPattern.MatchString(id) {
				httpError("invalid session id", w, http.StatusBadRequest)
				return
			}
			raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, aiMaxSessionBytes+64<<10))
			if err != nil {
				var maxErr *http.MaxBytesError
				if errors.As(err, &maxErr) {
					httpError("the conversation is too large", w, http.StatusRequestEntityTooLarge)
				} else {
					httpError("reading the request: "+err.Error(), w, http.StatusBadRequest)
				}
				return
			}
			var session aiSession
			if err := json.Unmarshal(raw, &session); err != nil {
				httpError("the conversation is not valid JSON: "+err.Error(), w, http.StatusBadRequest)
				return
			}
			session.ID = id
			if session.Title == "" {
				session.Title = "New chat"
			}
			if err := store.writeSession(session); err != nil {
				httpError(err.Error(), w, http.StatusBadRequest)
				return
			}
			aiWriteJSON(w, map[string]any{"ok": true, "id": id})
		case http.MethodDelete:
			if !config.AISessions {
				httpError("conversation storage is disabled on this server (--ai-sessions=false)", w, http.StatusForbidden)
				return
			}
			if _, err := store.deleteSession(id); err != nil {
				httpError(err.Error(), w, http.StatusBadRequest)
				return
			}
			aiWriteJSON(w, map[string]any{"ok": true})
		default:
			httpError("method not allowed", w, http.StatusMethodNotAllowed)
		}
	}
}
