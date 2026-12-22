package columns

import (
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/logdyhq/logdy-core/utils"
)

// DEFAULT_CONFIG_FILE is the layout file the UI writes next to the process.
const DEFAULT_CONFIG_FILE = "logdy.config.json"

// Loader owns the current compiled handler set and recompiles it when the layout
// file changes. Recompiling is cheap (one esbuild transform per column) and only
// happens when the file's timestamp or size moves, so a user can edit columns
// while Logdy is running.
type Loader struct {
	path string
	// fallback is a layout used when no file is configured or the file is not
	// there yet. `logdy docker` ships one so container logs arrive with columns
	// and facets instead of a wall of raw JSON.
	fallback     []byte
	fallbackSet  *Set
	fallbackErr  error
	fallbackDone bool

	mu       sync.Mutex
	loaded   bool
	modTime  time.Time
	size     int64
	set      *Set
	lastErr  error
	lastRead time.Time
	// checkedAt is when Cached last looked at the file (the throttle stamp).
	checkedAt time.Time
}

// cachedStatEvery bounds how often Cached re-checks the layout file. The
// per-record hot paths (ingest facet indexing, facet selection, per-read
// layout facets) call the set getter for every row; a stat per row was tens
// of thousands of syscalls per request. Current stays authoritative, and a
// config saved through the API calls Refresh, so a saved layout applies
// immediately — only a hand-edited file waits out this interval.
const cachedStatEvery = 200 * time.Millisecond

// NewLoader returns a loader for the given explicit path, falling back to
// logdy.config.json in the working directory (the file the UI saves).
func NewLoader(explicitPath string) *Loader {
	path := explicitPath
	if path == "" {
		// the UI's save writes logdy.config.json next to the process: point
		// at it even before it exists, so a fresh instance picks up the first
		// saved layout (the missing file falls back to the built-in one)
		path = DEFAULT_CONFIG_FILE
	}

	return &Loader{path: path}
}

// SetFallback installs a layout for the case where no file is configured. A file
// always wins: the fallback is what the process brings, not a replacement for the
// user's own layout.
func (l *Loader) SetFallback(body []byte) {
	if l == nil || len(body) == 0 {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.fallback = body
	l.fallbackSet = nil
	l.fallbackErr = nil
	l.fallbackDone = false
}

// builtIn returns the fallback set, compiling it once.
func (l *Loader) builtIn() *Set {
	if l == nil || len(l.fallback) == 0 {
		return nil
	}

	if l.fallbackDone {
		return l.fallbackSet
	}

	l.fallbackDone = true
	l.fallbackSet, l.fallbackErr = Compile(l.fallback)
	if l.fallbackErr != nil {
		utils.Logger.WithField("error", l.fallbackErr).Warn("Could not compile the built-in layout")
		l.fallbackSet = nil
	}

	return l.fallbackSet
}

// Path is the layout file this loader reads, empty when there is none.
func (l *Loader) Path() string {
	if l == nil {
		return ""
	}

	return l.path
}

// Current returns the compiled set, or nil when no layout is configured. It
// re-reads the file only when it changed, and never blocks ingest: it is called
// from request handlers only.
func (l *Loader) Current() *Set {
	if l == nil || l.path == "" {
		return l.builtIn()
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.checkedAt = time.Now()
	return l.currentLocked()
}

// Cached is Current with the file check throttled to cachedStatEvery.
func (l *Loader) Cached() *Set {
	if l == nil || l.path == "" {
		return l.builtIn()
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if !l.checkedAt.IsZero() && time.Since(l.checkedAt) < cachedStatEvery {
		return l.set
	}
	l.checkedAt = time.Now()
	return l.currentLocked()
}

// Refresh forgets the throttle: the next Cached reads the file.
func (l *Loader) Refresh() {
	if l == nil {
		return
	}

	l.mu.Lock()
	l.checkedAt = time.Time{}
	l.mu.Unlock()
}

func (l *Loader) currentLocked() *Set {
	info, err := os.Stat(l.path)
	if err != nil {
		// The file disappeared: stop rendering columns rather than serving a
		// stale definition, and fall back to the built-in layout if there is one.
		l.set = nil
		l.loaded = false
		l.lastErr = err
		return l.builtIn()
	}

	if l.loaded && info.ModTime().Equal(l.modTime) && info.Size() == l.size {
		return l.set
	}

	body, err := os.ReadFile(l.path)
	if err != nil {
		l.lastErr = err
		return l.set
	}

	set, err := Compile(body)
	l.loaded = true
	l.modTime = info.ModTime()
	l.size = info.Size()
	l.lastRead = time.Now()

	if err != nil {
		// Keep the previously compiled set: a broken edit should not turn the
		// columns off until it is saved correctly.
		l.lastErr = err
		return l.set
	}

	l.lastErr = nil
	l.set = set

	return set
}

// LastError reports why the last compile failed, if it did.
func (l *Loader) LastError() error {
	if l == nil {
		return nil
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.lastErr
}

// ConfigFileIn returns the default layout file inside dir, for tests and for
// callers that construct paths.
func ConfigFileIn(dir string) string {
	return filepath.Join(dir, DEFAULT_CONFIG_FILE)
}
