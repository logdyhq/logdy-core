// Package docker is a small client for the Docker Engine API.
//
// It covers exactly what Logdy needs: list containers, inspect one and follow
// its logs. The official Docker SDK was not used because it would add tens of
// megabytes and a large dependency tree for two endpoints; everything here is
// built on net/http and talks to the daemon over its Unix socket or a plain
// TCP connection.
package docker

import (
	"fmt"
	"net/url"
	"os"
	"strings"
)

// DefaultHost is where a local Docker daemon listens on Unix-like systems.
const DefaultHost = "unix:///var/run/docker.sock"

// HostEnv names the environment variable Docker itself uses to locate the
// daemon. Honouring it means `logdy docker` works wherever `docker ps` does,
// including a remote DOCKER_HOST.
const HostEnv = "DOCKER_HOST"

// TLSVerifyEnv is set by Docker when the daemon requires TLS. Plain TCP is not
// enough in that case, so the client refuses to talk to such a daemon instead
// of silently sending unencrypted requests.
const TLSVerifyEnv = "DOCKER_TLS_VERIFY"

// Host is a parsed Docker daemon address.
type Host struct {
	// Network is either "unix" or "tcp".
	Network string
	// Addr is the socket path or the host:port pair.
	Addr string
	// URL is the base URL for requests. For a Unix socket it is a placeholder
	// host: the transport dials the socket and ignores it.
	URL string
	// Raw is the address as the user provided it, kept for error messages.
	Raw string

	// err is a parse failure. ResolveHost cannot return an error because the
	// command keeps going without a daemon (the web UI can attach containers
	// later), so the failure travels with the value instead.
	err error
}

func (h Host) String() string {
	return h.Raw
}

// ResolveHost returns the daemon address to use: the flag when set, then
// DOCKER_HOST, then the default local socket.
func ResolveHost(flagValue string) Host {
	raw := strings.TrimSpace(flagValue)
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv(HostEnv))
	}
	if raw == "" {
		raw = DefaultHost
	}

	host, err := ParseHost(raw)
	if err != nil {
		return Host{Raw: raw, err: err}
	}

	return host
}

// Valid reports whether the host could be parsed.
func (h Host) Valid() bool {
	return h.err == nil && h.Network != ""
}

// Error describes why the host is not usable, or nil.
func (h Host) Error() error {
	return h.err
}

// ParseHost parses the values Docker accepts for DOCKER_HOST:
//
//	unix:///var/run/docker.sock
//	tcp://127.0.0.1:2375
//	/var/run/docker.sock              (bare socket path)
//
// TLS-secured and SSH hosts are recognised so the error message can say what is
// missing instead of "invalid host".
func ParseHost(raw string) (Host, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = DefaultHost
	}

	if strings.HasPrefix(raw, "/") {
		return Host{Network: "unix", Addr: raw, URL: "http://docker", Raw: raw}, nil
	}

	// A bare "host:port" (Docker's documentation uses tcp://, but the scheme is
	// easy to leave out) is not accepted by url.Parse: it reads the host as a
	// scheme. Handle it before parsing.
	if !strings.Contains(raw, "://") && strings.Contains(raw, ":") {
		return Host{Network: "tcp", Addr: raw, URL: "http://" + raw, Raw: raw}, nil
	}

	u, err := url.Parse(raw)
	if err != nil {
		return Host{}, fmt.Errorf("invalid docker host %q: %w", raw, err)
	}

	switch u.Scheme {
	case "unix":
		if u.Path == "" {
			return Host{}, fmt.Errorf("invalid docker host %q: missing socket path", raw)
		}
		return Host{Network: "unix", Addr: u.Path, URL: "http://docker", Raw: raw}, nil
	case "tcp", "http":
		if u.Host == "" {
			return Host{}, fmt.Errorf("invalid docker host %q: missing host:port", raw)
		}
		return Host{Network: "tcp", Addr: u.Host, URL: "http://" + u.Host, Raw: raw}, nil
	case "https":
		return Host{}, fmt.Errorf(
			"docker host %q requires TLS, which Logdy does not support yet: expose the daemon over a plain tcp:// host or the local unix socket",
			raw)
	case "ssh":
		return Host{}, fmt.Errorf(
			"docker host %q uses ssh, which Logdy does not support yet: use unix:///var/run/docker.sock or tcp://host:port",
			raw)
	case "npipe":
		return Host{}, fmt.Errorf("docker host %q is a Windows named pipe, which Logdy does not support yet", raw)
	}

	return Host{}, fmt.Errorf("invalid docker host %q: expected unix://path or tcp://host:port", raw)
}
