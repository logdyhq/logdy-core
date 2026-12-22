package sources

import (
	"bufio"
	"errors"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
)

// Item is one concrete thing a source can load: a log file on disk, a systemd
// unit in the journal. The panel lists them so loading is a checkbox choice —
// nginx shows its files, journald shows its services — instead of an
// all-or-nothing attach. An empty item list for a file source is also the
// honest answer to "is this really here?": a config without a single log file
// has nothing to load.
type Item struct {
	// ID is what attach takes: the path for files, the unit name for units.
	ID   string `json:"id"`
	Kind string `json:"kind"` // "file" | "unit"
	// Label is what the panel shows: a short name, with the directory or the
	// unit type left for the tooltip.
	Label string `json:"label"`
	// Size and the file dates let the picker say what loading means before
	// it happens — a 4 GB log and a 12 KB one are very different choices.
	// Unix millis; zero when unknown (units carry none).
	Size     int64 `json:"size"`
	Created  int64 `json:"created,omitempty"`
	Modified int64 `json:"modified,omitempty"`
}

// Items enumerates what a source can load right now: existing files for tail
// sources (the descriptor's read paths, its resolved candidates and any list
// globs), running units for journal sources. Discovery is best-effort — a
// source that cannot enumerate yields no items and the panel says so.
func Items(d *Descriptor) []Item {
	switch d.Read.Type {
	case ReadTail:
		return fileItems(d)
	case ReadJournal:
		return unitItems()
	default:
		// exec/stream/push sources attach whole: there is nothing to pick
		return nil
	}
}

// FieldSample is one detected field of a sampled file: its path, the kind of
// value it carries and a sample value — the wizard's column suggestions.
type FieldSample struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Sample string `json:"sample"`
}

// SampleFields flattens sample lines into the field paths a column can be
// built from: one entry per leaf path, typed by its values.
func SampleFields(lines []string) []FieldSample {
	order := []string{}
	byPath := map[string]*FieldSample{}

	for _, line := range lines {
		fields := map[string]string{}
		if err := flattenJSONFast("", []byte(line), fields); err != nil {
			// not a JSON line: nothing to suggest from it
			continue
		}
		for path, value := range fields {
			f, ok := byPath[path]
			if !ok {
				f = &FieldSample{Path: path, Kind: valueKind(value), Sample: value}
				byPath[path] = f
				order = append(order, path)
				continue
			}
			if f.Kind != valueKind(value) {
				f.Kind = "mixed"
			}
			if f.Sample == "" {
				f.Sample = value
			}
		}
	}

	out := make([]FieldSample, 0, len(order))
	for _, path := range order {
		out = append(out, *byPath[path])
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Kind == "timestamp") != (out[j].Kind == "timestamp") {
			return out[i].Kind == "timestamp"
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// sampleWholeFileLimit is the size below which a sample reads the whole file:
// a shuffle is exact and cheap there. Bigger files are sampled by random byte
// offsets, so opening a huge rotated log does not walk all of it.
const sampleWholeFileLimit = 1 << 20

// maxSampleLineBytes caps one sampled line (what the old scanner accepted).
const maxSampleLineBytes = 4 << 20

// ReadSample returns up to n non-empty lines picked at random from anywhere in
// the file — not just its top — so the columns wizard sees the whole file's
// shape, including fields that only show up later.
func ReadSample(path string, n int) ([]string, error) {
	return readSample(path, n, rand.New(rand.NewSource(time.Now().UnixNano())))
}

// readSample is ReadSample with an explicit generator: tests use a fixed seed.
func readSample(path string, n int, rng *rand.Rand) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if n <= 0 {
		return []string{}, nil
	}

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() <= sampleWholeFileLimit {
		return sampleWholeFile(f, n, rng)
	}
	return sampleBySeeking(f, info.Size(), n, rng)
}

// sampleWholeFile reads the file and picks n lines at random, keeping them in
// file order.
func sampleWholeFile(f *os.File, n int, rng *rand.Rand) ([]string, error) {
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 256*1024), maxSampleLineBytes)
	lines := make([]string, 0, 128)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(lines) <= n {
		return lines, nil
	}

	picked := rng.Perm(len(lines))[:n]
	sort.Ints(picked)
	out := make([]string, 0, n)
	for _, i := range picked {
		out = append(out, lines[i])
	}
	return out, nil
}

