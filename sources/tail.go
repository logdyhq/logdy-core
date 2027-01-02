package sources

import (
	"bytes"
	"context"
	"fmt"
	"github.com/logdyhq/logdy-core/contentstore"
	"github.com/logdyhq/logdy-core/models"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/logdyhq/logdy-core/utils"
)

// TailOptions configures the tailer.
type TailOptions struct {
	// FullRead reads files that already exist when TailFiles is called from the
	// first byte instead of following them from EOF. Files discovered on later
	// poll ticks are always read from offset 0: their content is new.
	FullRead bool
	// TailLines starts the existing files at the beginning of their last N
	// lines instead of the first byte (0 = the whole file, with FullRead). A
	// big rotated log can be loaded from the recent end only.
	TailLines int64
	// Poll is the stat/expansion interval. Zero means 300ms.
	Poll time.Duration
	// NoFollow reads what the files already hold and returns instead of
	// following them: a snapshot load ("load" without "and tail").
	NoFollow bool
	// Pins, when set, pins the open files: emitted lines then carry the
	// (source id, offset, length) of their bytes, so the buffer can read the
	// body in place instead of a copy in the store.
	Pins *contentstore.Sources
}

const (
	// defaultPoll is used when TailOptions.Poll is zero.
	defaultPoll = 300 * time.Millisecond
	// readBufSize is the size of the per-file read buffer.
	readBufSize = 32 * 1024
	// rotateQuietTicks is the number of consecutive poll ticks a rotated-out or
	// deleted file must stay quiet before its descriptor is closed. The open
	// descriptor keeps being drained during those ticks, so lines written to a
	// renamed file right after logrotate renamed it are still collected.
	rotateQuietTicks = 2
)

// tailFile is the tracked state of one followed file: the open descriptor, the
// current read offset, the identity of the inode behind the descriptor (for
// os.SameFile rotation checks) and the partial line buffered after the last
// newline.
type tailFile struct {
	path   string      // the path the file is tracked under, reported to emit
	f      *os.File    // open descriptor; it survives rename-based rotation
	info   os.FileInfo // identity of the inode behind f
	offset int64       // bytes consumed from f so far
	// lastSize is the size the inode had when it was last observed. A size
	// below it means the file was truncated even if new content already pushed
	// the size back above offset.
	lastSize int64
	partial  []byte // bytes seen after the last '\n'
	// partialStart is the file offset of partial[0]: emitted lines carry it
	// as their source reference.
	partialStart int64
	// pins/srcID: the pinned source and its id (0 = not pinned; the body
	// keeps a copy in the store instead).
	pins  *contentstore.Sources
	srcID uint32
	buf   []byte // scratch buffer for reads

	stale         bool // the path no longer refers to f's inode (rotated out or gone)
	quiet         int  // consecutive stale ticks that produced no new bytes
	readErrLogged bool // read errors are logged once per file, not once per tick
}

// tailer holds the state of one running TailFiles call. Everything is used from
// the single internal goroutine only; no locks are needed.
type tailer struct {
	paths []string
	opts  TailOptions
	poll  time.Duration
	emit  func(line, path string, ref models.ContentRef)

	files map[string]*tailFile
	// openErrs remembers the last logged open error per path so that files
	// re-tried on every poll tick do not flood the log.
	openErrs map[string]string
}

