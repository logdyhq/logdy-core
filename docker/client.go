package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// AllLogs asks the daemon for the complete log history of a container.
const AllLogs = -1

// Container is one entry of the container list, trimmed to what the picker and
// the UI need.
type Container struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Image   string `json:"image"`
	State   string `json:"state"`
	Status  string `json:"status"`
	Created int64  `json:"created"`
}

// Running reports whether the container is currently running.
func (c Container) Running() bool {
	return c.State == "running"
}

// ContainerDetail is the subset of `GET /containers/{id}/json` Logdy reads.
// Tty decides how the log stream is framed, so it is not optional.
type ContainerDetail struct {
	ID      string
	Name    string
	Image   string
	State   string
	Running bool
	TTY     bool
}

// LogOptions selects which lines `Logs` returns and whether it keeps
// streaming.
type LogOptions struct {
	// Tail is the number of historical lines: 0 streams new lines only,
	// AllLogs (-1) loads the whole history.
	Tail int
	// Since and Until are Docker's time filters. The daemon only understands
	// timestamps, so a relative duration such as "10m" or "2d" is what a user
	// types and Logs converts it; see relativeSince.
	Since  string
	Until  string
	Follow bool
	// Timestamps prefixes every line with its Docker timestamp. Logdy enables
	// it to timestamp messages with the moment the application wrote them
	// instead of the moment they reached the browser.
	Timestamps bool
	Stdout     bool
	Stderr     bool
}

// query renders the options as Docker's query string.
func (o LogOptions) query() url.Values {
	q := url.Values{}

	switch {
	case o.Tail < 0:
		q.Set("tail", "all")
	default:
		q.Set("tail", strconv.Itoa(o.Tail))
	}

	if o.Since != "" {
		q.Set("since", relativeSince(o.Since, time.Now()))
	}
	if o.Until != "" {
		q.Set("until", relativeSince(o.Until, time.Now()))
	}
	if o.Follow {
		q.Set("follow", "1")
	}
	if o.Timestamps {
		q.Set("timestamps", "1")
	}
	if o.Stdout {
		q.Set("stdout", "1")
	}
	if o.Stderr {
		q.Set("stderr", "1")
	}

	return q
}

// relativeSince turns the forms a user types into what the daemon accepts.
//
// Docker's log API parses `since` with strconv.ParseInt: it only understands Unix
// seconds. RFC 3339 and `--since 30m` are conveniences of the CLI, which converts
// them before sending the request; the daemon answers
// `strconv.ParseInt: parsing "30m": invalid syntax` if they arrive as typed.
//
// So "30m", "2h", "7d", "1d12h", "2026-12-10T10:00:00Z" and "2026-12-10 10:00"
// all become a Unix timestamp. Anything else (a number, or a typo the daemon
// should complain about) is passed through unchanged.
func relativeSince(value string, now time.Time) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}

	if duration, ok := parseRelativeDuration(value); ok {
		return strconv.FormatInt(now.Add(-duration).Unix(), 10)
	}

	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if moment, err := time.ParseInLocation(layout, value, time.Local); err == nil {
			return strconv.FormatInt(moment.Unix(), 10)
		}
	}

	return value
}

// dayUnitPattern matches a day count inside a duration, e.g. the "7d" in "7d".
var dayUnitPattern = regexp.MustCompile(`(\d+(?:\.\d+)?)d`)

// parseRelativeDuration reads "30m", "2h", "7d" or "1d12h".
func parseRelativeDuration(value string) (time.Duration, bool) {
	// Days are not a Go duration unit and "7d" is what people type for a week.
	normalized := dayUnitPattern.ReplaceAllStringFunc(value, func(match string) string {
		days, err := strconv.ParseFloat(strings.TrimSuffix(match, "d"), 64)
		if err != nil {
			return match
		}

		return strconv.FormatFloat(days*24, 'f', -1, 64) + "h"
	})

	duration, err := time.ParseDuration(normalized)
	if err != nil || duration <= 0 {
		return 0, false
	}

	return duration, true
}

// APIError is a non-2xx answer from the daemon. The message is Docker's own,
// so "No such container: foo" reaches the user unchanged.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("docker daemon answered HTTP %d", e.StatusCode)
	}
	return e.Message
}

// Client talks to one Docker daemon.
type Client struct {
	host Host
	http *http.Client
}

// NewClient builds a client for host. It does not connect yet: the daemon may
// be started after Logdy, which is why reachability is checked by the caller
// with Ping.
func NewClient(host Host) (*Client, error) {
	if !host.Valid() {
		return nil, host.Error()
	}

	if host.Network == "tcp" && tlsVerifySet() {
		return nil, fmt.Errorf(
			"%s is set, which means the docker daemon at %s expects TLS; Logdy does not support TLS docker hosts yet",
			TLSVerifyEnv, host.Raw)
	}

	transport := &http.Transport{
		// A Unix socket is dialled by path: the URL host is a placeholder and
		// never resolved.
		Proxy:                 nil,
		ResponseHeaderTimeout: 60 * time.Second,
		IdleConnTimeout:       60 * time.Second,
		MaxIdleConns:          8,
	}

	if host.Network == "unix" {
		dialer := &net.Dialer{Timeout: 5 * time.Second}
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", host.Addr)
		}
	}

	return &Client{
		host: host,
		http: &http.Client{Transport: transport},
	}, nil
}

