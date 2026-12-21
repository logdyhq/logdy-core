package http

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/logdyhq/logdy-core/signatures"
)

// Defaults for /api/v1/signatures.
const (
	DEFAULT_SIGNATURES_LIMIT = 20
	MAX_SIGNATURES_LIMIT     = 100
	DEFAULT_SIGNATURES_SCAN  = 20_000
	MAX_SIGNATURES_CONTEXT   = 5
)

const READ_API_SIGNATURES = "api/v1/signatures"

type signaturesResponse struct {
	Generation string `json:"generation"`
	FirstSeq   uint64 `json:"first_seq"`
	LastSeq    uint64 `json:"last_seq"`
	Dropped    uint64 `json:"dropped"`
	Truncated  bool   `json:"truncated"`
	// StartAfter is the cursor that was asked for, echoed so a client can tell
	// which window it is looking at.
	StartAfter *uint64 `json:"start_after_seq,omitempty"`
	Returned   int     `json:"returned"`
	Window     struct {
		FromSeq uint64 `json:"from_seq"`
		ToSeq   uint64 `json:"to_seq"`
		Scanned int    `json:"scanned"`
	} `json:"window"`
	Signatures []signatures.Signature `json:"signatures"`
}

// handleV1Signatures groups the records in a window by their normalized shape.
//
//	GET /api/v1/signatures?limit=20&scan=20000&q=<breser>
//	GET /api/v1/signatures?after_seq=1000&limit=20&context=1
//
// The counts are exact for the window that was scanned, and the window is in
// the response. That is the whole honesty contract: no lifetime counts, no
// claim about what happened outside the buffer.
func handleV1Signatures(config *Config, clients *ClientsStruct) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			httpError("This endpoint accepts only GET method", w, http.StatusMethodNotAllowed)
			return
		}
		clients.NoteQuery()

		query := r.URL.Query()

		limit, err := intParam(query.Get("limit"), DEFAULT_SIGNATURES_LIMIT, 1, MAX_SIGNATURES_LIMIT)
		if err != nil {
			httpError("invalid limit: "+err.Error(), w, http.StatusBadRequest)
			return
		}

		scan, err := intParam(query.Get("scan"), DEFAULT_SIGNATURES_SCAN, 1, MAX_SCAN_LIMIT)
		if err != nil {
			httpError("invalid scan: "+err.Error(), w, http.StatusBadRequest)
			return
		}

		context, err := intParam(query.Get("context"), 0, 0, MAX_SIGNATURES_CONTEXT)
		if err != nil {
			httpError("invalid context: "+err.Error(), w, http.StatusBadRequest)
			return
		}

		req := ReadWindowRequest{Scan: scan, Limit: scan}

		var startAfter *uint64

		if raw := strings.TrimSpace(query.Get("after_seq")); raw != "" {
			seq, err := strconv.ParseUint(raw, 10, 64)
			if err != nil {
				httpError("invalid after_seq "+raw, w, http.StatusBadRequest)
				return
			}
			req.After = &seq
			startAfter = &seq
		}

		if cursor := strings.TrimSpace(query.Get("cursor")); cursor != "" {
			cursorGeneration, seq, err := decodeCursor(cursor)
			if err != nil {
				httpError(err.Error(), w, http.StatusBadRequest)
				return
			}
			if cursorGeneration != clients.Generation() {
				writeJSON(w, http.StatusConflict, map[string]string{
					"error":      "process restarted",
					"generation": clients.Generation(),
				})
				return
			}
			req.After = &seq
			startAfter = &seq
		}

		if req.After != nil && startAfter == nil {
			startAfter = req.After
		}

		req.Filter, err = clients.queryFilter(query.Get("q"))
		if err != nil {
			httpError(err.Error(), w, http.StatusBadRequest)
			return
		}
		req.Filter = withRequestContext(r.Context(), req.Filter)

		result, err := clients.ReadWindow(req)
		if err != nil {
			httpError(err.Error(), w, http.StatusBadRequest)
			return
		}

		collector := signatures.NewCollector(limit, context)
		for _, msg := range result.Items {
			collector.Add(clients.materialize(msg))
		}
		fromSeq, toSeq, scanned := collector.Window()

		response := signaturesResponse{
			Generation: result.Window.Generation,
			FirstSeq:   result.Window.FirstSeq,
			LastSeq:    result.Window.LastSeq,
			Dropped:    result.Dropped,
			Truncated:  result.Truncated,
			StartAfter: startAfter,
		}
		response.Window.FromSeq = fromSeq
		response.Window.ToSeq = toSeq
		response.Window.Scanned = scanned

		response.Signatures = collector.Result()
		response.Returned = len(response.Signatures)

		writeJSON(w, http.StatusOK, response)
	}
}

// intParam parses an optional integer query parameter with bounds.
func intParam(raw string, fallback int, minimum int, maximum int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback, nil
	}

	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, err
	}
	if value < minimum {
		return 0, errOutOfRange
	}
	if value > maximum {
		value = maximum
	}

	return value, nil
}

var errOutOfRange = fmt.Errorf("value out of range")
