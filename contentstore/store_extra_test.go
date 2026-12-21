package contentstore

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenRejectsABadDirectoryAndClampsInputs(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "not-a-directory")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o644))
	_, err := Open(file, 0, 0)
	require.Error(t, err, "a file cannot be the store directory")

	s, err := Open(t.TempDir(), -1, -1)
	require.NoError(t, err)
	defer func() { _ = s.Close() }()
	assert.Equal(t, DefaultSegmentSize, s.segSize)
	assert.Equal(t, int64(0), s.budget, "a negative budget means unbounded")

	nested, err := Open(filepath.Join(t.TempDir(), "a", "b", "c"), 0, 0)
	require.NoError(t, err, "nested directories are created")
	_ = nested.Close()
}

func TestOpenReportsARotationFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write in a read-only directory")
	}

	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o555))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	_, err := Open(dir, 0, 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "content store")
}

func TestMissingDirectoryHelpers(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	assert.Equal(t, int64(0), segmentsSize(missing))
	assert.Equal(t, int32(0), highestSegment(missing))
}

func TestPutStringMatchesPutAndFlushesLargeBodies(t *testing.T) {
	s, err := Open(t.TempDir(), 0, 0)
	require.NoError(t, err)
	defer func() { _ = s.Close() }()

	bodies := []string{
		"first line",
		"",
		strings.Repeat("x", 300*1024),
		"last line ✓",
	}
	refs := make([]Ref, len(bodies))
	for i, body := range bodies {
		refs[i], err = s.PutString(body)
		require.NoError(t, err)
	}

	for i, ref := range refs {
		got, err := s.Get(ref)
		require.NoError(t, err)
		assert.Equal(t, bodies[i], string(got))
	}
}

func TestPutStringRotates(t *testing.T) {
	s, err := Open(t.TempDir(), 8, 0)
	require.NoError(t, err)
	defer func() { _ = s.Close() }()

	first, err := s.PutString("0123456789")
	require.NoError(t, err)
	second, err := s.PutString("abc")
	require.NoError(t, err)
	assert.Greater(t, second.Seg, first.Seg, "the small segment rotated")

	for ref, want := range map[Ref]string{first: "0123456789", second: "abc"} {
		got, err := s.Get(ref)
		require.NoError(t, err)
		assert.Equal(t, want, string(got))
	}
}

func TestPutStringReportsRotationAndFlushErrors(t *testing.T) {
	t.Run("rotation", func(t *testing.T) {
		dir := t.TempDir()
		s, err := Open(dir, 8, 0)
		require.NoError(t, err)
		defer func() { _ = s.Close() }()
		_, err = s.PutString("0123456789")
		require.NoError(t, err)

		// the next segment name is occupied by a directory
		require.NoError(t, os.Mkdir(filepath.Join(dir, "seg-000002.bin"), 0o755))
		_, err = s.PutString("abc")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "content store")
	})

	t.Run("flush", func(t *testing.T) {
		s, err := Open(t.TempDir(), 0, 0)
		require.NoError(t, err)
		defer func() { _ = s.Close() }()
		_, err = s.PutString(strings.Repeat("a", 200*1024))
		require.NoError(t, err)
		require.NoError(t, s.current.Close())

		_, err = s.PutString(strings.Repeat("b", 100*1024))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "content store")
	})
}

func TestPutReportsRotationAndFlushErrors(t *testing.T) {
	t.Run("rotation", func(t *testing.T) {
		dir := t.TempDir()
		s, err := Open(dir, 8, 0)
		require.NoError(t, err)
		defer func() { _ = s.Close() }()
		_, err = s.Put([]byte("0123456789"))
		require.NoError(t, err)

		require.NoError(t, os.Mkdir(filepath.Join(dir, "seg-000002.bin"), 0o755))
		_, err = s.Put([]byte("abc"))
		require.Error(t, err)
	})

	t.Run("flush", func(t *testing.T) {
		s, err := Open(t.TempDir(), 0, 0)
		require.NoError(t, err)
		defer func() { _ = s.Close() }()
		_, err = s.Put([]byte(strings.Repeat("a", 200*1024)))
		require.NoError(t, err)
		require.NoError(t, s.current.Close())

		_, err = s.Put([]byte(strings.Repeat("b", 100*1024)))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "content store")
	})
}