// tlsVerifySet reports whether Docker's environment asks for a TLS-secured
// connection. "0" and "" both mean no.
func tlsVerifySet() bool {
	v := strings.TrimSpace(os.Getenv(TLSVerifyEnv))
	return v != "" && v != "0"
}

// Host returns the daemon address this client talks to.
func (c *Client) Host() Host {
	return c.host
}

// Ping checks that the daemon answers. It is the cheapest way to tell a user
// that docker is not running before they pick a container.
func (c *Client) Ping(ctx context.Context) error {
	body, err := c.get(ctx, "/_ping")
	if err != nil {
		return err
	}
	defer body.Close()

	return nil
}

// ListContainers returns the containers the daemon knows about. With all=false
// only running containers are listed, the same as `docker ps`; with all=true
// stopped ones are included, like `docker ps -a`.
//
// The result is ordered for a picker: running containers first, then by name.
func (c *Client) ListContainers(ctx context.Context, all bool) ([]Container, error) {
	q := url.Values{}
	if all {
		q.Set("all", "1")
	}

	body, err := c.get(ctx, "/containers/json?"+q.Encode())
	if err != nil {
		return nil, err
	}
	defer body.Close()

	var raw []struct {
		ID      string   `json:"Id"`
		Names   []string `json:"Names"`
		Image   string   `json:"Image"`
		State   string   `json:"State"`
		Status  string   `json:"Status"`
		Created int64    `json:"Created"`
	}

	if err := json.NewDecoder(body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("could not decode the docker container list: %w", err)
	}

	containers := make([]Container, 0, len(raw))
	for _, r := range raw {
		containers = append(containers, Container{
			ID:      r.ID,
			Name:    trimContainerName(r.Names),
			Image:   r.Image,
			State:   r.State,
			Status:  r.Status,
			Created: r.Created,
		})
	}

	sortContainers(containers)

	return containers, nil
}

// sortContainers puts running containers first and then orders by name, so a
// picker does not need to explain Docker's ordering (most recent first).
func sortContainers(containers []Container) {
	sort.SliceStable(containers, func(i, j int) bool {
		if containers[i].Running() != containers[j].Running() {
			return containers[i].Running()
		}
		return containers[i].Name < containers[j].Name
	})
}

// trimContainerName turns Docker's "/name" into "name".
func trimContainerName(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return strings.TrimPrefix(names[0], "/")
}

// Inspect resolves a container name or id and returns the fields Logdy needs.
func (c *Client) Inspect(ctx context.Context, ref string) (ContainerDetail, error) {
	body, err := c.get(ctx, "/containers/"+url.PathEscape(ref)+"/json")
	if err != nil {
		return ContainerDetail{}, err
	}
	defer body.Close()

	var raw struct {
		ID    string `json:"Id"`
		Name  string `json:"Name"`
		State struct {
			Status  string `json:"Status"`
			Running bool   `json:"Running"`
		} `json:"State"`
		Config struct {
			Image string `json:"Image"`
			Tty   bool   `json:"Tty"`
		} `json:"Config"`
	}

	if err := json.NewDecoder(body).Decode(&raw); err != nil {
		return ContainerDetail{}, fmt.Errorf("could not decode the docker container details for %q: %w", ref, err)
	}

	return ContainerDetail{
		ID:      raw.ID,
		Name:    strings.TrimPrefix(raw.Name, "/"),
		Image:   raw.Config.Image,
		State:   raw.State.Status,
		Running: raw.State.Running,
		TTY:     raw.Config.Tty,
	}, nil
}

// Logs starts a log stream and returns its body. The caller is responsible for
// closing it. A container that is not running still yields its stored logs;
// with Follow the stream simply ends when there is nothing more to send.
func (c *Client) Logs(ctx context.Context, ref string, opts LogOptions) (io.ReadCloser, error) {
	if !opts.Stdout && !opts.Stderr {
		opts.Stdout = true
		opts.Stderr = true
	}

	path := "/containers/" + url.PathEscape(ref) + "/logs?" + opts.query().Encode()

	return c.get(ctx, path)
}

// get performs the request and returns the body of a 2xx answer. Connect
// failures are turned into the message docker users know, with the host name,
// because "dial unix /var/run/docker.sock: no such file" alone reads like a
// Logdy bug.
func (c *Client) get(ctx context.Context, path string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.host.URL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "logdy")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot connect to the docker daemon at %s: %w", c.host.Raw, err)
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		defer resp.Body.Close()

		msg := dockerErrorMessage(resp.Body)
		return nil, &APIError{StatusCode: resp.StatusCode, Message: msg}
	}

	return resp.Body, nil
}

// dockerErrorMessage extracts Docker's {"message": "..."} body, falling back to
// a readable status line when the body is not JSON.
func dockerErrorMessage(body io.Reader) string {
	raw, err := io.ReadAll(io.LimitReader(body, 4096))
	if err != nil || len(raw) == 0 {
		return ""
	}

	var parsed struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &parsed); err == nil && parsed.Message != "" {
		return parsed.Message
	}

	return strings.TrimSpace(string(raw))
}

// CloseIdleConnections releases the keep-alive connections the client holds.
func (c *Client) CloseIdleConnections() {
	c.http.CloseIdleConnections()
}
