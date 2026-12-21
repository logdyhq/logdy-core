package http

import (
	"crypto/subtle"
	"net/http"
	"net/url"
	"strings"
)

// sameOriginRequest reports whether a browser request came from the page
// itself: the Origin header must match the request's host (a reverse proxy
// forwards the original Host). A request with no Origin is not a browser
// fetch (curl, an agent, the CLI) and is allowed: those carry no ambient
// credentials a page could borrow.
//
// Without this check a page on any origin can, from the visitor's browser,
// reach the local Logdy: the WebSocket (the rows of every log) is the worst
// case, the mutating UI endpoints (attach sources, save the layout) next.
func sameOriginRequest(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// secretEqual compares a secret in constant time: a plain == returns early on
// the first differing byte, leaking the shared prefix through timing.
func secretEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
