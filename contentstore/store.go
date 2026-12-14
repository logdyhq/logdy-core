// Package contentstore keeps record bodies outside the message buffer.
//
// The buffer's job is to answer questions fast; the bodies' job is to be
// there when a question needs the raw line (search, the drawer, export).
// Keeping both in RAM made every budget debate a memory debate, so bodies
// live here instead: appended to spill segments as records arrive, or — for
// loaded files — referenced in place (path, offset, length), where the
// operating system's page cache does the caching for free.
package contentstore

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/logdyhq/logdy-core/models"
)

// Ref names one stored body. A File name means the body is the original
// file's bytes (no copy at all); otherwise it sits in the store's segments.
type Ref = models.ContentRef

// ErrDropped is returned for a body whose segment was evicted.
var ErrDropped = errors.New("content dropped with its segment")

const (
	// DefaultSegmentSize rotates a spill segment at 64MB of bodies.
	DefaultSegmentSize int64 = 64 << 20
	// DefaultBudget bounds the spill bytes on disk (segments only — file
	// refs cost nothing). 0 means unbounded.
	DefaultBudget int64 = 1 << 30
)

// Store is the on-disk body store. Safe for concurrent use.
type Store struct {
	mu       sync.Mutex
	dir      string
	segSize  int64
	budget   int64
	current  *os.File
	currentN int32
	handles  map[string]*os.File
	// buf batches bodies into large writes: one syscall per line made the
	// store the single biggest cost of a file load (47% of CPU).
	buf []byte
	// written tracks bytes in the current segment for rotation.
	written int64
	// logicalOff is where the next body lands in the current segment, ahead
	// of what the buffer has flushed.
	logicalOff int64
	spilled    int64 // total bytes across segments
}

// Open prepares the store directory and its first segment.
func Open(dir string, segSize, budget int64) (*Store, error) {
	if segSize <= 0 {
		segSize = DefaultSegmentSize
	}
	if budget < 0 {
		budget = 0
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("content store: %w", err)
	}
	s := &Store{dir: dir, segSize: segSize, budget: budget}
	// start past the segments an earlier process left behind: refs carry
	// (segment, offset) and new offsets begin at 0 — reusing a segment name
	// would make a fresh ref read the previous run's bytes
	s.currentN = highestSegment(dir)
	// the segments an earlier run left count toward this run's budget, so
	// eviction can reclaim them instead of letting them linger forever
	s.spilled = segmentsSize(dir)
	if err := s.rotateLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

// segmentsSize sums the existing segment files.
func segmentsSize(dir string) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil {
			total += info.Size()
		}
	}
	return total
}

// highestSegment returns the highest segment number present in dir (0 when
// the directory is empty or unreadable).
func highestSegment(dir string) int32 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var highest int32
	for _, entry := range entries {
		var n int32
		if _, err := fmt.Sscanf(entry.Name(), "seg-%d.bin", &n); err == nil && n > highest {
			highest = n
		}
	}
	return highest
}

// Close releases the open segment.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	if s.current != nil {
		err = s.flushLocked()
		if closeErr := s.current.Close(); err == nil {
			err = closeErr
		}
		s.current = nil
	}
	for path, f := range s.handles {
		if e := f.Close(); err == nil {
			err = e
		}
		delete(s.handles, path)
	}
	return err
}

// PutString is Put for a body that is already a Go string: the bytes are
// appended straight from the string, without the []byte conversion's copy.
func (s *Store) PutString(body string) (Ref, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.written+int64(len(body)) > s.segSize && s.written > 0 {
		if err := s.rotateLocked(); err != nil {
			return Ref{}, err
		}
	}

	if s.buf == nil {
		s.buf = make([]byte, 0, 256*1024)
	}
	if len(s.buf)+len(body) > cap(s.buf) {
		if err := s.flushLocked(); err != nil {
			return Ref{}, err
		}
	}

	off := s.logicalOff
	s.buf = append(s.buf, body...)
	n := int64(len(body))
	s.logicalOff += n
	s.written += n
	s.spilled += n
	s.evictLocked()

	return Ref{Seg: s.currentN, Off: off, Len: int32(n)}, nil
}