// TailFiles follows files and glob patterns until ctx is cancelled, calling
// emit for every complete line (without trailing newline) with the path the
// line was read from. It returns when ctx is done.
//
// Entries in paths are literal paths or glob patterns (anything containing one
// of "*?[" is expanded with filepath.Glob). Globs - and the existence of
// literal paths - are re-checked on every poll tick, so files created while the
// tailer runs are picked up. Files that already exist when TailFiles is called
// are followed from EOF, unless opts.FullRead is set; files discovered on later
// poll ticks are read from offset 0, because their content is new.
//
// Rotation and truncation are handled without losing or duplicating lines:
//
//   - rename + create (logrotate): the open descriptor still points at the
//     renamed file, so it is drained to EOF first, then closed, then the path's
//     new inode is opened and read from offset 0. If the new name is followed
//     too (app.log.1 with app.log*), the file is not closed but followed on
//     under that name.
//   - copytruncate / in-place truncation (pm2 truncates its logs on flush): the
//     size shrinks below the current offset while the inode stays the same.
//     This is expected behaviour, not an error; the file is seeked back to 0
//     and read again from the start.
//   - a file that disappears (ENOENT) is dropped once its descriptor is
//     drained; if the path reappears it is treated as a new file, read from
//     offset 0.
//
// Lines are emitted only when a newline is seen; trailing "\r\n" or "\n" is
// stripped. On rotation or truncation an unterminated partial line is dropped.
// With opts.NoFollow, a last line without a newline is emitted as well: nothing
// is read after it that could complete it.
//
// emit is always called from TailFiles' single internal goroutine, one line at
// a time, never concurrently - it does not need to be safe for concurrent use.
// It must not be nil. Per-file errors (a file that cannot be opened, a failed
// read, ...) are logged through utils.Logger and never stop the tailer; the
// function itself returns nil once ctx is cancelled and all file descriptors
// are closed.
func TailFiles(ctx context.Context, paths []string, opts TailOptions, emit func(line, path string, ref models.ContentRef)) error {
	if emit == nil {
		return fmt.Errorf("sources: TailFiles requires a non-nil emit callback")
	}

	poll := opts.Poll
	if poll <= 0 {
		poll = defaultPoll
	}

	t := &tailer{
		paths:    paths,
		opts:     opts,
		poll:     poll,
		emit:     emit,
		files:    map[string]*tailFile{},
		openErrs: map[string]string{},
	}

	// The initial expansion marks the files that already exist at start; they
	// follow from EOF unless FullRead is set.
	t.expand(true)

	if opts.NoFollow {
		// a snapshot load: drain what the files hold and return
		t.drainAll()
		t.closeAll()
		return nil
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		t.run(ctx)
	}()
	<-done
	return nil
}

// drainAll reads the files one at a time, in path order, until each reaches
// EOF. Interleaved chunked reads across files fight over the disk and the
// CPU during a backfill; sequential reads win on a small machine.
func (t *tailer) drainAll() {
	paths := make([]string, 0, len(t.files))
	for path := range t.files {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	for _, path := range paths {
		st := t.files[path]
		if st == nil {
			continue
		}
		for st.readAvail(t.emit) {
			// keep draining this file until it has nothing left
		}
		if t.opts.NoFollow && len(st.partial) > 0 {
			st.emitLine(st.partial, st.partialStart, t.emit)
			st.partial = nil
		}
	}
}

// run is the single internal goroutine: one pass per poll tick, sleeping on a
// timer between passes so a quiet file never busy-loops. All descriptors are
// closed before it returns.
func (t *tailer) run(ctx context.Context) {
	defer t.closeAll()

	timer := time.NewTimer(t.poll)
	defer timer.Stop()

	// a full read starts with the backfill: drain the files in sequence
	// before entering the interleaved follow loop
	if t.opts.FullRead {
		t.drainAll()
	}

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		t.processAll()

		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		timer.Reset(t.poll)
	}
}

// processAll expands the path list once more and processes every tracked file
// for this tick.
func (t *tailer) processAll() {
	for _, st := range t.files {
		t.checkPath(st)
	}
	t.followRenames()
	t.expand(false)

	for _, st := range t.files {
		if !t.processFile(st) {
			st.close()
			delete(t.files, st.path)
		}
	}
}

