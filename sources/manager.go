package sources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/logdyhq/logdy-core/contentstore"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/modes"
	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
)

// AttachmentInfo is what the API and UI show about one attached source.
type AttachmentInfo struct {
	Source      string   `json:"source"`
	Description string   `json:"description"`
	ReadType    string   `json:"read_type"`
	Paths       []string `json:"paths,omitempty"`
	// Items are the loaded item ids (files/units); empty means the whole
	// source is loaded.
	Items     []string  `json:"items,omitempty"`
	StartedAt time.Time `json:"started_at"`
	Lines     uint64    `json:"lines"`
	// TotalLines is how many lines the loaded files hold in all (counted at
	// attach): the panel shows "loaded N of M" against it.
	TotalLines uint64 `json:"total_lines,omitempty"`
	// Follow is false for a snapshot load ("load" without "and tail");
	// Done marks such a load that has finished reading.
	Follow bool `json:"follow"`
	Done   bool `json:"done"`
}

// Manager owns the detected sources and the running attachments of a `logdy
// service` process: it resolves descriptors, runs readers and stamps every
// record with the source's labels before it enters the message channel.
type Manager struct {
	ch   chan models.Message
	reg  *Registry
	mu   sync.Mutex
	runs map[string]*run
	// fields is the per-(source, item) field inventory, kept across
	// detach/attach so "what fields does this file carry" is answerable
	// before (and after) anything is loaded.
	fieldsMu sync.Mutex
	fields   map[string]*fieldIndex

	// Sources, when set, pins the tailed files so rows reference their bytes
	// in place instead of a copy in the body store.
	Sources *contentstore.Sources
}

// run is one attached source: its cancellation, the paths it follows, the
// compiled parser and labeler, and a counter of lines produced.
type run struct {
	desc   *Descriptor
	cancel context.CancelFunc
	// pathsMu guards paths: the push listener fills it in after start, while
	// info() reads it from API calls.
	pathsMu sync.RWMutex
	paths   []string
	// units restricts a journal read to the picked systemd units ("" = all)
	units []string
	// items are the loaded item ids; empty means the whole source
	items []string
	// fullRead loads the existing content before following. Whole-source
	// attach honours the descriptor; a picked item list always loads what is
	// there (the source limits cap it) — "the files I select" means their
	// lines, not just their future ones.
	fullRead bool
	// tailLines, when set, starts the existing files at the last N lines
	// instead of the first byte or EOF.
	tailLines int64
	started   time.Time
	lines     atomic.Uint64
	// totalLines is the counted size of the loaded files, filled in beside
	// the reader so the panel can say how much of a file has been loaded.
	totalLines atomic.Uint64
	// follow keeps reading new lines after the load; done marks a snapshot
	// load that has finished.
	follow bool
	done   atomic.Bool
	// ingest tracks each file's read so the log can say which file was
	// ingested, how many lines it brought and how long it took.
	ingestMu  sync.Mutex
	ingest    map[string]*fileIngest
	reclaimed atomic.Bool

	parser  LineParser
	labeler *Labeler
	fileRe  *regexp.Regexp
	// jsonFast is the wanted-fields JSON ingest path (nil for other parse
	// types): the labels, the timestamp and the origin without the full field
	// map, which only the field inventory's sample needs.
	jsonFast *jsonFast
}

// NewManager builds a manager over a registry. The channel is the same one
// every other logdy mode feeds (http.Ch), so sources mix freely with piped
// stdin and the docker integration.
func NewManager(ch chan models.Message, reg *Registry) *Manager {
	return &Manager{ch: ch, reg: reg, runs: map[string]*run{}, fields: map[string]*fieldIndex{}}
}

// countFileLines counts the newline-terminated lines of a file: the total a
// load's progress is measured against.
func countFileLines(path string) uint64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()

	buf := make([]byte, 64*1024)
	var lines uint64
	var tail bool
	for {
		n, err := f.Read(buf)
		for _, b := range buf[:n] {
			if b == '\n' {
				lines++
				tail = false
			} else {
				tail = true
			}
		}
		if err != nil {
			break
		}
	}
	if tail {
		lines++
	}
	return lines
}

