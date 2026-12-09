package main

import (
	"os"
	"testing"

	"github.com/logdyhq/logdy-core/columns"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The development scaffold has to keep compiling as the layout schema evolves:
// `make dev` is the first thing a new contributor runs, and a broken scaffold
// would greet them with an empty table.
func TestDevConfigCompiles(t *testing.T) {
	body, err := os.ReadFile("dev/logdy.config.json")
	require.NoError(t, err)

	set, err := columns.Compile(body)
	require.NoError(t, err)

	assert.True(t, set.HasMiddlewares(), "the scaffold should demonstrate a middleware")
	assert.NotEmpty(t, set.Columns())
}