// sampleBySeeking picks random byte offsets across a big file and reads the
// line that starts at or after each one.
func sampleBySeeking(f *os.File, size int64, n int, rng *rand.Rand) ([]string, error) {
	type picked struct {
		start int64
		line  string
	}
	out := make([]picked, 0, n)
	seen := make(map[int64]bool, n)

	// every round draws a batch of offsets (a little more than what is still
	// missing) and walks it in file order; drawing only about what is needed
	// keeps the picks spread across the file instead of all from its top
	// (a sorted batch consumed from the front would be biased)
	for round := 0; round < 10 && len(out) < n; round++ {
		want := n - len(out)
		batch := make([]int64, 0, want+8)
		for i := 0; i < want+8; i++ {
			batch = append(batch, rng.Int63n(size))
		}
		sort.Slice(batch, func(i, j int) bool { return batch[i] < batch[j] })

		coveredTo := int64(-1)
		for _, offset := range batch {
			if len(out) >= n {
				break
			}
			if offset < coveredTo {
				continue
			}
			line, start, end, err := readLineAt(f, offset)
			if errors.Is(err, io.EOF) {
				// the offset landed in the file's last, unterminated line
				coveredTo = size
				continue
			}
			if err != nil {
				return nil, err
			}
			coveredTo = end
			if strings.TrimSpace(line) == "" || seen[start] {
				continue
			}
			seen[start] = true
			out = append(out, picked{start: start, line: line})
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].start < out[j].start })
	lines := make([]string, 0, len(out))
	for _, p := range out {
		lines = append(lines, p.line)
	}
	return lines, nil
}

// readLineAt returns the line that starts at or after offset, plus its byte
// range. The rest of a line the offset lands in is skipped.
func readLineAt(f *os.File, offset int64) (string, int64, int64, error) {
	midLine := false
	if offset > 0 {
		if _, err := f.Seek(offset-1, io.SeekStart); err != nil {
			return "", 0, 0, err
		}
		var prev [1]byte
		if _, err := io.ReadFull(f, prev[:]); err != nil {
			return "", 0, 0, err
		}
		midLine = prev[0] != '\n'
	} else if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", 0, 0, err
	}

	reader := bufio.NewReaderSize(f, 32*1024)
	if midLine {
		for {
			_, err := reader.ReadSlice('\n')
			if err == bufio.ErrBufferFull {
				continue
			}
			if err != nil {
				return "", 0, 0, err
			}
			break
		}
	}

	start := readerStart(f, reader)
	var line []byte
	for {
		part, err := reader.ReadSlice('\n')
		if len(line) < maxSampleLineBytes {
			if room := maxSampleLineBytes - len(line); len(part) > room {
				part = part[:room]
			}
			line = append(line, part...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return "", 0, 0, err
		}
		if len(line) == 0 {
			return "", 0, 0, io.EOF
		}
		break
	}

	end := readerStart(f, reader)
	return strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r"), start, end, nil
}

// readerStart is the logical position of the reader's next byte: the file
// offset's cursor minus whatever the reader already buffered ahead.
func readerStart(f *os.File, reader *bufio.Reader) int64 {
	pos, _ := f.Seek(0, io.SeekCurrent)
	return pos - int64(reader.Buffered())
}