// fileIngest is one file's read, for the ingestion log.
type fileIngest struct {
	lines    int
	started  time.Time
	lastLine time.Time
	reported bool
}

// noteIngested records one line of a file and announces the file the first
// time it is seen.
func (r *run) noteIngested(path string) {
	if path == "" {
		return
	}

	r.ingestMu.Lock()
	defer r.ingestMu.Unlock()

	if r.ingest == nil {
		r.ingest = map[string]*fileIngest{}
	}
	f, ok := r.ingest[path]
	if !ok {
		f = &fileIngest{started: time.Now()}
		r.ingest[path] = f
		utils.Logger.WithFields(logrus.Fields{
			"file": path, "source": r.desc.Source,
		}).Info("ingesting file")
	}
	f.lines++
	f.lastLine = time.Now()
}

// reportIngested logs the files whose lines stopped arriving — their initial
// read drained — with how much they brought and how long it took. force
// reports everything left (a snapshot load that has finished).
// reclaimAfterLoad returns the pages a big load churned. The pipeline
// allocates several KB per line; without this the process keeps the whole
// churn resident and "36 MB of data" sits next to a 600 MB RSS.
var reclaimAfterLoad = func() {
	debug.FreeOSMemory()
}

func (r *run) reportIngested(force bool) {
	r.ingestMu.Lock()
	defer r.ingestMu.Unlock()

	now := time.Now()
	allReported := true
	for path, f := range r.ingest {
		if f.reported || f.lines == 0 {
			continue
		}
		if !force && now.Sub(f.lastLine) < time.Second {
			allReported = false
			continue
		}
		f.reported = true
		utils.Logger.WithFields(logrus.Fields{
			"file":   path,
			"source": r.desc.Source,
			"lines":  f.lines,
			"took":   now.Sub(f.started).Round(time.Millisecond).String(),
		}).Info("ingested file")
	}

	// a finished load frees its churn once, when the last file reports
	if allReported && len(r.ingest) > 0 && !r.reclaimed.Swap(true) {
		go reclaimAfterLoad()
	}
}

// LoadProgress is the aggregate of every attachment's backfill: how many
// lines were read against the counted totals, and whether any load is still
// running. The UI shows it as the "loading sources" operation.
type LoadProgress struct {
	Lines   uint64 `json:"lines"`
	Total   uint64 `json:"total"`
	Loading bool   `json:"loading"`
}

// LoadProgress reports the aggregate load state across attachments.
func (m *Manager) LoadProgress() LoadProgress {
	m.mu.Lock()
	runs := make([]*run, 0, len(m.runs))
	for _, r := range m.runs {
		runs = append(runs, r)
	}
	m.mu.Unlock()

	var progress LoadProgress
	for _, r := range runs {
		lines := r.lines.Load()
		total := r.totalLines.Load()
		progress.Lines += lines
		progress.Total += total

		backfilling := total > 0 && lines < total
		snapshotDraining := !r.follow && !r.done.Load()
		if backfilling || snapshotDraining {
			progress.Loading = true
		}
	}
	return progress
}

// fieldKey identifies an inventory: source plus the concrete item (file path
// or systemd unit); "" means the source as a whole.
func fieldKey(source, item string) string {
	return source + "\x00" + item
}

// observeFields feeds one parsed record into the inventory of its
// (source, item): the file path for tailed files, the unit for journal
// records, the bare source for everything else.
func (m *Manager) observeFields(source, item string, fields map[string]string) {
	m.fieldsMu.Lock()
	defer m.fieldsMu.Unlock()

	key := fieldKey(source, item)
	index, ok := m.fields[key]
	if !ok {
		index = newFieldIndex()
		m.fields[key] = index
	}
	index.observe(fields)
}

