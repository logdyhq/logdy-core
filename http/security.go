package http

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"

	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
)

// corsOrigins is the --cors-origin list: origins — scheme://host[:port] —
// that, besides the page's own, may call the API from a browser. Set once at
// startup from the configuration; nil means same-origin only, which is the
// default and what the API has always enforced.
var corsOrigins atomic.Pointer[map[string]bool]

// corsHosts is the host-name half of the same list, lowered once at startup:
// the Host allow-list admits these names, so Logdy can be opened under them.
var corsHosts atomic.Pointer[map[string]bool]

// setCORSOrigins replaces the allowlist: the flag's comma-separated origins,
// normalized to scheme://host. An entry that is not an http(s) origin is
// dropped with a warning (a typo does not open the API).
func setCORSOrigins(origins []string) {
	if len(origins) == 0 {
		corsOrigins.Store(nil)
		corsHosts.Store(nil)
		return
	}
	allowed := map[string]bool{}
	hosts := map[string]bool{}
	for _, origin := range origins {
		if normalized, host, ok := normalizeOrigin(origin); ok {
			allowed[normalized] = true
			hosts[host] = true
		} else {
			utils.Logger.WithField("origin", origin).
				Warn("Ignored a --cors-origin entry that is not scheme://host[:port]")
		}
	}
	corsOrigins.Store(&allowed)
	corsHosts.Store(&hosts)
}

// normalizeOrigin reduces an origin to scheme://host[:port] (no path, no
// trailing slash, lowercase scheme and host), the form the browser's Origin
// header takes, and returns its lowercase host name for the Host allow-list.
// An origin without a host name (“http://:8080“) is not an origin.
func normalizeOrigin(origin string) (string, string, bool) {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return "", "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", "", false
	}

	return scheme + "://" + strings.ToLower(u.Host), strings.ToLower(u.Hostname()), true
}

// corsOriginAllowed reports whether an Origin header is on the allowlist.
func corsOriginAllowed(origin string) bool {
	allowed := corsOrigins.Load()
	if allowed == nil || *allowed == nil {
		return false
	}
	normalized, _, ok := normalizeOrigin(origin)

	return ok && (*allowed)[normalized]
}

// corsHostNamed reports whether host is the host of an origin on the
// allowlist (case-insensitive, whatever its scheme and port).
func corsHostNamed(host string) bool {
	hosts := corsHosts.Load()
	if hosts == nil {
		return false
	}

	return (*hosts)[strings.ToLower(host)]
}

// sameOriginRequest reports whether a browser request came from the page
// itself: the Origin header must match the request's host (a reverse proxy
// forwards the original Host). A request with no Origin is not a browser
// fetch (curl, an agent, the CLI) and is allowed: those carry no ambient
// credentials a page could borrow.
//
// --cors-origin adds origins to that set explicitly: a frontend served from
// another origin (Flutter web, a dashboard on the same host) is a deliberate
// setup, so it is admitted only when named.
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
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}

	return corsOriginAllowed(origin)
}

// secretEqual compares a secret in constant time: a plain == returns early on
// the first differing byte, leaking the shared prefix through timing.
func secretEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// hostAllowed reports whether a request's Host header names the local machine,
// an IP literal or the host of a --cors-origin origin. A DNS-rebinding page
// serves its own origin under a domain that resolves to 127.0.0.1: the browser
// then sends Host: evil.example while talking to a loopback-bound Logdy, which
// would defeat the loopback-only rule for the read API. Requiring localhost or
// an IP literal closes that path. A name in --cors-origin is one the operator
// trusts, so it is no way in for a rebinding page. (A reverse proxy in front
// of Logdy must listen on localhost, forward an IP Host or have its name in
// --cors-origin — document that for the proxy deployment.)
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
	return net.ParseIP(host) != nil || corsHostNamed(host)
}

// hostCheck refuses requests whose Host hostAllowed does not admit.
func hostCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostAllowed(r.Host) {
			utils.Logger.WithFields(logrus.Fields{"host": r.Host, "ip": r.RemoteAddr}).
				Warn("Refused a request with a non-local Host header; to use Logdy under that name, add its origin to --cors-origin")
			http.Error(w, "host not allowed", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
