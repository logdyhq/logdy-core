package http

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ui-record-window is how much time the link opens around a record when the
// caller gives a record and no window: enough to show the record with the
// records around it, small enough that the page holds it.
const uiRecordWindowMs = 5_000

// handleV1UILink answers GET /api/v1/ui-link: the URL a person opens to see
// what the caller sees — the query, the time window, and one record's drawer.
//
//	GET /api/v1/ui-link?q=level == "error"&record=42
//	→ {"url":"http://localhost:8080/?q=level+%3D%3D+%22error%22&from=...&to=...&record=42"}
//
// The UI reads q, from, to and record from its own URL on load (App.vue's
// deep-link boot), so the link needs no server round trip to be useful.
func handleV1UILink(config *Config, clients *ClientsStruct) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()

		link := url.Values{}
		if q := query.Get("q"); q != "" {
			link.Set("q", q)
		}

		from, _ := strconv.ParseInt(query.Get("from"), 10, 64)
		to, _ := strconv.ParseInt(query.Get("to"), 10, 64)

		if raw := query.Get("record"); raw != "" {
			seq, err := strconv.ParseUint(raw, 10, 64)
			if err != nil {
				httpError("record must be a seq number", w, http.StatusBadRequest)
				return
			}
			link.Set("record", strconv.FormatUint(seq, 10))

			// The window around the record comes from the record's own
			// timestamp — the buffer is ordered by seq, so it is a lookup.
			if from == 0 && to == 0 && clients != nil {
				clients.ringMu.RLock()
				row, ok := clients.rowBySeqLocked(seq)
				clients.ringMu.RUnlock()

				if ok {
					from = row.Ts - uiRecordWindowMs
					to = row.Ts + uiRecordWindowMs
				}
			}
		}

		if from < 0 {
			from = 0
		}
		if to < 0 {
			to = 0
		}
		if from > 0 {
			link.Set("from", strconv.FormatInt(from, 10))
		}
		if to > 0 {
			link.Set("to", strconv.FormatInt(to, 10))
		}

		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		prefix := strings.TrimSuffix(config.HttpPathPrefix, "/")
		target := scheme + "://" + r.Host + prefix + "/"
		if encoded := link.Encode(); encoded != "" {
			target += "?" + encoded
		}

		writeJSON(w, http.StatusOK, uiLinkResponse{URL: target})
	}
}