// FieldStats returns the field inventory of one (source, item) pair, or of
// the whole source when item is empty — the map of every field the parser
// has seen there, with presence, kind and samples.
//
// The inventory is sampled: the JSON ingest observes every record of the
// first few hundred and one in sixty-four after that, so the counts are the
// observed records' counts, not every record's.
func (m *Manager) FieldStats(source, item string) FieldStats {
	m.fieldsMu.Lock()
	defer m.fieldsMu.Unlock()

	merged := FieldStats{}
	seen := map[string]int{} // path -> index in merged.Fields
	for key, index := range m.fields {
		parts := strings.SplitN(key, "\x00", 2)
		if parts[0] != source || (item != "" && parts[1] != item) {
			continue
		}
		snap := index.snapshot()
		merged.Records += snap.Records
		for _, f := range snap.Fields {
			if i, ok := seen[f.Path]; ok {
				merged.Fields[i].Count += f.Count
				if merged.Fields[i].Kind != f.Kind {
					merged.Fields[i].Kind = "mixed"
				}
				for _, sample := range f.Samples {
					if len(merged.Fields[i].Samples) >= fieldSampleCap {
						break
					}
					if !containsString(merged.Fields[i].Samples, sample) {
						merged.Fields[i].Samples = append(merged.Fields[i].Samples, sample)
					}
				}
				if f.Distinct > merged.Fields[i].Distinct {
					merged.Fields[i].Distinct = f.Distinct
				}
				continue
			}
			seen[f.Path] = len(merged.Fields)
			merged.Fields = append(merged.Fields, f)
		}
	}

	sort.Slice(merged.Fields, func(i, j int) bool {
		if merged.Fields[i].Count != merged.Fields[j].Count {
			return merged.Fields[i].Count > merged.Fields[j].Count
		}
		return merged.Fields[i].Path < merged.Fields[j].Path
	})
	return merged
}

// Registry exposes the loaded descriptors.
func (m *Manager) Registry() *Registry { return m.reg }

// Detect runs detection for every descriptor in the registry.
func (m *Manager) Detect() []Detection {
	return DetectAll(m.reg.Descriptors())
}

// Attach starts reading a whole source and keeps following it. AttachItems
// restricts the read to the picked items (files, units); follow=false loads
// what is there and stops — a snapshot.
func (m *Manager) Attach(source string) (*AttachmentInfo, error) {
	return m.AttachItems(source, nil, true)
}

// AttachOptions are the per-attach choices the UI and the API offer.
type AttachOptions struct {
	// Follow keeps reading new lines after the load (false: a snapshot).
	Follow bool
	// TailLines loads only the last N lines of each existing file, or the last
	// N entries of the journal (0 = all of it, the descriptor's and the pick's
	// default).
	TailLines int64
}

// AttachItems starts reading a source restricted to the given item ids
// (as listed by Items); an empty list loads the whole source. Resolution runs
// once, at attach time — config introspection forks processes and must never
// sit in a hot loop.
func (m *Manager) AttachItems(source string, ids []string, follow bool) (*AttachmentInfo, error) {
	return m.AttachWithOptions(source, ids, AttachOptions{Follow: follow})
}

