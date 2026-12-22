package sources

import (
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The picker lists what can actually be loaded: existing files only. A source
// whose config exists but whose log files do not (mysql without mysql) shows
// an empty list — the honest answer to "is this really here?".
func TestFileItemsListOnlyExistingFiles(t *testing.T) {
	dir := t.TempDir()
	mk := func(name string) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte("x"), 0644))
		return p
	}
	access := mk("access.log")
	vhost := mk("shop.access.log")
	mk("error.log")

	d, err := ParseDescriptor([]byte(`
source: nginx
detect: [{file: ` + filepath.Join(dir, "nginx.conf") + `}]
read:
  type: tail
  paths: ["` + access + `", "` + filepath.Join(dir, "missing.log") + `"]
list:
  files: ["` + filepath.Join(dir, "*.log") + `"]
parse: {type: plain}
`))
	require.NoError(t, err)

	items := Items(d)
	ids := []string{}
	for _, it := range items {
		ids = append(ids, it.ID)
		assert.Equal(t, "file", it.Kind)
		assert.Equal(t, filepath.Base(it.ID), it.Label)
	}

	assert.Equal(t, []string{
		access,
		filepath.Join(dir, "error.log"),
		vhost,
	}, ids, "every existing file is offered (sorted), the missing one is not")

	// the picker says what loading means before it happens
	for _, it := range items {
		assert.Equal(t, int64(1), it.Size, "%s reports its size", it.ID)
		assert.Positive(t, it.Modified, "%s reports its modification time", it.ID)
	}

	// no files at all: matched but nothing to load
	dEmpty, err := ParseDescriptor([]byte(`
source: mysql
detect: [{dir: /etc}]
read:
  type: tail
  paths: ["` + filepath.Join(dir, "no-such-dir", "*.log") + `"]
parse: {type: plain}
`))
	require.NoError(t, err)
	assert.Empty(t, Items(dEmpty), "a source with no files on disk has nothing to load")
}

// AttachItems restricts the tail to the picked files and reports them.
func TestAttachItemsReadsOnlyThePickedFiles(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.log")
	b := filepath.Join(dir, "b.log")
	require.NoError(t, os.WriteFile(a, []byte("from a\n"), 0644))
	require.NoError(t, os.WriteFile(b, []byte("from b\n"), 0644))

	d, err := ParseDescriptor([]byte(`
source: custom
detect: [{dir: ` + dir + `}]
read:
  type: tail
  full_read: true
  paths: ["` + filepath.Join(dir, "*.log") + `"]
parse: {type: plain}
`))
	require.NoError(t, err)

	reg := &Registry{byName: map[string]*Descriptor{"custom": d}, order: []string{"custom"}, overridden: map[string]string{}}
	ch := make(chan models.Message, 8)
	mgr := NewManager(ch, reg)
	defer mgr.Close()

	info, err := mgr.AttachItems("custom", []string{a}, true)
	require.NoError(t, err)
	assert.Equal(t, []string{a}, info.Items)

	msg := <-ch
	assert.Equal(t, "from a", msg.Content)
	select {
	case m := <-ch:
		t.Fatalf("the unpicked file was read: %q", m.Content)
	default:
	}
}

// Picked items load their existing content even when the descriptor follows
// from EOF: "the files I select" means their lines, not just their future
// ones (the source limits keep the history bounded).
func TestAttachItemsLoadsExistingContent(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.log")
	require.NoError(t, os.WriteFile(a, []byte("history line\n"), 0644))

	d, err := ParseDescriptor([]byte(`
source: custom
detect: [{dir: ` + dir + `}]
read:
  type: tail
  paths: ["` + a + `"]
parse: {type: plain}
`))
	require.NoError(t, err)

	reg := &Registry{byName: map[string]*Descriptor{"custom": d}, order: []string{"custom"}, overridden: map[string]string{}}
	ch := make(chan models.Message, 4)
	mgr := NewManager(ch, reg)
	defer mgr.Close()

	_, err = mgr.AttachItems("custom", []string{a}, true)
	require.NoError(t, err)

	select {
	case msg := <-ch:
		assert.Equal(t, "history line", msg.Content)
	case <-time.After(5 * time.Second):
		t.Fatal("the picked file's existing content was never loaded")
	}
}

