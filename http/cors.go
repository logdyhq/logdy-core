package http

import (
	"net/http"
	"strings"
)

// corsMiddleware answers the preflight of an allowed origin and marks that
// origin's responses so a page served elsewhere can read them. With no
// --cors-origin configured the allowlist is empty and the middleware adds
// nothing: the API stays same-origin only.
func corsMiddleware(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && corsOriginAllowed(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")

			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, HEAD, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", strings.Join([]string{API_KEY_HEADER_NAME, "Content-Type", "logdy-client-id"}, ", "))
				w.Header().Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)

				return
			}
		}

		h(w, r)
	}
}