// AttachWithOptions is AttachItems with the per-attach choices.
func (m *Manager) AttachWithOptions(source string, ids []string, opts AttachOptions) (*AttachmentInfo, error) {
	if opts.TailLines < 0 {
		return nil, fmt.Errorf("tail_lines must not be negative")
	}

	follow := opts.Follow
	d, ok := m.reg.Get(source)
	if !ok {
		return nil, fmt.Errorf("unknown source %q", source)
	}

	if len(ids) > 0 {
		// A pick may only name items the source's own detection lists. The ids
		// come from the client, so accepting an arbitrary path here would turn
		// the attach API into a file read of anything the process can open.
		allowed := map[string]bool{}
		for _, det := range DetectAll([]*Descriptor{d}) {
			for _, item := range det.Items {
				allowed[item.ID] = true
			}
		}
		for _, id := range ids {
			if !allowed[id] {
				return nil, fmt.Errorf("unknown item %q for source %q", id, source)
			}
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if r, exists := m.runs[source]; exists {
		info := r.info()
		return &info, fmt.Errorf("source %q is already attached", source)
	}

	paths := Resolve(d)
	seen := map[string]bool{}
	for _, p := range paths {
		seen[p] = true
	}
	for _, p := range d.Read.Paths {
		p = expandPath(p)
		if p != "" && !strings.Contains(p, "${") && !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}

	units := []string{}
	if len(ids) > 0 {
		// a picked subset: files come from the pick itself, units from the
		// unit ids in the pick
		picked := []string{}
		for _, id := range ids {
			if strings.Contains(id, "/") {
				picked = append(picked, id) // a path: a file item
			} else {
				units = append(units, id) // no path separator: a unit id
			}
		}
		if d.Read.Type == ReadTail {
			paths = picked
		}
	}

	if d.Read.Type == ReadTail && len(ids) > 0 {
		// a picked item comes from the listing, so it must exist: tailing a
		// typo would silently read nothing forever
		missing := []string{}
		for _, p := range paths {
			if _, err := os.Stat(p); err != nil {
				missing = append(missing, p)
			}
		}
		if len(missing) > 0 {
			return nil, fmt.Errorf("source %q: no such file: %s", source, strings.Join(missing, ", "))
		}
	}
	if d.Read.Type == ReadTail && len(paths) == 0 {
		return nil, fmt.Errorf("source %q resolved no log paths (check permissions or override the descriptor)", source)
	}
	if d.Read.Type == ReadJournal && len(ids) > 0 && len(units) == 0 {
		return nil, fmt.Errorf("source %q: none of the picked items is a unit", source)
	}

	ctx, cancel := context.WithCancel(context.Background())
	r := &run{
		desc:      d,
		cancel:    cancel,
		paths:     paths,
		units:     units,
		items:     ids,
		fullRead:  opts.TailLines == 0 && (d.Read.FullRead || len(ids) > 0 || !follow),
		tailLines: opts.TailLines,
		follow:    follow,
		started:   time.Now(),
	}

	parser, perr := ParseWith(d.Parse)
	if perr != nil {
		// Validation catches this at load time; fall back to raw output.
		utils.Logger.WithFields(logrus.Fields{"source": d.Source, "error": perr.Error()}).
			Warn("Parser unavailable, producing raw lines")
		parser = func(string) ParsedLine { return ParsedLine{} }
	}
	r.parser = parser
	r.labeler = NewLabeler(d.Map)
	if d.Parse.Type == ParseJSON {
		r.jsonFast = newJSONFast(d)
	}
	if d.Parse.FilePattern != "" {
		if re, reErr := regexp.Compile(d.Parse.FilePattern); reErr == nil {
			r.fileRe = re
		}
	}
	if d.Read.Type == ReadTail && len(paths) > 0 {
		// Counting the files' lines beside the reader is what lets the panel
		// say "loaded 68,000 of 132,000 lines" while the load runs.
		go func(counted []string, target *run) {
			var total uint64
			for _, path := range counted {
				total += countFileLines(path)
			}
			target.totalLines.Store(total)
		}(append([]string(nil), paths...), r)
	}

	m.runs[source] = r

	switch d.Read.Type {
	case ReadTail:
		go r.tailLoop(ctx, m)
	case ReadJournal:
		go r.journalLoop(ctx, m)
	case ReadExec:
		go r.execLoop(ctx, m)
	case ReadStream:
		// Stream sources are owned by their runtime integration (the docker
		// source registers itself on the http config); the registry detects
		// and reports them but does not duplicate the stream.
		delete(m.runs, source)
		cancel()
		return nil, fmt.Errorf("source %q is a stream source; attach it through its runtime integration", source)
	case ReadPush:
		go r.pushLoop(ctx, m)
	default:
		delete(m.runs, source)
		cancel()
		return nil, fmt.Errorf("source %q has unsupported read type %q", source, d.Read.Type)
	}

	info := r.info()
	return &info, nil
}

// Detach stops a running source. Lines already produced stay in the buffer.
// DetachAll stops every attached source: a load from scratch starts with
// nothing attached.
func (m *Manager) DetachAll() {
	m.mu.Lock()
	names := make([]string, 0, len(m.runs))
	for name := range m.runs {
		names = append(names, name)
	}
	m.mu.Unlock()

	for _, name := range names {
		m.Detach(name)
	}
}

func (m *Manager) Detach(source string) bool {
	m.mu.Lock()
	r, ok := m.runs[source]
	if ok {
		delete(m.runs, source)
	}
	m.mu.Unlock()
	if ok {
		r.cancel()
		utils.Logger.WithFields(logrus.Fields{"source": source}).Info("Stopped reading source")
	}
	return ok
}

// Attachments lists the running sources.
func (m *Manager) Attachments() []AttachmentInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AttachmentInfo, 0, len(m.runs))
	for _, r := range m.runs {
		out = append(out, r.info())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Source < out[j].Source })
	return out
}

