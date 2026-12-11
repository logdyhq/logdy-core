package columns

import (
	"testing"

	"github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The source labels must survive both directions of the goja boundary: the
// handlers see them (line.origin.source and friends) and a middleware round
// trip keeps them.
func TestOriginLabelsRoundTrip(t *testing.T) {
	vm := gojaRuntime()
	msg := models.Message{
		Content: "boom",
		Origin: &models.MessageOrigin{
			File:        "/var/log/mongodb/mongod.log",
			Source:      "mongodb",
			Service:     "listener",
			Unit:        "mongod.service",
			Level:       "error",
			Container:   "api",
			ContainerId: "3f5c1a9",
		},
	}

	line, err := lineObject(vm, msg)
	require.NoError(t, err)

	// The handler view carries the labels.
	got, ok := line.Get("origin").Export().(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "mongodb", got["source"])
	assert.Equal(t, "listener", got["service"])
	assert.Equal(t, "mongod.service", got["unit"])
	assert.Equal(t, "error", got["level"])

	// A middleware round trip preserves them (and the container identity).
	out := messageFromLine(msg, line)
	require.NotNil(t, out.Origin)
	assert.Equal(t, "mongodb", out.Origin.Source)
	assert.Equal(t, "listener", out.Origin.Service)
	assert.Equal(t, "mongod.service", out.Origin.Unit)
	assert.Equal(t, "error", out.Origin.Level)
	assert.Equal(t, "api", out.Origin.Container)
	assert.Equal(t, "3f5c1a9", out.Origin.ContainerId)
}
