package sources

import (
	"context"
	"fmt"
	"github.com/logdyhq/logdy-core/contentstore"
	"github.com/logdyhq/logdy-core/models"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tailTestPoll is short so tests run fast; assertions below use generous
// timeouts and never depend on tick timing being exact.
const tailTestPoll = 10 * time.Millisecond

// tailCapture is one emit() call captured by the tests.
type tailCapture struct {
	path string
	line string
	ref  models.ContentRef
}

// tailRecorder collects emit() calls. emit is called from the tailer's single
// goroutine while the test goroutine reads the records, hence the mutex.
type tailRecorder struct {
	mu  sync.Mutex
	got []tailCapture
}

func (r *tailRecorder) emit(line, path string, ref models.ContentRef) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, tailCapture{path: path, line: line, ref: ref})
}

func (r *tailRecorder) records() []tailCapture {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]tailCapture(nil), r.got...)
}

// startTailer runs TailFiles in the background and registers cleanup that
// cancels it and asserts it returned nil.
func startTailer(t *testing.T, paths []string, opts TailOptions, emit func(line, path string, ref models.ContentRef)) {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- TailFiles(ctx, paths, opts, emit)
	}()

	t.Cleanup(func() {
		cancel()
		select {
		case err := <-errCh:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Error("TailFiles did not return after context cancellation")
		}
	})
}

// tailAppend appends content to a file, creating it when missing.
func tailAppend(t *testing.T, path, content string) {
	t.Helper()

	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	require.NoError(t, err)
	defer f.Close()

	_, err = f.WriteString(content)
	require.NoError(t, err)
}

// tailExpect waits until the recorder holds exactly the wanted records - no
// more, no fewer - and then keeps watching briefly to make sure no duplicate or
// stray line arrives afterwards.
func tailExpect(t *testing.T, r *tailRecorder, want []tailCapture) {
	t.Helper()

	require.Eventually(t, func() bool {
		return reflect.DeepEqual(r.records(), want)
	}, 5*time.Second, tailTestPoll, "records never matched %v", want)

	time.Sleep(200 * time.Millisecond)
	require.Equal(t, want, r.records())
}

// tailQuiet asserts that nothing at all is emitted for the given duration.
func tailQuiet(t *testing.T, r *tailRecorder, d time.Duration) {
	t.Helper()

	time.Sleep(d)
	require.Empty(t, r.records())
}

func TestTailFilesFollowsFromEndByDefault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(path, []byte("old1\nold2\n"), 0o644))

	rec := &tailRecorder{}
	startTailer(t, []string{path}, TailOptions{Poll: tailTestPoll}, rec.emit)

	// Pre-existing content must NOT be followed without FullRead.
	tailQuiet(t, rec, 8*tailTestPoll)

	tailAppend(t, path, "new1\n")
	tailExpect(t, rec, []tailCapture{{path: path, line: "new1"}})
}

func TestTailFilesFullReadEmitsExistingContent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(path, []byte("old1\nold2\n"), 0o644))

	rec := &tailRecorder{}
	startTailer(t, []string{path}, TailOptions{FullRead: true, Poll: tailTestPoll}, rec.emit)

	tailExpect(t, rec, []tailCapture{
		{path: path, line: "old1"},
		{path: path, line: "old2"},
	})

	tailAppend(t, path, "new1\n")
	tailExpect(t, rec, []tailCapture{
		{path: path, line: "old1"},
		{path: path, line: "old2"},
		{path: path, line: "new1"},
	})
}

func TestTailFilesGlobPicksUpFilesCreatedLater(t *testing.T) {
	dir := t.TempDir()
	pattern := filepath.Join(dir, "*.log")

	first := filepath.Join(dir, "first.log")
	require.NoError(t, os.WriteFile(first, []byte("first-old\n"), 0o644))

	rec := &tailRecorder{}
	startTailer(t, []string{pattern}, TailOptions{Poll: tailTestPoll}, rec.emit)

	// first.log existed at start and is followed from EOF.
	tailQuiet(t, rec, 8*tailTestPoll)

	// A file created while running matches the glob and is read from the very
	// beginning: its content is new.
	second := filepath.Join(dir, "second.log")
	require.NoError(t, os.WriteFile(second, []byte("hello\nworld\n"), 0o644))

	tailExpect(t, rec, []tailCapture{
		{path: second, line: "hello"},
		{path: second, line: "world"},
	})
}