// Attached reports whether a source is currently attached.
func (m *Manager) Attached(source string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.runs[source]
	return ok
}

// Close detaches everything.
func (m *Manager) Close() {
	m.mu.Lock()
	sources := make([]string, 0, len(m.runs))
	for s := range m.runs {
		sources = append(sources, s)
	}
	m.mu.Unlock()
	for _, s := range sources {
		m.Detach(s)
	}
}

func (r *run) info() AttachmentInfo {
	r.pathsMu.RLock()
	paths := r.paths
	r.pathsMu.RUnlock()
	return AttachmentInfo{
		Source:      r.desc.Source,
		Description: r.desc.Description,
		ReadType:    string(r.desc.Read.Type),
		Paths:       paths,
		Items:       r.items,
		StartedAt:   r.started,
		Lines:       r.lines.Load(),
		TotalLines:  r.totalLines.Load(),
		Follow:      r.follow,
		Done:        r.done.Load(),
	}
}

// lineEvent is what a reader hands to the manager: the raw line plus where and
// when it was read, and any fields the reader itself extracted (journal
// entries carry unit/priority metadata outside the message text). Parsing,
// labelling and producing stay in one place.
type lineEvent struct {
	raw  string
	path string
	// srcRef is the line's byte region in its pinned source file; the zero
	// ref means the body gets a copy in the store.
	srcRef models.ContentRef
	ts     time.Time
	tsOK   bool
	fields map[string]string
}

// handleLine parses one raw line, stamps the source's labels and pushes the
// record into the message channel. It is the single funnel every reader type
// goes through — the plan's "same pipeline, new readers" rule.
func (r *run) handleLine(m *Manager, ev lineEvent) {
	if r.jsonFast != nil && len(ev.fields) == 0 {
		r.handleJSONLine(m, ev)
		return
	}
	parsedReleased := false
	releaseParsed := func() {}
	parsed := r.parser(ev.raw)
	if parsed.Free != nil {
		releaseParsed = func() { parsed.Free(parsed.Fields) }
		defer func() {
			if !parsedReleased {
				parsedReleased = true
				releaseParsed()
			}
		}()
	}
	content := parsed.Content
	if content == "" {
		content = ev.raw
	}

	// Reader-extracted fields (journal metadata) merge under the parsed ones.
	if len(ev.fields) > 0 {
		merged := map[string]string{}
		for k, v := range ev.fields {
			merged[k] = v
		}
		for k, v := range parsed.Fields {
			merged[k] = v
		}
		parsed.Fields = merged
	}

	// Filename-derived fields (pm2 app names, k8s pod metadata) merge last;
	// an explicit field from the line wins over the filename.
	if ev.path != "" && r.fileRe != nil {
		if m := r.fileRe.FindStringSubmatch(filepath.Base(ev.path)); m != nil {
			if parsed.Fields == nil {
				parsed.Fields = map[string]string{}
			}
			for i, name := range r.fileRe.SubexpNames() {
				if i > 0 && name != "" && parsed.Fields[name] == "" {
					parsed.Fields[name] = m[i]
				}
			}
		}
	}

	ts := time.Now()
	if ev.tsOK {
		ts = ev.ts
	}
	if parsed.TsOK {
		ts = parsed.Ts
	}

	// the field inventory is built from what the parser produced (the same
	// shape the labels use): per file for tailed sources, per unit for the
	// journal, per source otherwise
	item := ev.path
	if item == "" {
		item = parsed.Fields["_SYSTEMD_UNIT"]
	}
	m.observeFields(r.desc.Source, item, parsed.Fields)

	labs := r.labeler.Labels(parsed.Fields)
	origin := labs.Origin(ev.path)
	// Journal lines carry container metadata when the docker journald log
	// driver is in use; keep it so the container facet keeps working.
	if v := parsed.Fields["CONTAINER_NAME"]; v != "" {
		origin.Container = v
	}
	if v := parsed.Fields["CONTAINER_ID"]; v != "" {
		origin.ContainerId = v
	}

	r.lines.Add(1)
	r.noteIngested(ev.path)
	srcRef := models.ContentRef{}
	if ev.srcRef.Seg != 0 && parsed.Content == "" && (modes.DisableANSICodeStripping || !strings.ContainsRune(ev.raw, 0x1b)) {
		// the line is exactly its source bytes: read it in place
		srcRef = ev.srcRef
	} else if ev.srcRef.Seg != 0 {
		// not referenced (the pipeline rewrote the line): the emitted
		// reference goes back now — the body copy covers it
		m.Sources.Release(uint32(-int(ev.srcRef.Seg)))
	}
	modes.ProduceMessageParsedLine(m.ch, content, LogType(labs.Level), origin, ts, srcRef)
}

