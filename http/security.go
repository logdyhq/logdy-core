package http

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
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

// hostAllowed reports whether a request's Host header names the local machine
// or an IP literal. A DNS-rebinding page serves its own origin under a domain
// that resolves to 127.0.0.1: the browser then sends Host: evil.example while
// talking to a loopback-bound Logdy, which would defeat the loopback-only rule
// for the read API. Requiring localhost or an IP literal closes that path.
// (A reverse proxy in front of Logdy must listen on localhost or forward an IP
// Host — document that for the proxy deployment.)
func hostAllowed(hostport string) bool {
	if hostport == "" {
		return true // HTTP/1.0 without a Host header; not a browser
	}
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	return net.ParseIP(host) != nil
}

// hostCheck refuses requests whose Host is a non-local name.
func hostCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostAllowed(r.Host) {
			utils.Logger.WithFields(logrus.Fields{"host": r.Host, "ip": r.RemoteAddr}).
				Warn("Refused a request with a non-local Host header")
			http.Error(w, "host not allowed", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