func TestTailFilesLiteralPathCreatedLater(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "late.log") // does not exist yet

	rec := &tailRecorder{}
	startTailer(t, []string{path}, TailOptions{Poll: tailTestPoll}, rec.emit)

	tailQuiet(t, rec, 8*tailTestPoll)

	require.NoError(t, os.WriteFile(path, []byte("late1\nlate2\n"), 0o644))
	tailExpect(t, rec, []tailCapture{
		{path: path, line: "late1"},
		{path: path, line: "late2"},
	})
}

func TestTailFilesRenameCreateRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(path, []byte("old1\n"), 0o644))

	rec := &tailRecorder{}
	startTailer(t, []string{path}, TailOptions{Poll: tailTestPoll}, rec.emit)
	tailQuiet(t, rec, 4*tailTestPoll)

	tailAppend(t, path, "old2\n")
	tailExpect(t, rec, []tailCapture{{path: path, line: "old2"}})

	// Write a line, then rotate logrotate-style: rename + create. The line
	// written before the rename must not be lost...
	tailAppend(t, path, "old3\n")
	rotated := path + ".1"
	require.NoError(t, os.Rename(path, rotated))
	// ...and neither may a line the writer puts into the renamed file right
	// after the rotation: the open descriptor is drained to EOF first.
	tailAppend(t, rotated, "old4\n")

	require.NoError(t, os.WriteFile(path, []byte("new1\n"), 0o644))
	tailAppend(t, path, "new2\n")

	// Everything read through the tracked path: the rotated-in file's lines
	// are read from offset 0, in order, exactly once.
	tailExpect(t, rec, []tailCapture{
		{path: path, line: "old2"},
		{path: path, line: "old3"},
		{path: path, line: "old4"},
		{path: path, line: "new1"},
		{path: path, line: "new2"},
	})
}

// logrotate compresses a rotated file to a name that the pattern matches too.
func TestTailFilesGlobSkipsCompressedFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(path, []byte("one\n"), 0o644))
	require.NoError(t, os.WriteFile(path+".2.gz", []byte("compressed before\n"), 0o644))

	rec := &tailRecorder{}
	startTailer(t, []string{path + "*"}, TailOptions{Poll: tailTestPoll, FullRead: true}, rec.emit)
	require.Eventually(t, func() bool { return len(rec.records()) > 0 }, 5*time.Second, tailTestPoll)

	require.NoError(t, os.WriteFile(path+".1.gz", []byte("compressed later\n"), 0o644))
	time.Sleep(10 * tailTestPoll)
	tailAppend(t, path, "two\n")
	require.Eventually(t, func() bool {
		records := rec.records()
		return records[len(records)-1].line == "two"
	}, 5*time.Second, tailTestPoll)

	var lines []string
	for _, r := range rec.records() {
		lines = append(lines, r.line)
	}
	require.Equal(t, []string{"one", "two"}, lines)
}

// The pattern also matches the rotated files, which a rotation renames in turn.
func TestTailFilesRotationWithinGlob(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(path, []byte("before\n"), 0o644))

	rec := &tailRecorder{}
	startTailer(t, []string{path + "*"}, TailOptions{Poll: tailTestPoll}, rec.emit)
	tailQuiet(t, rec, 4*tailTestPoll)

	expectLines := func(want ...string) {
		t.Helper()
		lines := func() (got []string) {
			for _, r := range rec.records() {
				got = append(got, r.line)
			}
			return got
		}
		require.Eventually(t, func() bool { return len(lines()) >= len(want) }, 5*time.Second, tailTestPoll)
		time.Sleep(10 * tailTestPoll)
		require.Equal(t, want, lines())
	}

	// Two rotated files are kept: the third rotation removes one.
	var want []string
	for i := 1; i <= 3; i++ {
		tailAppend(t, path, fmt.Sprintf("written %d\n", i))
		_ = os.Remove(path + ".2")
		_ = os.Rename(path+".1", path+".2")
		require.NoError(t, os.Rename(path, path+".1"))
		require.NoError(t, os.WriteFile(path, []byte(fmt.Sprintf("created %d\n", i)), 0o644))

		want = append(want, fmt.Sprintf("written %d", i), fmt.Sprintf("created %d", i))
		expectLines(want...)
	}

	// A writer that still has the renamed file open.
	tailAppend(t, path+".1", "late\n")
	expectLines(append(want, "late")...)
	records := rec.records()
	require.Equal(t, path+".1", records[len(records)-1].path)
}