// tailLoop follows the source's files with the hardened tailer.
func (r *run) tailLoop(ctx context.Context, m *Manager) {
	opts := TailOptions{FullRead: r.fullRead, TailLines: r.tailLines, NoFollow: !r.follow, Pins: m.Sources}
	// the ingestion log: report each file as its initial read drains
	reporter := time.NewTicker(500 * time.Millisecond)
	go func() {
		defer reporter.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-reporter.C:
				r.reportIngested(false)
			}
		}
	}()

	err := TailFiles(ctx, r.paths, opts, func(line, path string, ref models.ContentRef) {
		r.handleLine(m, lineEvent{raw: line, path: path, srcRef: ref})
	})
	if !r.follow {
		r.done.Store(true)
		r.reportIngested(true)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		utils.Logger.WithFields(logrus.Fields{"source": r.desc.Source, "error": err.Error()}).
			Error("Tail reader stopped")
	}
}

// journalLoop follows systemd-journald via `journalctl -f -o json`. The
// decision record: exec first (ships fast, works everywhere journald exists),
// the native /run/systemd/journal/socket reader can replace it later without
// touching this manager.
func (r *run) journalLoop(ctx context.Context, m *Manager) {
	r.commandLoop(ctx, m, "journalctl", r.journalArgs(), journalLine)
}

// journalArgs are the journalctl arguments of this run.
func (r *run) journalArgs() []string {
	entries := "0"
	switch {
	case r.fullRead:
		entries = "all"
	case r.tailLines > 0:
		entries = strconv.FormatInt(r.tailLines, 10)
	}

	// -n reads its value from the argument right after it. Without --all,
	// journalctl replaces a value longer than 4096 bytes with null.
	args := []string{"-o", "json", "--no-pager", "--all", "-n", entries}
	if r.follow {
		args = append(args, "-f")
	}
	if u := r.desc.Read.Unit; u != "" {
		args = append(args, "-u", u)
	}
	for _, u := range r.units {
		args = append(args, "-u", u)
	}
	return args
}

// execLoop forks the descriptor's command and reads its stdout.
func (r *run) execLoop(ctx context.Context, m *Manager) {
	var cmd *exec.Cmd
	if isWindows() {
		cmd = exec.CommandContext(ctx, "cmd", "/c", r.desc.Read.Cmd)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", r.desc.Read.Cmd)
	}
	r.commandStream(ctx, m, cmd, func(line string) lineEvent {
		return lineEvent{raw: line}
	})
}

// pushLoop starts the descriptor's push protocol (syslog, OTLP) and feeds
// every received record into the manager until the source is detached.
func (r *run) pushLoop(ctx context.Context, m *Manager) {
	addr := r.desc.Read.PushAddr
	if addr == "" {
		switch r.desc.Read.Push {
		case "syslog":
			addr = DefaultSyslogAddr
		case "otlp":
			addr = DefaultOTLPAddr
		}
	}

	bound, err := startPushListener(ctx, r.desc.Read.Push, addr, func(line string) {
		r.handleLine(m, lineEvent{raw: line})
	})
	if err != nil {
		utils.Logger.WithFields(logrus.Fields{"source": r.desc.Source, "error": err.Error()}).
			Error("Starting push listener failed")
		m.Detach(r.desc.Source)
		return
	}
	r.pathsMu.Lock()
	r.paths = []string{r.desc.Read.Push + " " + bound}
	r.pathsMu.Unlock()
	<-ctx.Done()
}

