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

	mu       sync.Mutex
	loaded   bool
	modTime  time.Time
	size     int64
	set      *Set
	lastErr  error
	lastRead time.Time
}

// NewLoader returns a loader for the given explicit path, falling back to
// logdy.config.json in the working directory (the file the UI saves).
func NewLoader(explicitPath string) *Loader {
	path := explicitPath
	if path == "" {
		if utils.FileExists(DEFAULT_CONFIG_FILE) {
			path = DEFAULT_CONFIG_FILE
		}
	}

	return &Loader{path: path}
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
		return nil
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	info, err := os.Stat(l.path)
	if err != nil {
		// The file disappeared: stop rendering columns rather than serving a
		// stale definition.
		l.set = nil
		l.loaded = false
		l.lastErr = err
		return nil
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