func TestReadRegionErrors(t *testing.T) {
	s, err := Open(t.TempDir(), 0, 0)
	require.NoError(t, err)
	defer func() { _ = s.Close() }()

	_, err = s.ReadRegion(FileRegion{Path: filepath.Join(t.TempDir(), "missing"), Len: 1})
	require.Error(t, err)

	file := filepath.Join(t.TempDir(), "data.log")
	require.NoError(t, os.WriteFile(file, []byte("abc"), 0o644))
	_, err = s.ReadRegion(FileRegion{Path: file, Off: -1, Len: 1})
	require.Error(t, err, "a negative offset cannot be read")
}

func TestGetEdgeCases(t *testing.T) {
	t.Run("segment numbers at or below zero are dropped", func(t *testing.T) {
		s, err := Open(t.TempDir(), 0, 0)
		require.NoError(t, err)
		defer func() { _ = s.Close() }()

		for _, ref := range []Ref{{Seg: 0, Len: 1}, {Seg: -3, Len: 1}} {
			_, err := s.Get(ref)
			assert.ErrorIs(t, err, ErrDropped)
		}
	})

	t.Run("too long length is a read error", func(t *testing.T) {
		s, err := Open(t.TempDir(), 0, 0)
		require.NoError(t, err)
		defer func() { _ = s.Close() }()
		ref, err := s.Put([]byte("hello"))
		require.NoError(t, err)

		tooLong := ref
		tooLong.Len = 100
		_, err = s.Get(tooLong)
		require.Error(t, err)
		assert.ErrorIs(t, err, io.EOF)
	})

	t.Run("a deleted segment is dropped", func(t *testing.T) {
		s, err := Open(t.TempDir(), 0, 0)
		require.NoError(t, err)
		defer func() { _ = s.Close() }()
		ref, err := s.Put([]byte("gone"))
		require.NoError(t, err)
		require.NoError(t, os.Remove(s.segmentPath(ref.Seg)))

		_, err = s.Get(ref)
		assert.ErrorIs(t, err, ErrDropped)
	})

	t.Run("flush failure is reported", func(t *testing.T) {
		s, err := Open(t.TempDir(), 0, 0)
		require.NoError(t, err)
		defer func() { _ = s.Close() }()
		ref, err := s.Put([]byte("pending"))
		require.NoError(t, err)
		require.NoError(t, s.current.Close())

		_, err = s.Get(ref)
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrDropped)
	})
}

func TestGetManyMixesDroppedAndReadErrors(t *testing.T) {
	s, err := Open(t.TempDir(), 0, 0)
	require.NoError(t, err)
	defer func() { _ = s.Close() }()

	first, err := s.Put([]byte("alpha"))
	require.NoError(t, err)
	last, err := s.Put([]byte("bravo"))
	require.NoError(t, err)

	got, err := s.GetMany([]Ref{first, {Seg: 0}, {Seg: -2}, last})
	require.NoError(t, err)
	require.Len(t, got, 4)
	assert.Equal(t, "alpha", string(got[0]))
	assert.Nil(t, got[1], "a dropped reference is nil")
	assert.Nil(t, got[2], "a negative segment is dropped too")
	assert.Equal(t, "bravo", string(got[3]))

	bad := last
	bad.Len = last.Len + 50
	got, err = s.GetMany([]Ref{first, bad})
	require.Error(t, err)
	assert.Nil(t, got)
}

func TestEvictLockedErrorPaths(t *testing.T) {
	t.Run("unreadable directory", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "store")
		s, err := Open(dir, 1<<20, 1)
		require.NoError(t, err)
		defer func() { _ = s.Close() }()
		require.NoError(t, os.RemoveAll(dir))

		ref, err := s.Put([]byte("abc"))
		require.NoError(t, err)
		assert.Equal(t, int64(3), s.Spilled())
		assert.Equal(t, int32(1), ref.Seg)
	})

	t.Run("stat failure", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.Symlink(filepath.Join(dir, "missing-target"),
			filepath.Join(dir, "seg-000000.bin")))
		s, err := Open(dir, 1<<20, 1)
		require.NoError(t, err)
		defer func() { _ = s.Close() }()

		_, err = s.Put([]byte("abc"))
		require.NoError(t, err)
	})

	t.Run("remove failure", func(t *testing.T) {
		dir := t.TempDir()
		segDir := filepath.Join(dir, "seg-000000.bin")
		require.NoError(t, os.Mkdir(segDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(segDir, "child"), []byte("x"), 0o644))
		s, err := Open(dir, 1<<20, 1)
		require.NoError(t, err)
		defer func() { _ = s.Close() }()

		_, err = s.Put([]byte("abc"))
		require.NoError(t, err)
	})
}