// commandLoop forks a command and converts each output line with adapt.
func (r *run) commandLoop(ctx context.Context, m *Manager, name string, args []string, adapt func(string) lineEvent) {
	cmd := exec.CommandContext(ctx, name, args...)
	r.commandStream(ctx, m, cmd, adapt)
}

// commandStream runs a command and feeds every stdout line through adapt into
// the manager until the command exits or ctx is cancelled.
func (r *run) commandStream(ctx context.Context, m *Manager, cmd *exec.Cmd, adapt func(string) lineEvent) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		utils.Logger.WithFields(logrus.Fields{"source": r.desc.Source, "error": err.Error()}).
			Error("Starting reader command failed")
		return
	}
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		utils.Logger.WithFields(logrus.Fields{"source": r.desc.Source, "cmd": cmd.String(), "error": err.Error()}).
			Error("Starting reader command failed")
		return
	}

	err = modes.ReadLines(stdout, func(line string) {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			return
		}
		r.handleLine(m, adapt(line))
	})
	if err != nil {
		utils.Logger.WithFields(logrus.Fields{"source": r.desc.Source, "error": err.Error()}).
			Warn("Reader command output error")
	}
	// A command that exits on its own (journalctl dying with journald, for
	// example) is logged; reconnection policy belongs to the service layer.
	if err := cmd.Wait(); err != nil && ctx.Err() == nil {
		utils.Logger.WithFields(logrus.Fields{"source": r.desc.Source, "cmd": cmd.String(), "error": err.Error()}).
			Warn("Reader command exited")
	}
}

// journalLine converts one `journalctl -o json` line into a lineEvent whose
// fields mirror the journal entry: MESSAGE becomes the content, the entry's
// own keys become fields (so descriptors can map _SYSTEMD_UNIT and friends),
// and PRIORITY is exposed as a severity name for the level mapping.
func journalLine(raw string) lineEvent {
	ev := lineEvent{raw: raw}
	var entry map[string]any
	if err := json.Unmarshal([]byte(raw), &entry); err != nil {
		return ev
	}

	fields := map[string]string{}
	for k, v := range entry {
		if k == "MESSAGE" {
			continue
		}
		switch t := v.(type) {
		case string:
			fields[k] = t
		case float64:
			fields[k] = strconv.FormatInt(int64(t), 10)
		case bool:
			fields[k] = strconv.FormatBool(t)
		default:
			b, _ := json.Marshal(t)
			fields[k] = string(b)
		}
	}

	if p, ok := fields["PRIORITY"]; ok {
		if n, err := strconv.Atoi(p); err == nil && n >= 0 && n < len(syslogSeverities) {
			fields["severity"] = syslogSeverities[n]
		}
	}
	if tsMicros, ok := fields["__REALTIME_TIMESTAMP"]; ok {
		if n, err := strconv.ParseInt(tsMicros, 10, 64); err == nil && n > 0 {
			ev.ts = time.UnixMicro(n)
			ev.tsOK = true
		}
	}
	if msg, ok := entry["MESSAGE"].(string); ok {
		ev.raw = msg
	} else if msg, ok := journalBytes(entry["MESSAGE"]); ok {
		ev.raw = msg
	} else if m, exists := entry["MESSAGE"]; exists && m != nil {
		b, _ := json.Marshal(m)
		ev.raw = string(b)
	}

	// The JSON entry travels as the parse input for JSON descriptors; the
	// common journal descriptor maps fields directly, so expose them via a
	// synthetic parse: the manager's parser runs over ev.raw. To let journal
	// fields reach the labeler, stash them on the event and merge below.
	ev.fields = fields
	return ev
}

// journalBytes returns the text of a value that journalctl wrote as an array of
// byte values, which it does for text that isn't printable UTF-8, such as a
// message with color codes.
func journalBytes(v any) (string, bool) {
	values, ok := v.([]any)
	if !ok {
		return "", false
	}

	text := make([]byte, len(values))
	for i, value := range values {
		n, ok := value.(float64)
		if !ok || n < 0 || n > 255 || n != math.Trunc(n) {
			return "", false
		}
		text[i] = byte(n)
	}
	return string(text), true
}

// syslogSeverities maps PRIORITY values to severity names (RFC 5424).
var syslogSeverities = []string{"emerg", "alert", "crit", "err", "warning", "notice", "info", "debug"}
