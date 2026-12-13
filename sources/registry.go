package sources

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// embeddedFS carries the descriptors that ship with the binary, so `logdy
// service` detects the common sources with zero configuration. Users add or
// override descriptors in a directory (typically /etc/logdy/sources.d/) —
// same `source` name wins, later directories win over earlier ones.
//
//go:embed sources/*.yaml
var embeddedFS embed.FS

// Registry is the loaded set of descriptors, keyed by source name.
type Registry struct {
	order  []string
	byName map[string]*Descriptor
	// overridden records names that came from a user directory rather than
	// the embedded set — useful for reporting in the UI.
	overridden map[string]string
}

// Load builds the registry from the embedded descriptors plus every extraDir
// (a directory of *.yaml files; missing directories are skipped silently —
// a user without /etc/logdy/sources.d/ is the normal case).
func Load(extraDirs ...string) (*Registry, error) {
	r := &Registry{
		byName:     map[string]*Descriptor{},
		overridden: map[string]string{},
	}

	if err := r.loadDir("embedded", true, "."); err != nil {
		return nil, err
	}
	for _, dir := range extraDirs {
		if dir == "" {
			continue
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		if err := r.loadDir(dir, false, dir); err != nil {
			return nil, err
		}
	}
	sort.Strings(r.order)
	return r, nil
}

// LoadDirOnly builds a registry from a single directory — used by tests and by
// `logdy service --sources <dir>` when the embedded set should not apply.
func LoadDirOnly(dir string) (*Registry, error) {
	r := &Registry{
		byName:     map[string]*Descriptor{},
		overridden: map[string]string{},
	}
	if err := r.loadDir(dir, false, dir); err != nil {
		return nil, err
	}
	sort.Strings(r.order)
	return r, nil
}

func (r *Registry) loadDir(label string, embedded bool, dir string) error {
	var fsys fs.FS = os.DirFS(dir)
	if embedded {
		fsys = embeddedFS
		dir = "sources"
		fsys, _ = fs.Sub(embeddedFS, "sources")
	}

	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return fmt.Errorf("reading descriptors from %s: %w", label, err)
	}

	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || (!strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml")) {
			continue
		}
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("reading descriptor %s: %w", name, err)
		}
		d, err := ParseDescriptor(data)
		if err != nil {
			return fmt.Errorf("descriptor %s (%s): %w", name, label, err)
		}
		if _, exists := r.byName[d.Source]; !exists {
			r.order = append(r.order, d.Source)
		}
		r.byName[d.Source] = d
		if !embedded {
			r.overridden[d.Source] = filepath.Join(dir, name)
		}
	}
	return nil
}

// Get returns the descriptor for a source name.
// Register adds a descriptor to the registry, initialising it on first use.
func (r *Registry) Register(d *Descriptor) {
	if r.byName == nil {
		r.byName = map[string]*Descriptor{}
		r.overridden = map[string]string{}
	}
	if _, exists := r.byName[d.Source]; !exists {
		r.order = append(r.order, d.Source)
	}
	r.byName[d.Source] = d
}

func (r *Registry) Get(name string) (*Descriptor, bool) {
	d, ok := r.byName[name]
	return d, ok
}

// Descriptors returns all descriptors, sorted by source name.
func (r *Registry) Descriptors() []*Descriptor {
	out := make([]*Descriptor, 0, len(r.order))
	for _, name := range r.order {
		out = append(out, r.byName[name])
	}
	return out
}

// Names returns the source names in registry order.
func (r *Registry) Names() []string {
	out := make([]string, len(r.order))
	copy(out, r.order)
	return out
}

// OverriddenFrom returns where a user override for the source came from.
func (r *Registry) OverriddenFrom(name string) (string, bool) {
	from, ok := r.overridden[name]
	return from, ok
}