// Picking a file that is not there fails loudly: tailing a typo would
// silently read nothing forever.
func TestAttachItemsRejectsMissingFiles(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.log")
	require.NoError(t, os.WriteFile(a, []byte("x\n"), 0644))

	d, err := ParseDescriptor([]byte(`
source: custom
detect: [{dir: ` + dir + `}]
read:
  type: tail
  paths: ["` + a + `"]
parse: {type: plain}
`))
	require.NoError(t, err)

	reg := &Registry{byName: map[string]*Descriptor{"custom": d}, order: []string{"custom"}, overridden: map[string]string{}}
	mgr := NewManager(make(chan models.Message, 4), reg)
	defer mgr.Close()

	_, err = mgr.AttachItems("custom", []string{filepath.Join(dir, "missing.log")}, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown item")
}

// A pick may only name items the source's detection lists: an arbitrary path
// must not turn the attach API into a read of any file the process can open.
func TestAttachItemsRejectsPathsTheDetectionDoesNotList(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.log")
	b := filepath.Join(dir, "b.log")
	require.NoError(t, os.WriteFile(a, []byte("from a\n"), 0644))
	require.NoError(t, os.WriteFile(b, []byte("from b\n"), 0644))

	d, err := ParseDescriptor([]byte(`
source: custom
detect: [{dir: ` + dir + `}]
read:
  type: tail
  paths: ["` + a + `"]
parse: {type: plain}
`))
	require.NoError(t, err)

	reg := &Registry{byName: map[string]*Descriptor{"custom": d}, order: []string{"custom"}, overridden: map[string]string{}}
	mgr := NewManager(make(chan models.Message, 4), reg)
	defer mgr.Close()

	// b.log exists and is readable, but the source's detection lists only a.log
	_, err = mgr.AttachItems("custom", []string{b}, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown item")

	_, err = mgr.AttachItems("custom", []string{"/etc/hosts"}, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown item")
}

// A picked load counts the files' lines so the panel can show how much of a
// file has been loaded.
func TestAttachmentCountsTotalLines(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.log")
	body := "one\ntwo\nthree\nfour\n"
	require.NoError(t, os.WriteFile(a, []byte(body), 0644))

	d, err := ParseDescriptor([]byte(`
source: custom
detect: [{dir: ` + dir + `}]
read:
  type: tail
  full_read: true
  paths: ["` + a + `"]
parse: {type: plain}
`))
	require.NoError(t, err)

	reg := &Registry{byName: map[string]*Descriptor{"custom": d}, order: []string{"custom"}, overridden: map[string]string{}}
	mgr := NewManager(make(chan models.Message, 8), reg)
	defer mgr.Close()

	info, err := mgr.AttachItems("custom", []string{a}, true)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		latest := mgr.Attachments()
		require.Len(t, latest, 1)
		return latest[0].TotalLines == 4
	}, 5*time.Second, 10*time.Millisecond, "the total line count lands (info: %+v)", info)
}

// The wizard's raw material: a sample of the file plus the field paths a
// column can be built from, typed by their values.
func TestSampleFieldsInfersColumns(t *testing.T) {
	lines := []string{
		`{"timestamp":"2026-12-08T22:59:55.657Z","level":"debug","message":"updateOne","context":{"operationName":"insertMany","duration":4},"prefix":"main"}`,
		`{"timestamp":"2026-12-08T23:00:01.000Z","level":"info","message":"Request","context":{"operationName":"find","duration":1},"prefix":"main"}`,
		`not json at all`,
	}

	fields := SampleFields(lines)
	byPath := map[string]FieldSample{}
	for _, f := range fields {
		byPath[f.Path] = f
	}

	assert.Equal(t, "timestamp", byPath["timestamp"].Kind)
	assert.Equal(t, "debug", byPath["level"].Sample)
	assert.Equal(t, "number", byPath["context.duration"].Kind)
	assert.Equal(t, "insertMany", byPath["context.operationName"].Sample)
	assert.NotContains(t, byPath, "not json at all", "non-json lines contribute nothing")
}

// ---------------------------------------------------------------------------
// item enumeration and sampling
// ---------------------------------------------------------------------------

func parseTestDescriptor(t *testing.T, yaml string) *Descriptor {
	t.Helper()
	d, err := ParseDescriptor([]byte(yaml))
	require.NoError(t, err)
	return d
}

// exec, stream and push sources attach whole: there is nothing to pick.
func TestItemsNonPickableReadTypes(t *testing.T) {
	for _, yaml := range []string{
		`
source: execsrc
detect: [{dir: .}]
read:
  type: exec
  cmd: "true"
parse: {type: plain}
`,
		`
source: streamsrc
detect: [{dir: .}]
read:
  type: stream
  stream: docker
parse: {type: plain}
`,
		`
source: pushsrc
detect: [{dir: .}]
read:
  type: push
  push: syslog
parse: {type: plain}
`,
	} {
		d := parseTestDescriptor(t, yaml)
		assert.Nil(t, Items(d), "source %s", d.Source)
	}
}

// stubUnitListing replaces the systemctl seam and clears the listing cache for
// one test, restoring both afterwards.
func stubUnitListing(t *testing.T, fn func() ([]byte, error)) {
	t.Helper()
	origFn := listSystemctlUnits
	unitsMu.Lock()
	origCached, origAt := unitsCached, unitsAt
	unitsCached, unitsAt = nil, time.Time{}
	unitsMu.Unlock()
	listSystemctlUnits = fn
	t.Cleanup(func() {
		unitsMu.Lock()
		unitsCached, unitsAt = origCached, origAt
		unitsMu.Unlock()
		listSystemctlUnits = origFn
	})
}

func TestUnitItemsSortsAndCaches(t *testing.T) {
	calls := 0
	stubUnitListing(t, func() ([]byte, error) {
		calls++
		return []byte("UNIT LOAD ACTIVE SUB DESCRIPTION\n\n" +
			"ssh.service loaded active running OpenSSH\n" +
			"api.service loaded active running API\n"), nil
	})

	items := unitItems()
	require.Equal(t, []Item{
		{ID: "api.service", Kind: "unit", Label: "api"},
		{ID: "ssh.service", Kind: "unit", Label: "ssh"},
	}, items)
	require.Equal(t, 1, calls)

	require.Equal(t, items, unitItems())
	require.Equal(t, 1, calls, "a second call within the window uses the cache")

	// Age the cache past its 30s window: the next call shells out again.
	unitsMu.Lock()
	unitsAt = time.Now().Add(-31 * time.Second)
	unitsMu.Unlock()
	listSystemctlUnits = func() ([]byte, error) {
		calls++
		return []byte("worker.service loaded active running Worker\n"), nil
	}
	refreshed := unitItems()
	require.Equal(t, []Item{{ID: "worker.service", Kind: "unit", Label: "worker"}}, refreshed)
	require.Equal(t, 2, calls)
}

func TestUnitItemsErrorYieldsNil(t *testing.T) {
	stubUnitListing(t, func() ([]byte, error) {
		return nil, errors.New("no systemd here")
	})
	assert.Nil(t, unitItems(), "an unavailable systemctl yields no items, not an error")
}

func TestItemsJournalUsesUnitListing(t *testing.T) {
	stubUnitListing(t, func() ([]byte, error) {
		return []byte("api.service loaded active running API\n"), nil
	})
	d := parseTestDescriptor(t, `
source: journal
detect: [{dir: .}]
read:
  type: journal
parse: {type: plain}
`)
	assert.Equal(t, []Item{{ID: "api.service", Kind: "unit", Label: "api"}}, Items(d))
}

// Rotated compressed siblings are not text: the picker does not offer them.
func TestFileItemsSkipsCompressedFiles(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "api.log")
	gz := filepath.Join(dir, "api.log.gz")
	zst := filepath.Join(dir, "api.log.zst")
	for _, p := range []string{plain, gz, zst} {
		require.NoError(t, os.WriteFile(p, []byte("x"), 0644))
	}

	d := parseTestDescriptor(t, `
source: custom
detect: [{dir: `+dir+`}]
read:
  type: tail
  paths: ["`+plain+`", "`+gz+`", "`+zst+`"]
parse: {type: plain}
`)
	items := Items(d)
	require.Len(t, items, 1)
	assert.Equal(t, plain, items[0].ID)
}