// followRenames moves the state of a file that was renamed to another followed
// path (app.log to app.log.1 with app.log*) to that path. Without it the file
// would count as a new one there and be read a second time from offset 0. One
// rotation can rename several files, each to the path of the next one, so all
// moves are collected before the first is made.
func (t *tailer) followRenames() {
	var stale []*tailFile
	for _, st := range t.files {
		if st.stale {
			stale = append(stale, st)
		}
	}
	if len(stale) == 0 {
		return
	}

	moves := map[string]*tailFile{}
	for _, path := range t.matches() {
		if st, ok := t.files[path]; ok && !st.stale {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		for _, st := range stale {
			if os.SameFile(st.info, info) {
				moves[path] = st
				break
			}
		}
	}

	for _, st := range moves {
		// what was written before the move belongs to the old path
		st.readAvail(t.emit)
		delete(t.files, st.path)
	}
	for path, st := range moves {
		if old, ok := t.files[path]; ok {
			// the rotation removed the file that had this path
			old.readAvail(t.emit)
			old.close()
		}
		st.path = path
		st.stale = false
		st.quiet = 0
		t.files[path] = st
	}
}

// processFile handles one poll tick for one tracked file. It returns false when
// the file's state must be dropped.
func (t *tailer) processFile(st *tailFile) bool {
	readAny := st.readAvail(t.emit)

	if !st.stale {
		return true
	}
	if readAny {
		st.quiet = 0
		return true
	}
	st.quiet++
	if st.quiet < rotateQuietTicks {
		// Keep the descriptor open for a little longer: the writer may still
		// put a last line into the rotated-out file.
		return true
	}

	// The rotated-out (or deleted) file has been drained to EOF. Switch to
	// whatever now lives at the path - a logrotate rename+create leaves a new
	// inode there, which is new content read from offset 0 - or drop the state
	// entirely if the path is gone. A path that reappears later is then
	// discovered as a new file, also read from offset 0.
	st.close()
	f, info, err := openTail(st.path)
	if err != nil {
		if !os.IsNotExist(err) {
			utils.Logger.WithFields(logrus.Fields{
				"path":  st.path,
				"error": err.Error(),
			}).Error("Tail: reopening file after rotation failed")
		}
		return false
	}

	st.f = f
	st.info = info
	st.offset = 0
	st.lastSize = info.Size()
	st.partial = nil
	st.partialStart = 0
	st.stale = false
	st.quiet = 0
	st.readErrLogged = false
	st.pin()

	// The new inode's content is new: read it right away instead of waiting
	// for the next tick.
	st.readAvail(t.emit)
	return true
}

// checkPath re-stats the path and detects rotation (the path now refers to a
// different inode) and in-place truncation (copytruncate, pm2 log flushing).
func (t *tailer) checkPath(st *tailFile) {
	if st.f == nil {
		return
	}

	info, err := os.Stat(st.path)
	if err != nil {
		if os.IsNotExist(err) {
			// The file is gone. Keep draining the open descriptor (it may hold
			// bytes that were written just before the file disappeared); the
			// state is dropped when nothing more shows up.
			st.markStale()
			return
		}
		utils.Logger.WithFields(logrus.Fields{
			"path":  st.path,
			"error": err.Error(),
		}).Error("Tail: checking file failed")
		return
	}

	if os.SameFile(st.info, info) {
		// Same inode we already have open. (This also resumes a file that
		// briefly disappeared and came back as the very same inode.)
		st.stale = false
		st.quiet = 0

		// In-place truncation: the size shrank below what was already consumed.
		// This is expected for copytruncate rotation and pm2 log flushing and
		// must not be treated as an error - the file is simply re-read from the
		// start, where the (new) post-truncation content lives.
		if info.Size() < st.offset || info.Size() < st.lastSize {
			utils.Logger.WithFields(logrus.Fields{
				"path": st.path,
			}).Debug("Tail: file truncated, reading it again from the start")

			if _, err := st.f.Seek(0, io.SeekStart); err != nil {
				utils.Logger.WithFields(logrus.Fields{
					"path":  st.path,
					"error": err.Error(),
				}).Error("Tail: seeking to start after truncation failed")
			}
			// the bytes at the old offsets changed meaning: rows that
			// reference them would read stale data, so those pins go dead
			if st.pins != nil {
				st.pins.Invalidate(st.path)
				if st.srcID != 0 {
					st.pins.ReleaseReader(st.srcID)
					st.srcID = 0
				}
				st.pin()
			}
			st.offset = 0
			st.partial = nil
			st.partialStart = 0
		}
		st.lastSize = info.Size()
		return
	}

	// rename + create rotation (logrotate): the open descriptor still points at
	// the renamed file, so keep draining it first - processFile swaps to the
	// new inode only once the old one has gone quiet.
	st.markStale()
}

// tailLinesOffset is the byte offset at which the file's last n lines start
// (0 when the file holds no more than n lines). It walks backwards from the
// end a chunk at a time counting newlines: the trailing newline of the last
// line is the terminator of that line, not a separator before it, so it is not
// counted. A file with no trailing newline ends mid-line and the last line is
// still counted.
func tailLinesOffset(f *os.File, size int64, n int64) int64 {
	if n <= 0 || size <= 0 {
		return 0
	}

	const chunk = 32 * 1024
	buf := make([]byte, chunk)
	pos := size

	// skip the final newline: it ends the last line rather than starting one
	var one [1]byte
	if _, err := f.ReadAt(one[:], pos-1); err == nil && one[0] == '\n' {
		pos--
	}

	remaining := n
	for pos > 0 {
		start := pos - chunk
		if start < 0 {
			start = 0
		}
		read, err := f.ReadAt(buf[:pos-start], start)
		if read == 0 {
			break
		}
		for i := read - 1; i >= 0; i-- {
			if buf[i] != '\n' {
				continue
			}
			remaining--
			if remaining == 0 {
				return start + int64(i) + 1
			}
		}
		pos = start
		if err != nil && err != io.EOF {
			utils.Logger.WithFields(logrus.Fields{"error": err.Error()}).Warn("Tail: reading backwards failed")
			break
		}
	}

	return 0
}

// expand discovers files to follow. Every entry in t.paths is either a literal
// path or a glob pattern, and both are re-evaluated on every poll tick so that
// files created while the tailer runs are picked up. initial marks the very
// first expansion: only the files found there follow from EOF (unless FullRead)
// - everything discovered later is read from the start because its content is
// new.
func (t *tailer) expand(initial bool) {
	for _, path := range t.matches() {
		t.track(path, initial)
	}
}

// matches returns the paths to follow right now: the literal paths and what the
// glob patterns match, without compressed files.
func (t *tailer) matches() []string {
	var paths []string
	for _, p := range t.paths {
		if strings.ContainsAny(p, "*?[") {
			matches, err := filepath.Glob(p)
			if err != nil {
				utils.Logger.WithFields(logrus.Fields{
					"pattern": p,
					"error":   err.Error(),
				}).Error("Tail: invalid glob pattern")
				continue
			}
			for _, match := range matches {
				// app.log* also matches app.log.1.gz, which holds no text lines
				if !compressedFile(match) {
					paths = append(paths, filepath.Clean(match))
				}
			}
			continue
		}
		paths = append(paths, filepath.Clean(p))
	}
	return paths
}

// track starts following path unless it is already tracked. Files that cannot
// be opened (yet) are simply re-tried on the next poll tick.
func (t *tailer) track(clean string, initial bool) {
	if _, ok := t.files[clean]; ok {
		return
	}

	f, info, err := openTail(clean)
	if err != nil {
		t.logOpenError(clean, err)
		return
	}
	delete(t.openErrs, clean)

	st := &tailFile{
		path:     clean,
		f:        f,
		info:     info,
		lastSize: info.Size(),
		pins:     t.opts.Pins,
		buf:      make([]byte, readBufSize),
	}
	st.pin()

	if initial {
		switch {
		case t.opts.TailLines > 0:
			// The last N lines only: the offset of the first of them (0 when
			// the file holds no more than N), and the descriptor reads from
			// there.
			st.offset = tailLinesOffset(f, info.Size(), t.opts.TailLines)
			if _, err := f.Seek(st.offset, io.SeekStart); err != nil {
				utils.Logger.WithFields(logrus.Fields{
					"path":  clean,
					"error": err.Error(),
				}).Error("Tail: seeking to the last lines failed")
				st.offset = info.Size()
				_, _ = f.Seek(st.offset, io.SeekStart)
			}
		case t.opts.FullRead:
			// FullRead leaves the offset at 0: the whole file.
		default:
			// The file already existed when the tailer started: follow it from
			// EOF, only new content is interesting.
			off, err := f.Seek(0, io.SeekEnd)
			if err != nil {
				utils.Logger.WithFields(logrus.Fields{
					"path":  clean,
					"error": err.Error(),
				}).Error("Tail: seeking to end of file failed")
				off = info.Size()
			}
			st.offset = off
		}
	}
	// Files discovered on later poll ticks keep offset 0 and are read from the
	// start: their content is new.

	utils.Logger.WithFields(logrus.Fields{
		"path":   clean,
		"offset": st.offset,
	}).Info("Tail: following file")

	t.files[clean] = st
}

// logOpenError logs a failed open once per distinct error per path: paths are
// re-tried on every poll tick and must not flood the log.
func (t *tailer) logOpenError(path string, err error) {
	msg := err.Error()
	if t.openErrs[path] == msg {
		return
	}
	t.openErrs[path] = msg

	fields := logrus.Fields{"path": path, "error": msg}
	if os.IsNotExist(err) {
		// A file that is not there (yet) is not a problem: it may appear later.
		utils.Logger.WithFields(fields).Debug("Tail: file not present")
		return
	}
	utils.Logger.WithFields(fields).Error("Tail: opening file failed")
}

// closeAll closes every tracked descriptor.
func (t *tailer) closeAll() {
	for _, st := range t.files {
		st.close()
	}
	t.files = map[string]*tailFile{}
}

// openTail opens path for tailing. Only regular files are followed: opening a
// FIFO would block the whole tailer and a directory cannot be read.
func openTail(path string) (*os.File, os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, nil, fmt.Errorf("sources: not a regular file: %s", path)
	}
	return f, info, nil
}

