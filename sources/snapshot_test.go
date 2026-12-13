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

// A snapshot load ("load" without "and tail") reads what the files hold and
// stops: lines written afterwards never arrive.
func TestSnapshotLoadReadsAndStops(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.log")
	require.NoError(t, os.WriteFile(a, []byte("first\nsecond\n"), 0644))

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
	ch := make(chan models.Message, 16)
	mgr := NewManager(ch, reg)
	defer mgr.Close()

	info, err := mgr.AttachItems("custom", []string{a}, false)
	require.NoError(t, err)
	assert.False(t, info.Follow)

	require.Eventually(t, func() bool {
		return mgr.Attachments()[0].Done
	}, 5*time.Second, 10*time.Millisecond, "the snapshot finishes")

	var got []string
	for len(ch) > 0 {
		got = append(got, (<-ch).Content)
	}
	assert.ElementsMatch(t, []string{"first", "second"}, got)

	// lines written after the snapshot never arrive
	require.NoError(t, os.WriteFile(a, []byte("first\nsecond\nthird\n"), 0644))
	time.Sleep(500 * time.Millisecond)
	assert.Empty(t, ch, "a snapshot does not follow")

	// and the counting is honest about the file it saw
	assert.Equal(t, uint64(2), mgr.Attachments()[0].TotalLines)
}

// A follow load keeps picking up new lines.
func TestFollowLoadKeepsReading(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.log")
	require.NoError(t, os.WriteFile(a, []byte("first\n"), 0644))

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
	ch := make(chan models.Message, 16)
	mgr := NewManager(ch, reg)
	defer mgr.Close()

	_, err = mgr.AttachItems("custom", []string{a}, true)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return len(ch) > 0
	}, 5*time.Second, 10*time.Millisecond)
	<-ch

	require.NoError(t, os.WriteFile(a, []byte("first\nsecond\n"), 0644))
	require.Eventually(t, func() bool {
		select {
		case msg := <-ch:
			return msg.Content == "second"
		default:
			return false
		}
	}, 5*time.Second, 20*time.Millisecond, "the follower picks up the new line")
}
