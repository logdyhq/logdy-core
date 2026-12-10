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
	"sort"
	"strconv"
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
	// spread, when positive, backdates the generated lines over that window and
	// marks every JSON line with its timestamp (see modes.TimestampField). The
	// process stamps records with their arrival time, which would make a seeded
	// dataset look like it happened in the second it was read.
	spread time.Duration
}

// peakWindows are the busy stretches inside the spread window: a bad deploy, a
// retry storm, an outage and a busy morning. A quarter of the lines land in them.
var peakWindows = []struct {
	start  time.Duration // how far back the window opens
	length time.Duration
}{
	{start: 53 * 24 * time.Hour, length: 6 * time.Hour},
	{start: 38 * 24 * time.Hour, length: 3 * time.Hour},
	{start: 22 * 24 * time.Hour, length: 10 * time.Hour},
	{start: 7 * 24 * time.Hour, length: 2 * time.Hour},
}

func newGenerator(seed int64) *generator {
	return &generator{rnd: rand.New(rand.NewSource(seed)), now: time.Now}
}

// timestampFor decides when line `index` of `total` happened.
//
// With no spread it is simply "now". With a spread, a quarter of the lines fall
// into one of the peak windows and the rest is spread evenly, which gives the
// timeline a shape instead of a flat block.
func (g *generator) timestampFor(index, total int) time.Time {
	if g.spread <= 0 {
		return g.now().UTC()
	}

	end := g.now().UTC()
	start := end.Add(-g.spread)

	if index%4 == 0 {
		peak := peakWindows[g.rnd.Intn(len(peakWindows))]
		peakStart := end.Add(-peak.start)

		return peakStart.Add(time.Duration(g.rnd.Int63n(int64(peak.length))))
	}

	offset := time.Duration(0)
	if total > 1 {
		offset = time.Duration(g.rnd.Int63n(int64(g.spread)))
	}

	return start.Add(offset)
}

// schedule builds the timestamps of a backdated batch, in order.
//
// A generated feed has to look like a feed: line N must not be older than line
// N-1, or the buffer's arrival order and the events' order disagree and every
// view that assumes "newest rows are the newest events" shows a shuffled table.
// The peaks are generated first, then sorted in with the baseline traffic, so the
// incidents are contiguous busy stretches rather than scattered lines.
func (g *generator) schedule(count int) []time.Time {
	stamps := make([]time.Time, count)

	for i := 0; i < count; i++ {
		stamps[i] = g.timestampFor(i, count)
	}

	sort.Slice(stamps, func(a, b int) bool { return stamps[a].Before(stamps[b]) })

	return stamps
}

func (g *generator) pick(values []string) string {
	return values[g.rnd.Intn(len(values))]
}

func (g *generator) next() record {
	return g.nextAt(g.now().UTC())
}

func (g *generator) nextAt(ts time.Time) record {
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
		Time:       ts,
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
	return g.jsonLineAt(g.now().UTC())
}

func (g *generator) jsonLineAt(ts time.Time) string {
	entry := g.nextAt(ts)

	var body []byte
	var err error

	if g.spread > 0 {
		// The timestamp the process should use is explicit and separate from the
		// log's own fields.
		payload := struct {
			record
			LogdyTs int64 `json:"_logdy_ts"`
		}{record: entry, LogdyTs: ts.UnixMilli()}

		body, err = json.Marshal(payload)
	} else {
		body, err = json.Marshal(entry)
	}

	if err != nil {
		panic(err) // the record only contains marshallable fields
	}

	return string(body)
}

func (g *generator) textLine() string {
	return g.textLineAt(g.now().UTC())
}

func (g *generator) textLineAt(ts time.Time) string {
	r := g.nextAt(ts)

	return fmt.Sprintf("%s %-5s [%s] %s %s %d %dms user=%s req=%s %q",
		r.Time.Format(time.RFC3339Nano), strings.ToUpper(r.Level), r.Service,
		r.Method, r.Path, r.Status, r.DurationMs, r.UserID, r.RequestID, r.Message)
}

// line renders one line in the requested format. "mixed" alternates between the
// two, which is a good way to check that text and JSON lines coexist.
func (g *generator) line(format string, index int) string {
	return g.lineAt(format, index, g.now().UTC())
}

func (g *generator) lineAt(format string, index int, ts time.Time) string {
	switch format {
	case "text":
		return g.textLineAt(ts)
	case "mixed":
		if index%2 == 0 {
			return g.jsonLineAt(ts)
		}
		return g.textLineAt(ts)
	default:
		return g.jsonLineAt(ts)
	}
}

// parseSpread reads a window like "60d", "1440h" or "90m".
func parseSpread(raw string) (time.Duration, error) {
	value := strings.TrimSpace(strings.ToLower(raw))
	if value == "" {
		return 0, fmt.Errorf("empty duration")
	}

	if strings.HasSuffix(value, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(value, "d"))
		if err != nil || days <= 0 {
			return 0, fmt.Errorf("%q is not a number of days", raw)
		}

		return time.Duration(days) * 24 * time.Hour, nil
	}

	window, err := time.ParseDuration(value)
	if err != nil || window <= 0 {
		return 0, fmt.Errorf("%q is not a duration like 60d or 1440h", raw)
	}

	return window, nil
}

func writeLines(w io.Writer, g *generator, count int, format string, start int) (int, error) {
	schedule := g.schedule(count)

	for i := 0; i < count; i++ {
		if _, err := fmt.Fprintln(w, g.lineAt(format, start+i, schedule[i])); err != nil {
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
	spread := flags.String("spread", "", "spread the lines over the past <duration> (60d, 1440h) and backdate them with _logdy_ts")
	perSecond := flags.Int("per-second", 0, "after the initial lines, keep appending this many lines per second (0 = exit)")
	format := flags.String("format", "json", "line format: json, text or mixed")
	seed := flags.Int64("seed", time.Now().UnixNano(), "seed for the random generator")

	if err := flags.Parse(args); err != nil {
		return 2
	}

	g := newGenerator(*seed)

	if *spread != "" {
		window, err := parseSpread(*spread)
		if err != nil {
			fmt.Fprintln(stderr, "invalid spread:", err)
			return 2
		}

		g.spread = window

		if *format != "json" {
			// text lines have nowhere to carry the timestamp the process should use
			fmt.Fprintln(stderr, "spread needs json lines, switching format to json")
			*format = "json"
		}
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