// markStale records that the path no longer refers to the open descriptor.
func (st *tailFile) markStale() {
	if !st.stale {
		st.stale = true
		st.quiet = 0
	}
}

// readAvail drains everything the descriptor has right now and emits the
// complete lines among it. It reports whether any new bytes were consumed.
func (st *tailFile) readAvail(emit func(line, path string, ref models.ContentRef)) bool {
	if st.f == nil {
		return false
	}

	readAny := false
	for {
		n, err := st.f.Read(st.buf)
		if n > 0 {
			readAny = true
			st.offset += int64(n)
			if len(st.partial) == 0 {
				// the pending buffer starts at the bytes just read
				st.partialStart = st.offset - int64(n)
			}
			st.partial = append(st.partial, st.buf[:n]...)
			st.flushLines(emit)
		}
		if err != nil {
			if err != io.EOF && !st.readErrLogged {
				st.readErrLogged = true
				utils.Logger.WithFields(logrus.Fields{
					"path":  st.path,
					"error": err.Error(),
				}).Error("Tail: reading file failed")
			}
			return readAny
		}
		if n == 0 {
			// Defensive: a read that yields nothing ends this pass. The next
			// poll tick tries again - no busy loop.
			return readAny
		}
	}
}

// flushLines emits every complete line in the partial buffer: everything up to
// the next '\n', with a trailing "\r\n" or "\n" stripped. What follows the last
// '\n' stays buffered until the rest of the line arrives.
func (st *tailFile) flushLines(emit func(line, path string, ref models.ContentRef)) {
	for {
		i := bytes.IndexByte(st.partial, '\n')
		if i < 0 {
			return
		}
		lineStart := st.partialStart
		line := st.partial[:i]
		st.partial = st.partial[i+1:]
		st.partialStart += int64(i + 1)
		st.emitLine(line, lineStart, emit)
	}
}