func TestTailFilesCopyTruncate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")

	// Enough pre-truncation content that the offset after reading it is far
	// above the size of the post-truncation content: detection via
	// size < offset is then deterministic regardless of tick timing.
	var oldLines []string
	for i := 0; i < 30; i++ {
		oldLines = append(oldLines, fmt.Sprintf("old-line-%02d-aaaaaaaaaa", i))
	}
	require.NoError(t, os.WriteFile(path, []byte(strings.Join(oldLines, "\n")+"\n"), 0o644))

	rec := &tailRecorder{}
	startTailer(t, []string{path}, TailOptions{FullRead: true, Poll: tailTestPoll}, rec.emit)

	want := make([]tailCapture, 0, len(oldLines))
	for _, l := range oldLines {
		want = append(want, tailCapture{path: path, line: l})
	}
	tailExpect(t, rec, want)

	// copytruncate: same inode, truncated to 0, then new content.
	require.NoError(t, os.Truncate(path, 0))
	tailAppend(t, path, "new1\nnew2\n")

	// The old lines must not be re-emitted (no duplicates), the new ones must
	// be emitted exactly once and no partial-line garbage may leak through.
	want = append(want, tailCapture{path: path, line: "new1"}, tailCapture{path: path, line: "new2"})
	tailExpect(t, rec, want)
}

func TestTailFilesPm2StyleRepeatedTruncation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")

	// pm2 truncates its logs in place on flush and keeps appending afterwards -
	// repeatedly, with the inode staying the same. Each batch is written after
	// a truncation and is smaller than the content read before it, so the
	// size < offset truncation check always fires.
	batch1 := make([]string, 0, 20)
	for i := 0; i < 20; i++ {
		batch1 = append(batch1, fmt.Sprintf("flush1-%02d-aaaaaaaaaaaa", i))
	}
	batch2 := make([]string, 0, 5)
	for i := 0; i < 5; i++ {
		batch2 = append(batch2, fmt.Sprintf("flush2-%02d-aaaaaaaaaaaa", i))
	}
	batch3 := []string{"flush3-00-aaaaaaaaaaaa"}

	require.NoError(t, os.WriteFile(path, []byte(strings.Join(batch1, "\n")+"\n"), 0o644))

	rec := &tailRecorder{}
	startTailer(t, []string{path}, TailOptions{FullRead: true, Poll: tailTestPoll}, rec.emit)

	want := make([]tailCapture, 0, 26)
	for _, l := range batch1 {
		want = append(want, tailCapture{path: path, line: l})
	}
	tailExpect(t, rec, want)

	require.NoError(t, os.Truncate(path, 0))
	tailAppend(t, path, strings.Join(batch2, "\n")+"\n")
	for _, l := range batch2 {
		want = append(want, tailCapture{path: path, line: l})
	}
	tailExpect(t, rec, want)

	require.NoError(t, os.Truncate(path, 0))
	tailAppend(t, path, strings.Join(batch3, "\n")+"\n")
	for _, l := range batch3 {
		want = append(want, tailCapture{path: path, line: l})
	}

	// Exactly the three batches: each line once, no re-reads after truncation.
	tailExpect(t, rec, want)
}

func TestTailFilesStripsCRLF(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(path, nil, 0o644))

	rec := &tailRecorder{}
	startTailer(t, []string{path}, TailOptions{Poll: tailTestPoll}, rec.emit)
	tailQuiet(t, rec, 4*tailTestPoll)

	tailAppend(t, path, "a\r\nb\r\n")
	tailExpect(t, rec, []tailCapture{
		{path: path, line: "a"},
		{path: path, line: "b"},
	})

	tailAppend(t, path, "c\n")
	tailExpect(t, rec, []tailCapture{
		{path: path, line: "a"},
		{path: path, line: "b"},
		{path: path, line: "c"},
	})
}

