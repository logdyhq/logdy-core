// Command genlogs writes random log lines, for developing and demoing the UI
// without needing a real service.
//
//	go run ./tools/genlogs -out .dev/app.log -lines 200
//	go run ./tools/genlogs -out .dev/app.log -lines 0 -per-second 5
//
// The output is either JSON documents (the shape the UI renders columns from) or
// plain lines, and it is deterministic for a given -seed.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

type record struct {
	Time       time.Time `json:"time"`
	Level      string    `json:"level"`
	Service    string    `json:"service"`
	Method     string    `json:"method"`
	Path       string    `json:"path"`
	Status     int       `json:"status"`
	DurationMs int       `json:"duration_ms"`
	UserID     string    `json:"user_id"`
	RequestID  string    `json:"request_id"`
	Message    string    `json:"message"`
}

var (
	levels   = []string{"info", "info", "info", "info", "warn", "warn", "error"}
	services = []string{"api", "auth", "billing", "search", "worker"}
	methods  = []string{"GET", "GET", "GET", "POST", "POST", "PUT", "DELETE"}
	paths    = []string{"/api/orders", "/api/orders/:id", "/api/users/:id", "/api/search", "/login", "/checkout", "/health"}
	statuses = []int{200, 200, 201, 204, 304, 400, 404, 429, 500, 502}
	messages = []string{
		"request completed",
		"cache hit",
		"cache miss",
		"order created",
		"session refreshed",
		"payment accepted",
		"upstream timeout",
		"connection reset by peer",
		"retrying after failure",
		"rate limit reached",
	}
)

type generator struct {
	rnd *rand.Rand
	now func() time.Time
}

func newGenerator(seed int64) *generator {
	return &generator{rnd: rand.New(rand.NewSource(seed)), now: time.Now}
}

func (g *generator) pick(values []string) string {
	return values[g.rnd.Intn(len(values))]
}

func (g *generator) next() record {
	level := g.pick(levels)

	status := statuses[g.rnd.Intn(len(statuses))]
	if level == "error" {
		status = statuses[8+int(g.rnd.Intn(2))] // 500 or 502
	}

	message := g.pick(messages)
	if level == "error" {
		message = messages[6+int(g.rnd.Intn(2))] // timeout or reset
	} else if level == "warn" {
		message = messages[8]
	}

	return record{
		Time:       g.now().UTC(),
		Level:      level,
		Service:    g.pick(services),
		Method:     g.pick(methods),
		Path:       g.pick(paths),
		Status:     status,
		DurationMs: g.rnd.Intn(800),
		UserID:     fmt.Sprintf("u_%04d", g.rnd.Intn(5000)),
		RequestID:  fmt.Sprintf("req_%06x", g.rnd.Intn(1<<24)),
		Message:    message,
	}
}

func (g *generator) jsonLine() string {
	body, err := json.Marshal(g.next())
	if err != nil {
		panic(err) // the record only contains marshallable fields
	}

	return string(body)
}

func (g *generator) textLine() string {
	r := g.next()

	return fmt.Sprintf("%s %-5s [%s] %s %s %d %dms user=%s req=%s %q",
		r.Time.Format(time.RFC3339Nano), strings.ToUpper(r.Level), r.Service,
		r.Method, r.Path, r.Status, r.DurationMs, r.UserID, r.RequestID, r.Message)
}

// line renders one line in the requested format. "mixed" alternates between the
// two, which is a good way to check that text and JSON lines coexist.
func (g *generator) line(format string, index int) string {
	switch format {
	case "text":
		return g.textLine()
	case "mixed":
		if index%2 == 0 {
			return g.jsonLine()
		}
		return g.textLine()
	default:
		return g.jsonLine()
	}
}

func writeLines(w io.Writer, g *generator, count int, format string, start int) (int, error) {
	for i := 0; i < count; i++ {
		if _, err := fmt.Fprintln(w, g.line(format, start+i)); err != nil {
			return i, err
		}
	}

	return count, nil
}

// stream keeps writing until stop is closed, at the requested rate.
func stream(w io.Writer, g *generator, format string, perSecond int, stop <-chan struct{}, start int) error {
	if perSecond <= 0 {
		return nil
	}

	ticker := time.NewTicker(time.Second / time.Duration(perSecond))
	defer ticker.Stop()

	for i := start; ; i++ {
		select {
		case <-stop:
			return nil
		case <-ticker.C:
			if _, err := fmt.Fprintln(w, g.line(format, i)); err != nil {
				return err
			}
		}
	}
}

// run is main without the process: it takes arguments and writers so the flag
// handling, the file handling and the streaming loop are testable.
func run(args []string, stdout, stderr io.Writer, stop <-chan struct{}) int {
	flags := flag.NewFlagSet("genlogs", flag.ContinueOnError)
	flags.SetOutput(stderr)

	out := flags.String("out", "-", "file to write to, or - for stdout")
	lines := flags.Int("lines", 200, "how many lines to write immediately")
	perSecond := flags.Int("per-second", 0, "after the initial lines, keep appending this many lines per second (0 = exit)")
	format := flags.String("format", "json", "line format: json, text or mixed")
	seed := flags.Int64("seed", time.Now().UnixNano(), "seed for the random generator")

	if err := flags.Parse(args); err != nil {
		return 2
	}

	var w io.Writer = stdout
	if *out != "-" {
		file, err := os.OpenFile(*out, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintln(stderr, "cannot open output file:", err)
			return 1
		}
		defer file.Close()

		w = file
	}

	g := newGenerator(*seed)

	if _, err := writeLines(w, g, *lines, *format, 0); err != nil {
		fmt.Fprintln(stderr, "cannot write line:", err)
		return 1
	}

	if *perSecond <= 0 {
		return 0
	}

	if err := stream(w, g, *format, *perSecond, stop, *lines); err != nil {
		fmt.Fprintln(stderr, "cannot write line:", err)
		return 1
	}

	return 0
}

func main() {
	stop := make(chan struct{})
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-signals
		close(stop)
	}()

	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, stop))
}