// emitLine emits one line that starts at the file offset start, without its
// newline and with a trailing "\r" stripped.
func (st *tailFile) emitLine(line []byte, start int64, emit func(line, path string, ref models.ContentRef)) {
	line = bytes.TrimSuffix(line, []byte("\r"))
	emit(string(line), st.path, st.sourceRef(start, len(line)))
}

// sourceRef is the file region of one emitted line, or the zero ref when the
// file is not pinned (the body store keeps a copy instead).
func (st *tailFile) sourceRef(off int64, length int) models.ContentRef {
	if st.srcID == 0 {
		return models.ContentRef{}
	}
	// every emitted line carries its own reference: it must survive the
	// tailer's reader closing the file before the row is even buffered
	st.pins.Acquire(st.srcID)
	return models.ContentRef{Seg: -int32(st.srcID), Off: off, Len: int32(length)}
}

// pin registers the open file with the source registry; a failed pin just
// means this file's bodies go to the body store.
func (st *tailFile) pin() {
	if st.pins == nil || st.f == nil {
		return
	}
	if id, ok := st.pins.Pin(st.path, st.info); ok {
		st.srcID = id
	}
}

// close closes the descriptor, if open. It is safe to call more than once.
func (st *tailFile) close() {
	if st.f == nil {
		return
	}
	// the reader's reference goes; buffered rows keep theirs until eviction
	if st.srcID != 0 {
		if st.pins != nil {
			st.pins.ReleaseReader(st.srcID)
		}
		st.srcID = 0
	}
	if err := st.f.Close(); err != nil {
		utils.Logger.WithFields(logrus.Fields{
			"path":  st.path,
			"error": err.Error(),
		}).Error("Tail: closing file failed")
	}
	st.f = nil
}
