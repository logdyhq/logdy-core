package contentstore

import (
	"fmt"
	"os"
	"sync"
)

// Sources pins the open source files buffered rows reference: a body
// reference (source id, offset, length) reads the line in place from the
// file it was tailed from, instead of a duplicated copy in a segment.
//
// The pin owns an open descriptor, so a rotated or deleted path keeps
// resolving to the bytes the row was read from. A file that is rewritten in
// place (truncated) invalidates its pins: those reads degrade to ErrDropped,
// exactly like a store eviction.
type Sources struct {
	mu    sync.Mutex
	next  uint32
	files map[uint32]*pinnedSource
	// byPath maps a path to the pins opened from it (truncation invalidates
	// all of them: the bytes at an offset no longer mean what they did).
	byPath map[string][]uint32
}

type pinnedSource struct {
	f     *os.File
	path  string
	refs  int64 // readers + buffered rows
	stale bool
}

// DefaultSources is the process-wide pin registry: the sources pipeline
// pins files, the buffer pools rows by id.
var DefaultSources = NewSources()

// NewSources creates an independent registry (tests, embedding).
func NewSources() *Sources {
	return &Sources{files: map[uint32]*pinnedSource{}, byPath: map[string][]uint32{}}
}

// Pin opens path and pins the inode for reading. When expected is non-nil it
// is the tailer's own FileInfo: a path that already points at another inode
// (a rotation raced the open) refuses the pin — the caller falls back to the
// body store for that file.
func (s *Sources) Pin(path string, expected os.FileInfo) (uint32, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}

	if expected != nil {
		info, err := f.Stat()
		if err != nil || !os.SameFile(expected, info) {
			f.Close()
			return 0, false
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.files == nil {
		s.files = map[uint32]*pinnedSource{}
		s.byPath = map[string][]uint32{}
	}
	s.next++
	id := s.next
	s.files[id] = &pinnedSource{f: f, path: path, refs: 1}
	s.byPath[path] = append(s.byPath[path], id)
	return id, true
}

// Acquire adds a reference (a buffered row now reads through the pin).
func (s *Sources) Acquire(id uint32) {
	if id == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.files[id]; ok {
		p.refs++
	}
}

// Release drops a reference; the last one closes the descriptor.
func (s *Sources) Release(id uint32) {
	if id == 0 {
		return
	}
	s.mu.Lock()
	p, ok := s.files[id]
	if ok {
		p.refs--
		if p.refs <= 0 {
			s.closeLocked(id, p)
		}
	}
	s.mu.Unlock()
}

// ReleaseReader drops the tailer's reading reference (the file was closed or
// rotated); buffered rows may still hold references.
func (s *Sources) ReleaseReader(id uint32) { s.Release(id) }

// Invalidate marks every pin of path stale: the file was truncated or
// rewritten and the bytes at its offsets changed meaning. Reads through the
// stale pins fail; the tailer pins the file again once it re-reads it.
func (s *Sources) Invalidate(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.byPath[path] {
		if p, ok := s.files[id]; ok {
			p.stale = true
		}
	}
	delete(s.byPath, path)
}

// Get reads a region of a pinned file.
func (s *Sources) Get(id uint32, off int64, length int32) ([]byte, error) {
	s.mu.Lock()
	p, ok := s.files[id]
	s.mu.Unlock()
	if !ok || p.stale {
		return nil, ErrDropped
	}

	buf := make([]byte, length)
	if _, err := p.f.ReadAt(buf, off); err != nil {
		return nil, fmt.Errorf("source pin: %w", err)
	}
	return buf, nil
}

// Close closes every pinned file (shutdown, tests).
func (s *Sources) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, p := range s.files {
		s.closeLocked(id, p)
	}
}

func (s *Sources) closeLocked(id uint32, p *pinnedSource) {
	_ = p.f.Close()
	delete(s.files, id)
	ids := s.byPath[p.path]
	for i, v := range ids {
		if v == id {
			s.byPath[p.path] = append(ids[:i], ids[i+1:]...)
			break
		}
	}
	if len(s.byPath[p.path]) == 0 {
		delete(s.byPath, p.path)
	}
}

// Pins reports how many files are pinned (tests, diagnostics).
func (s *Sources) Pins() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.files)
}