// fileItems lists the loadable files: everything that exists among the
// configured paths, the resolved candidates and the list globs.
func fileItems(d *Descriptor) []Item {
	seen := map[string]bool{}
	var out []Item

	add := func(path string) {
		path = expandPath(normalizeLogPath(path))
		if path == "" || seen[path] {
			return
		}
		if info, err := os.Stat(path); err != nil || info.IsDir() {
			return // only real files are loadable
		}
		if compressedFile(path) {
			return // rotated .gz siblings are not readable as text
		}
		seen[path] = true
		item := Item{
			ID:    path,
			Kind:  "file",
			Label: filepath.Base(path),
		}
		if info, err := os.Stat(path); err == nil {
			item.Size = info.Size()
			item.Modified = info.ModTime().UnixMilli()
			item.Created = createdMillis(info)
		}
		out = append(out, item)
	}

	for _, p := range d.Read.Paths {
		p = expandPath(p)
		if strings.ContainsAny(p, "*?[") {
			if matches, err := filepath.Glob(p); err == nil {
				for _, m := range matches {
					add(m)
				}
			}
			continue
		}
		add(p)
	}
	for _, p := range Resolve(d) {
		add(p)
	}
	for _, g := range d.List.Files {
		if matches, err := filepath.Glob(expandPath(g)); err == nil {
			for _, m := range matches {
				add(m)
			}
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// createdMillis returns the file's best-effort creation time in unix millis
// (0 when the platform does not expose one). POSIX exposes a status-change
// time rather than a true birth time; for a log file that is close enough to
// "when this file appeared".
func createdMillis(info os.FileInfo) int64 {
	type timed interface {
		Sys() any
	}
	holder, ok := info.(timed)
	if !ok {
		return 0
	}
	sys := holder.Sys()
	if sys == nil {
		return 0
	}

	v := reflect.ValueOf(sys)
	if v.Kind() == reflect.Ptr {
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return 0
	}
	for _, name := range []string{"Ctim", "Ctimespec", "Birthtim", "Birthtimespec"} {
		f := v.FieldByName(name)
		if !f.IsValid() {
			continue
		}
		sec := f.FieldByName("Sec")
		nsec := f.FieldByName("Nsec")
		if !sec.IsValid() {
			continue
		}
		t := time.Unix(sec.Int(), 0)
		if nsec.IsValid() {
			t = time.Unix(sec.Int(), nsec.Int())
		}
		return t.UnixMilli()
	}
	return 0
}

// compressedFile reports whether a rotated sibling is compressed: the tail
// reader speaks text, so a .gz offered as an item would load as garbage.
func compressedFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".gz", ".zst", ".bz2", ".xz", ".zip":
		return true
	}
	// rotated names like access.log.10.gz end in .gz too (Ext handles them);
	// a trailing .N numeric rotation is plain text and stays.
	return false
}

// unitsCache keeps the unit listing off the hot path: the panel can poll the
// sources API without shelling out to systemctl every time.
var (
	unitsMu     sync.Mutex
	unitsCached []Item
	unitsAt     time.Time
)

// listSystemctlUnits runs the unit listing; a seam so tests can feed a
// listing without systemd.
var listSystemctlUnits = func() ([]byte, error) {
	cmd := exec.Command("systemctl", "list-units", "--type=service", "--all", "--plain", "--no-legend", "--no-pager")
	return cmd.Output()
}

// unitItems lists the systemd services journald carries. The journal is the
// union of what runs, so the unit list is the natural picker.
func unitItems() []Item {
	unitsMu.Lock()
	defer unitsMu.Unlock()

	if unitsCached != nil && time.Since(unitsAt) < 30*time.Second {
		return unitsCached
	}

	out := []Item{}
	raw, err := listSystemctlUnits()
	if err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			name := fields[0]
			if name == "" || strings.HasPrefix(name, "UNIT") {
				continue
			}
			out = append(out, Item{
				ID:    name,
				Kind:  "unit",
				Label: strings.TrimSuffix(name, ".service"),
			})
		}
	}
	if err != nil {
		// no systemd here (or not permitted): the journal source can still
		// be attached whole
		out = nil
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	unitsCached = out
	unitsAt = time.Now()
	return out
}