func TestTailFilesPartialLineEmittedWhenCompleted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(path, nil, 0o644))

	rec := &tailRecorder{}
	startTailer(t, []string{path}, TailOptions{Poll: tailTestPoll}, rec.emit)
	tailQuiet(t, rec, 4*tailTestPoll)

	// An unterminated line is not emitted...
	tailAppend(t, path, "hel")
	tailQuiet(t, rec, 8*tailTestPoll)

	// ...only once its newline arrives, as exactly one line.
	tailAppend(t, path, "lo\nwor")
	tailExpect(t, rec, []tailCapture{{path: path, line: "hello"}})

	tailAppend(t, path, "ld!\n")
	tailExpect(t, rec, []tailCapture{
		{path: path, line: "hello"},
		{path: path, line: "world!"},
	})
}

func TestTailFilesDeletedThenRecreated(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(path, []byte("gone1\n"), 0o644))

	rec := &tailRecorder{}
	startTailer(t, []string{path}, TailOptions{FullRead: true, Poll: tailTestPoll}, rec.emit)
	tailExpect(t, rec, []tailCapture{{path: path, line: "gone1"}})

	// The file disappears and comes back: the reappearing file is a new file,
	// read from offset 0, exactly once.
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.WriteFile(path, []byte("back1\nback2\n"), 0o644))

	tailExpect(t, rec, []tailCapture{
		{path: path, line: "gone1"},
		{path: path, line: "back1"},
		{path: path, line: "back2"},
	})
}

func TestTailFilesPerFileErrorsDoNotStopTheTailer(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.log")
	sub := filepath.Join(dir, "sub")
	require.NoError(t, os.Mkdir(sub, 0o755)) // a directory is not a regular file
	good := filepath.Join(dir, "good.log")
	require.NoError(t, os.WriteFile(good, nil, 0o644))

	rec := &tailRecorder{}
	startTailer(t, []string{missing, sub, good}, TailOptions{Poll: tailTestPoll}, rec.emit)
	tailQuiet(t, rec, 4*tailTestPoll)

	tailAppend(t, good, "ok\n")
	tailExpect(t, rec, []tailCapture{{path: good, line: "ok"}})
}

func TestTailFilesCancelReturnsNilAndStopsEmitting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(path, nil, 0o644))

	rec := &tailRecorder{}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- TailFiles(ctx, []string{path}, TailOptions{Poll: tailTestPoll}, rec.emit)
	}()

	// Let the tailer start before writing, so the line is new content and not
	// pre-existing file content followed from EOF.
	tailQuiet(t, rec, 4*tailTestPoll)

	tailAppend(t, path, "x\n")
	require.Eventually(t, func() bool {
		return len(rec.records()) == 1
	}, 5*time.Second, tailTestPoll)

	cancel()
	select {
	case err := <-errCh:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("TailFiles did not return after context cancellation")
	}

	// Everything is closed: appends after the return are never emitted.
	tailAppend(t, path, "after\n")
	time.Sleep(8 * tailTestPoll)
	require.Equal(t, []tailCapture{{path: path, line: "x"}}, rec.records())
}

func TestTailFilesDefaultPollInterval(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(path, []byte("fast\n"), 0o644))

	// Poll: 0 falls back to the 300ms default; still well within timeout.
	rec := &tailRecorder{}
	startTailer(t, []string{path}, TailOptions{FullRead: true}, rec.emit)

	tailExpect(t, rec, []tailCapture{{path: path, line: "fast"}})
}