func TestCompressedFile(t *testing.T) {
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"access.log.gz", true},
		{"access.GZ", true},
		{"access.log.10.gz", true},
		{"access.log.zst", true},
		{"access.log.bz2", true},
		{"access.log.xz", true},
		{"access.log.zip", true},
		{"access.log", false},
		{"access.log.10", false},
	} {
		assert.Equal(t, tc.want, compressedFile(tc.path), tc.path)
	}
}

// fakeFileInfo is an os.FileInfo whose Sys() is whatever the test wants.
type fakeFileInfo struct {
	sys any
}

func (fakeFileInfo) Name() string       { return "fake.log" }
func (fakeFileInfo) Size() int64        { return 0 }
func (fakeFileInfo) Mode() os.FileMode  { return 0 }
func (fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any         { return f.sys }

type fakeTimespec struct {
	Sec, Nsec int64
}

func TestCreatedMillis(t *testing.T) {
	const sec = int64(1_797_000_000)
	const nsec = int64(123_000_000)
	want := time.Unix(sec, nsec).UnixMilli()

	// nil and non-conforming Sys values are unknown, not panics
	assert.Equal(t, int64(0), createdMillis(nil))
	assert.Equal(t, int64(0), createdMillis(fakeFileInfo{}), "Sys() == nil")
	assert.Equal(t, int64(0), createdMillis(fakeFileInfo{sys: int64(7)}), "Sys() is not a struct")
	assert.Equal(t, int64(0), createdMillis(fakeFileInfo{sys: struct{ Other int }{}}),
		"no creation field")
	assert.Equal(t, int64(0), createdMillis(fakeFileInfo{sys: struct {
		Ctim struct{ Nsec int64 }
	}{}}), "a time field without Sec is unusable")

	// pointer and value structs, and the Linux/macOS field spellings
	assert.Equal(t, want, createdMillis(fakeFileInfo{sys: &struct {
		Ctim fakeTimespec
	}{Ctim: fakeTimespec{Sec: sec, Nsec: nsec}}}))
	assert.Equal(t, want, createdMillis(fakeFileInfo{sys: struct {
		Ctimespec fakeTimespec
	}{Ctimespec: fakeTimespec{Sec: sec, Nsec: nsec}}}))
	assert.Equal(t, want, createdMillis(fakeFileInfo{sys: struct {
		Birthtimespec fakeTimespec
	}{Birthtimespec: fakeTimespec{Sec: sec, Nsec: nsec}}}))

	// a field with only seconds still yields a millisecond timestamp
	assert.Equal(t, sec*1000, createdMillis(fakeFileInfo{sys: struct {
		Ctim struct{ Sec int64 }
	}{Ctim: struct{ Sec int64 }{Sec: sec}}}))
}

func TestSampleFieldsMixedKindsAndOrdering(t *testing.T) {
	lines := []string{
		`{"zeta":"one","alpha":1,"when":"2026-12-11T10:00:00Z","blank":""}`,
		`{"zeta":2,"alpha":1,"when":"2026-12-11T10:00:01Z","blank":"filled"}`,
	}
	fields := SampleFields(lines)

	paths := make([]string, 0, len(fields))
	byPath := map[string]FieldSample{}
	for _, f := range fields {
		paths = append(paths, f.Path)
		byPath[f.Path] = f
	}
	// timestamp columns first, then alphabetically by path
	assert.Equal(t, []string{"when", "alpha", "blank", "zeta"}, paths)

	assert.Equal(t, "timestamp", byPath["when"].Kind)
	assert.Equal(t, "number", byPath["alpha"].Kind)
	assert.Equal(t, "mixed", byPath["zeta"].Kind, "a numeric later line changes the kind")
	assert.Equal(t, "one", byPath["zeta"].Sample, "the first sample is kept")
	assert.Equal(t, "filled", byPath["blank"].Sample, "an empty sample is filled by a later line")
}

func TestReadSample(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.log")
	_, err := ReadSample(missing, 10)
	require.Error(t, err, "a missing file is an error")

	path := filepath.Join(dir, "sample.log")
	require.NoError(t, os.WriteFile(path, []byte("alpha\r\n\n   \nbeta\ngamma\n"), 0644))

	lines, err := ReadSample(path, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"alpha", "beta", "gamma"}, lines,
		"a small file is fully covered: blank lines are skipped and CRLF is trimmed")

	lines, err = ReadSample(path, 2)
	require.NoError(t, err)
	require.Len(t, lines, 2, "n caps the number of lines")
	all := map[string]int{"alpha": 0, "beta": 1, "gamma": 2}
	require.Contains(t, all, lines[0])
	require.Contains(t, all, lines[1])
	assert.Less(t, all[lines[0]], all[lines[1]], "the picks stay in file order")

	full, err := ReadSample(path, 0)
	require.NoError(t, err)
	assert.Empty(t, full)

	blank := filepath.Join(dir, "blank.log")
	require.NoError(t, os.WriteFile(blank, []byte("\n \n\t\n"), 0644))
	lines, err = ReadSample(blank, 10)
	require.NoError(t, err)
	assert.Empty(t, lines)
}

