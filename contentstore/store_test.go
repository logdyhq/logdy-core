package contentstore

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPutGetRoundtrip(t *testing.T) {
	s, err := Open(t.TempDir(), 0, 0)
	require.NoError(t, err)
	defer s.Close()

	bodies := []string{"first line", "", "a much longer body with ünïcode ✓"}
	refs := make([]Ref, len(bodies))
	for i, body := range bodies {
		refs[i], err = s.Put([]byte(body))
		require.NoError(t, err)
	}

	for i, ref := range refs {
		got, err := s.Get(ref)
		require.NoError(t, err)
		assert.Equal(t, bodies[i], string(got))
	}

	assert.Positive(t, s.Spilled())
}

func TestFileRefsReadTheOriginal(t *testing.T) {
	s, err := Open(t.TempDir(), 0, 0)
	require.NoError(t, err)
	defer s.Close()

	file := filepath.Join(t.TempDir(), "access.log")
	require.NoError(t, os.WriteFile(file, []byte("alpha\nbravo\ncharlie\n"), 0644))

	ref := FileRef(file, 6, 5) // "bravo"
	got, err := s.ReadRegion(ref)
	require.NoError(t, err)
	assert.Equal(t, "bravo", string(got))

	// a file ref costs the store no disk at all
	assert.Zero(t, s.Spilled())
}

func TestRotationAndBatchReads(t *testing.T) {
	s, err := Open(t.TempDir(), 32, 0) // tiny segments force rotation
	require.NoError(t, err)
	defer s.Close()

	var refs []Ref
	for i := 0; i < 10; i++ {
		ref, err := s.Put([]byte("0123456789"))
		require.NoError(t, err)
		refs = append(refs, ref)
	}
	assert.Greater(t, refs[len(refs)-1].Seg, refs[0].Seg, "segments rotated")

	bodies, err := s.GetMany(refs)
	require.NoError(t, err)
	for _, body := range bodies {
		assert.Equal(t, "0123456789", string(body))
	}
}

func TestBudgetEvictsOldestSegments(t *testing.T) {
	s, err := Open(t.TempDir(), 64, 128) // budget: two segments' worth
	require.NoError(t, err)
	defer s.Close()

	var refs []Ref
	for i := 0; i < 30; i++ { // several segments' worth of bodies
		ref, err := s.Put([]byte("01234567890123456789012345678901"))
		require.NoError(t, err)
		refs = append(refs, ref)
	}

	assert.LessOrEqual(t, s.Spilled(), int64(128+32), "the budget holds")

	_, err = s.Get(refs[0])
	assert.ErrorIs(t, err, ErrDropped, "the oldest bodies left with their segment")

	got, err := s.Get(refs[len(refs)-1])
	require.NoError(t, err)
	assert.Equal(t, "01234567890123456789012345678901", string(got), "recent bodies stay")
}

// A restart must never reuse a segment name: the refs of the new process
// start at offset 0, and an appended segment would make them read the
// previous run's bytes (the "all rows cut mid-line" corruption).
func TestRestartDoesNotReuseSegments(t *testing.T) {
	dir := t.TempDir()

	first, err := Open(dir, 1<<20, 0)
	require.NoError(t, err)
	r1, err := first.Put([]byte(`{"line":"from the first run"}`))
	require.NoError(t, err)
	require.NoError(t, first.Close())

	second, err := Open(dir, 1<<20, 0)
	require.NoError(t, err)
	defer second.Close()
	r2, err := second.Put([]byte(`{"line":"from the second run"}`))
	require.NoError(t, err)

	got, err := second.Get(r2)
	require.NoError(t, err)
	assert.Equal(t, `{"line":"from the second run"}`, string(got),
		"a fresh ref reads its own body, not an earlier run's bytes")
	assert.NotEqual(t, r1.Seg, r2.Seg, "a restart writes a new segment")

	// refs from the earlier run still resolve in their own segment
	got1, err := first.Get(r1) // closed, but the segment file is untouched
	require.NoError(t, err)
	assert.Equal(t, `{"line":"from the first run"}`, string(got1))
}