// Put appends one body to the current segment, rotating it when full.
func (s *Store) Put(body []byte) (Ref, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.written+int64(len(body)) > s.segSize && s.written > 0 {
		if err := s.rotateLocked(); err != nil {
			return Ref{}, err
		}
	}

	if s.buf == nil {
		s.buf = make([]byte, 0, 256*1024)
	}
	if len(s.buf)+len(body) > cap(s.buf) {
		if err := s.flushLocked(); err != nil {
			return Ref{}, err
		}
	}

	off := s.logicalOff
	s.buf = append(s.buf, body...)
	n := int64(len(body))
	s.logicalOff += n
	s.written += n
	s.spilled += n
	s.evictLocked()

	return Ref{Seg: s.currentN, Off: off, Len: int32(n)}, nil
}

// FileRegion points at a byte range inside an arbitrary file — a loaded log
// file can be read in place, with no copy at all. It is the raw-file read
// shape; buffered bodies travel as ContentRef.
type FileRegion struct {
	Path string
	Off  int64
	Len  int32
}

// FileRef describes a region of a file for in-place reads.
func FileRef(path string, off int64, length int) FileRegion {
	return FileRegion{Path: path, Off: off, Len: int32(length)}
}

// ReadRegion reads a region of an arbitrary file.
func (s *Store) ReadRegion(region FileRegion) ([]byte, error) {
	f, err := os.Open(region.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	buf := make([]byte, region.Len)
	if _, err := f.ReadAt(buf, region.Off); err != nil && err != io.EOF {
		return nil, err
	}
	return buf, nil
}

// Get reads one body back.
func (s *Store) Get(ref Ref) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getLocked(ref)
}

// flushLocked writes the pending buffer so readers see every body.
func (s *Store) flushLocked() error {
	if len(s.buf) == 0 {
		return nil
	}
	if _, err := s.current.Write(s.buf); err != nil {
		return fmt.Errorf("content store: %w", err)
	}
	s.buf = s.buf[:0]
	return nil
}

func (s *Store) getLocked(ref Ref) ([]byte, error) {
	if ref.Seg <= 0 {
		// negative segments are source-file pins: they never live in the store
		return nil, ErrDropped
	}
	if err := s.flushLocked(); err != nil {
		return nil, err
	}
	path := s.segmentPath(ref.Seg)
	f, err := s.openLocked(path)
	if err != nil {
		return nil, ErrDropped
	}

	buf := make([]byte, ref.Len)
	if _, err := f.ReadAt(buf, ref.Off); err != nil {
		return nil, fmt.Errorf("content store: %w", err)
	}
	return buf, nil
}

// openLocked keeps one handle per file: a scan materialising thousands of
// bodies must not open the file once per record.
func (s *Store) openLocked(path string) (*os.File, error) {
	if s.handles == nil {
		s.handles = map[string]*os.File{}
	}
	if f, ok := s.handles[path]; ok {
		return f, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	s.handles[path] = f
	return f, nil
}

// GetMany reads bodies back in one pass per segment, so a scan or an export
// does not open the file once per record.
func (s *Store) GetMany(refs []Ref) ([][]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([][]byte, len(refs))
	for i, ref := range refs {
		body, err := s.getLocked(ref)
		if err != nil {
			if errors.Is(err, ErrDropped) {
				out[i] = nil
				continue
			}
			return nil, err
		}
		out[i] = body
	}
	return out, nil
}

// Spilled reports how many body bytes sit in the store's segments.
func (s *Store) Spilled() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spilled
}

func (s *Store) segmentPath(n int32) string {
	return filepath.Join(s.dir, fmt.Sprintf("seg-%06d.bin", n))
}

func (s *Store) rotateLocked() error {
	if s.current != nil {
		_ = s.flushLocked()
		s.current.Close()
	}
	s.currentN++
	f, err := os.OpenFile(s.segmentPath(s.currentN), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("content store: %w", err)
	}
	s.current = f
	s.written = 0
	s.logicalOff = 0
	return nil
}

// evictLocked drops the oldest segments once the spill exceeds the budget:
// bodies go with their segment, and readers see ErrDropped.
func (s *Store) evictLocked() {
	if s.budget <= 0 || s.spilled <= s.budget {
		return
	}

	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "seg-") && strings.HasSuffix(e.Name(), ".bin") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	for _, name := range names {
		if s.spilled <= s.budget || len(names) <= 1 || name == filepath.Base(s.segmentPath(s.currentN)) {
			return
		}
		info, err := os.Stat(filepath.Join(s.dir, name))
		if err != nil {
			return
		}
		if err := os.Remove(filepath.Join(s.dir, name)); err != nil {
			return
		}
		s.spilled -= info.Size()
	}
}
