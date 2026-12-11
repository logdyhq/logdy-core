package http

import (
	"testing"

	"github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The source labels are part of the query object, so `origin.source == "nginx"`
// and the UI's Source/Service/Level columns work over the read API.
func TestQueryObjectCarriesSourceLabels(t *testing.T) {
	msg := models.Message{
		Content: "upstream timed out",
		Origin: &models.MessageOrigin{
			File:        "/var/log/nginx/error.log",
			Source:      "nginx",
			Service:     "error",
			Unit:        "nginx.service",
			Level:       "error",
			Container:   "api",
			ContainerId: "3f5c1a9",
		},
	}

	object, err := queryObject(msg)
	require.NoError(t, err)

	origin, ok := object["origin"].(map[string]any)
	require.True(t, ok, "records carry an origin object")
	assert.Equal(t, "nginx", origin["source"])
	assert.Equal(t, "error", origin["service"])
	assert.Equal(t, "nginx.service", origin["unit"])
	assert.Equal(t, "error", origin["level"])
	assert.Equal(t, "/var/log/nginx/error.log", origin["file"])
	assert.Equal(t, "api", origin["container"])
}
