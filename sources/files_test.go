package sources

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFilesDescriptor(t *testing.T) {
	dir := t.TempDir()
	app := filepath.Join(dir, "app.log")
	worker := filepath.Join(dir, "worker.log")
	require.NoError(t, os.WriteFile(app, []byte("{\"level\":\"info\"}\n"), 0644))
	require.NoError(t, os.WriteFile(worker, []byte("plain line\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "old.gz"), []byte("x"), 0644))

	d, err := FilesDescriptor([]string{app})
	require.NoError(t, err)
	require.NotNil(t, d)
	assert.Equal(t, FilesSource, d.Source)
	assert.Equal(t, ReadTail, d.Read.Type)
	assert.True(t, d.Read.FullRead, "a file named on the command line is read from the beginning")
	assert.Equal(t, []string{app}, d.Read.Paths)

	det := Detect(d)
	assert.True(t, det.Matched)
	assert.True(t, det.Readable)
	assert.Contains(t, det.Candidates, app)
	items := Items(d)
	require.Len(t, items, 1)
	assert.Equal(t, app, items[0].ID)
	assert.Equal(t, "file", items[0].Kind)
	assert.Equal(t, "app.log", items[0].Label)
	assert.Equal(t, int64(len("{\"level\":\"info\"}\n")), items[0].Size)
	assert.Empty(t, FilesWithoutMatches(d))
}

func TestFilesDescriptorDirectoriesAndGlobs(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.log", "b.log", "c.gz"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("x\n"), 0644))
	}
	sub := filepath.Join(dir, "sub")
	require.NoError(t, os.Mkdir(sub, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(sub, "deep.log"), []byte("x\n"), 0644))

	// a directory is "every file directly inside it", not its subdirectories
	d, err := FilesDescriptor([]string{dir})
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(dir, "*")}, d.Read.Paths)
	ids := []string{}
	for _, item := range Items(d) {
		ids = append(ids, item.ID)
	}
	assert.ElementsMatch(t, []string{filepath.Join(dir, "a.log"), filepath.Join(dir, "b.log")}, ids,
		"compressed siblings and subdirectories are not loadable items")

	// a glob is kept as it is and matches what it matches
	glob := filepath.Join(dir, "*.log")
	g, err := FilesDescriptor([]string{glob})
	require.NoError(t, err)
	assert.Equal(t, []string{glob}, g.Read.Paths)
	assert.Len(t, Items(g), 2)

	// duplicates collapse
	d2, err := FilesDescriptor([]string{dir, dir, ""})
	require.NoError(t, err)
	assert.Len(t, d2.Read.Paths, 1)

	empty, err := FilesDescriptor(nil)
	require.NoError(t, err)
	assert.Nil(t, empty)
}

func TestFilesDescriptorMissingPath(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.log")
	d, err := FilesDescriptor([]string{missing})
	require.NoError(t, err)

	det := Detect(d)
	assert.False(t, det.Matched, "a path that matches nothing is not a detected source")
	assert.Empty(t, Items(d))
	assert.Equal(t, []string{missing}, FilesWithoutMatches(d))
}
