package sources

import (
	"os"
	"path/filepath"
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