// With a pin registry, every emitted line carries the byte region it came
// from, so the buffer can read the body in place.
func TestTailEmitsSourceRefs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(path, []byte("first line\nsecond line\r\nthird\n"), 0644))

	pins := contentstore.NewSources()
	defer pins.Close()

	rec := &tailRecorder{}
	startTailer(t, []string{path}, TailOptions{Poll: tailTestPoll, FullRead: true, Pins: pins}, rec.emit)

	// the second line's \r before the newline is trimmed from the body and
	// from the referenced region
	tailExpect(t, rec, []tailCapture{
		{path: path, line: "first line", ref: models.ContentRef{Seg: -1, Off: 0, Len: 10}},
		{path: path, line: "second line", ref: models.ContentRef{Seg: -1, Off: 11, Len: 11}},
		{path: path, line: "third", ref: models.ContentRef{Seg: -1, Off: 24, Len: 5}},
	})

	records := rec.records()
	require.Len(t, records, 3)

	raw, err := os.ReadFile(path)
	require.NoError(t, err)

	expect := []struct {
		line string
		off  int64
	}{
		{"first line", 0},
		{"second line", 11}, // the \r before the newline is not part of the body
		{"third", 24},
	}
	for i, e := range expect {
		assert.Equal(t, e.line, records[i].line)
		ref := records[i].ref
		require.Less(t, ref.Seg, int32(0), "a pinned line carries its source ref")
		assert.Equal(t, e.off, ref.Off, "line %d offset", i)
		assert.Equal(t, e.line, string(raw[ref.Off:ref.Off+int64(ref.Len)]), "the ref reads the line back")
	}
}

// TailLines starts an existing file at its last N lines: the whole read is not
// needed for a big rotated log, and the new lines still follow.
func TestTailFilesStartsAtTheLastLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(path, []byte("l1\nl2\nl3\nl4\nl5\n"), 0o644))

	rec := &tailRecorder{}
	startTailer(t, []string{path}, TailOptions{TailLines: 3, Poll: tailTestPoll}, rec.emit)

	tailExpect(t, rec, []tailCapture{
		{path: path, line: "l3"},
		{path: path, line: "l4"},
		{path: path, line: "l5"},
	})

	tailAppend(t, path, "l6\n")
	tailExpect(t, rec, []tailCapture{
		{path: path, line: "l3"},
		{path: path, line: "l4"},
		{path: path, line: "l5"},
		{path: path, line: "l6"},
	})
}

// A snapshot load reads each file once, so a last line without a newline is
// complete.
func TestTailFilesNoFollowEmitsAnUnterminatedLastLine(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.log"), filepath.Join(dir, "b.log")
	require.NoError(t, os.WriteFile(a, []byte("a1\na2"), 0o644))
	require.NoError(t, os.WriteFile(b, []byte("b1\r\nb2\r"), 0o644))
	pins := contentstore.NewSources()
	defer pins.Close()

	load := func(opts TailOptions) *tailRecorder {
		rec := &tailRecorder{}
		opts.NoFollow, opts.Pins = true, pins
		require.NoError(t, TailFiles(context.Background(), []string{a, b}, opts, rec.emit))
		return rec
	}

	got := load(TailOptions{FullRead: true}).records()
	var lines []string
	for _, rec := range got {
		lines = append(lines, rec.line)
		body, err := pins.Get(uint32(-rec.ref.Seg), rec.ref.Off, rec.ref.Len)
		require.NoError(t, err)
		assert.Equal(t, rec.line, string(body), "the ref reads the line back")
	}
	assert.Equal(t, []string{"a1", "a2", "b1", "b2"}, lines)

	got = load(TailOptions{TailLines: 1}).records()
	require.Len(t, got, 2)
	assert.Equal(t, "a2", got[0].line)
	assert.Equal(t, "b2", got[1].line)
}

// tailLinesOffset: the trailing newline ends the last line (it is not a
// separator before it), a file of N lines or fewer starts at 0, and a file
// with no trailing newline still counts its last line.
func TestTailLinesOffset(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name    string
		content string
		n       int64
		want    string
	}{
		{"last three of five", "l1\nl2\nl3\nl4\nl5\n", 3, "l3\nl4\nl5\n"},
		{"last line", "a\nb\nc\n", 1, "c\n"},
		{"whole file when fewer lines", "a\nb\n", 5, "a\nb\n"},
		{"no trailing newline", "a\nb\nc", 1, "c"},
		{"no trailing newline, two", "a\nb\nc", 2, "b\nc"},
		{"empty file", "", 2, ""},
		{"n zero", "a\nb\n", 0, "a\nb\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_"))
			require.NoError(t, os.WriteFile(path, []byte(tc.content), 0o644))
			f, err := os.Open(path)
			require.NoError(t, err)
			defer f.Close()
			info, err := f.Stat()
			require.NoError(t, err)

			off := tailLinesOffset(f, info.Size(), tc.n)
			assert.Equal(t, tc.want, tc.content[off:])
		})
	}
}
