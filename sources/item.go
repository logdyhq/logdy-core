package sources

import (
	"bufio"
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

// ReadSample returns the first n non-empty lines of a file, for the wizard.
func ReadSample(path string, n int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	lines := make([]string, 0, n)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 256*1024), 4<<20)
	for scanner.Scan() && len(lines) < n {
		line := strings.TrimRight(scanner.Text(), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines = append(lines, line)
	}
	return lines, scanner.Err()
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
