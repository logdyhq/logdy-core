package modes

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFollowFiles(t *testing.T) {

	ch := make(chan models.Message)
	ctx, cancel := context.WithCancel(context.Background())

	f, err := os.CreateTemp("", "sample")

	go func(ctx context.Context) {
		i := 0
		for {
			if ctx.Err() != nil {
				return
			}

			f.Write([]byte("foobar" + strconv.Itoa(i)))
			time.Sleep(1 * time.Millisecond)
			i++
		}
	}(ctx)

	assert.Equal(t, err, nil)

	go FollowFiles(ch, []string{f.Name()})

	received := 0
	for received < 20 {
		<-ch
		received++

	}
	cancel()

	assert.GreaterOrEqual(t, received, 20)

}

func TestFollowFilesDeliversAppendedLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(path, []byte("existing\n"), 0o644))

	ch := make(chan models.Message, 4)
	FollowFiles(ch, []string{path})

	// FollowFiles follows from the end of the file, so only new lines arrive
	time.Sleep(100 * time.Millisecond)
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	require.NoError(t, err)
	_, err = file.WriteString("appended\n")
	require.NoError(t, err)
	require.NoError(t, file.Close())

	select {
	case msg := <-ch:
		assert.Equal(t, "appended", msg.Content)
		require.NotNil(t, msg.Origin)
		assert.Equal(t, path, msg.Origin.File)
	case <-time.After(5 * time.Second):
		t.Fatal("appended line was not followed")
	}
}

func TestFollowFilesSkipsMissingFiles(t *testing.T) {
	ch := make(chan models.Message, 1)

	assert.NotPanics(t, func() {
		FollowFiles(ch, []string{filepath.Join(t.TempDir(), "missing.log")})
	})
}