// The wizard's sample must describe the whole file, not just its first lines:
// a big file is sampled at random byte offsets and the picks span it.
func TestReadSampleSpreadsAcrossABigFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.log")
	var b strings.Builder
	const total = 20_000
	for i := 0; i < total; i++ {
		fmt.Fprintf(&b, "line %05d %s\n", i, strings.Repeat("x", 48))
	}
	require.NoError(t, os.WriteFile(path, []byte(b.String()), 0644))
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Greater(t, info.Size(), int64(sampleWholeFileLimit), "the offset path is what is tested")

	lines, err := readSample(path, 100, rand.New(rand.NewSource(7)))
	require.NoError(t, err)
	require.Len(t, lines, 100)

	seen := map[string]bool{}
	first, last, previous := total, -1, -1
	for _, line := range lines {
		var n int
		_, err := fmt.Sscanf(line, "line %d", &n)
		require.NoError(t, err, line)
		require.False(t, seen[line], "a sampled line appears once")
		seen[line] = true
		assert.Greater(t, n, previous, "picks come back in file order")
		previous = n
		if n < first {
			first = n
		}
		if n > last {
			last = n
		}
	}
	assert.Less(t, first, total/4, "the sample reaches the top of the file")
	assert.Greater(t, last, total*3/4, "and the end of the file")
}
