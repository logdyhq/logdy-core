package main

import (
	"runtime/debug"
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/http"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newSourceConfigCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().StringP("max-source-share", "", "0.5", "")
	cmd.Flags().StringP("source-max-lines", "", "0", "")
	cmd.Flags().StringP("source-max-age", "", "0", "")
	cmd.Flags().StringP("source-reaper-idle", "", "10m", "")
	return cmd
}

func TestSourceShareConfig(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		t.Setenv("LOGDY_MAX_SOURCE_SHARE", "")
		assert.InDelta(t, http.DEFAULT_SOURCE_SHARE,
			getSourceShareCfgVal(newSourceConfigCommand(), "LOGDY_MAX_SOURCE_SHARE"), 1e-9)
	})

	t.Run("from environment", func(t *testing.T) {
		t.Setenv("LOGDY_MAX_SOURCE_SHARE", "0.25")
		assert.InDelta(t, 0.25,
			getSourceShareCfgVal(newSourceConfigCommand(), "LOGDY_MAX_SOURCE_SHARE"), 1e-9)
	})

	t.Run("flag wins over environment", func(t *testing.T) {
		t.Setenv("LOGDY_MAX_SOURCE_SHARE", "0.25")
		cmd := newSourceConfigCommand()
		require.NoError(t, cmd.Flags().Set("max-source-share", "0.75"))
		assert.InDelta(t, 0.75, getSourceShareCfgVal(cmd, "LOGDY_MAX_SOURCE_SHARE"), 1e-9)
	})

	t.Run("invalid environment keeps the default", func(t *testing.T) {
		for _, raw := range []string{"0", "-0.2", "1.5", "abc"} {
			t.Setenv("LOGDY_MAX_SOURCE_SHARE", raw)
			assert.InDelta(t, http.DEFAULT_SOURCE_SHARE,
				getSourceShareCfgVal(newSourceConfigCommand(), "LOGDY_MAX_SOURCE_SHARE"), 1e-9, raw)
		}
	})

	t.Run("invalid flag keeps the default instead of the environment", func(t *testing.T) {
		t.Setenv("LOGDY_MAX_SOURCE_SHARE", "0.25")
		cmd := newSourceConfigCommand()
		require.NoError(t, cmd.Flags().Set("max-source-share", "2"))
		assert.InDelta(t, http.DEFAULT_SOURCE_SHARE, getSourceShareCfgVal(cmd, "LOGDY_MAX_SOURCE_SHARE"), 1e-9)
	})
}

func TestSourceMaxLinesConfig(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		t.Setenv("LOGDY_SOURCE_MAX_LINES", "")
		assert.Equal(t, http.DEFAULT_SOURCE_MAX_LINES,
			getSourceMaxLinesCfgVal(newSourceConfigCommand(), "LOGDY_SOURCE_MAX_LINES"))
	})

	t.Run("from environment", func(t *testing.T) {
		t.Setenv("LOGDY_SOURCE_MAX_LINES", "500")
		assert.Equal(t, int64(500),
			getSourceMaxLinesCfgVal(newSourceConfigCommand(), "LOGDY_SOURCE_MAX_LINES"))
	})

	t.Run("flag wins over environment", func(t *testing.T) {
		t.Setenv("LOGDY_SOURCE_MAX_LINES", "500")
		cmd := newSourceConfigCommand()
		require.NoError(t, cmd.Flags().Set("source-max-lines", "700"))
		assert.Equal(t, int64(700), getSourceMaxLinesCfgVal(cmd, "LOGDY_SOURCE_MAX_LINES"))
	})

	t.Run("invalid environment keeps the default", func(t *testing.T) {
		for _, raw := range []string{"-1", "abc", "1.5"} {
			t.Setenv("LOGDY_SOURCE_MAX_LINES", raw)
			assert.Equal(t, http.DEFAULT_SOURCE_MAX_LINES,
				getSourceMaxLinesCfgVal(newSourceConfigCommand(), "LOGDY_SOURCE_MAX_LINES"), raw)
		}
	})
}

func TestSourceMaxAgeConfig(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		t.Setenv("LOGDY_SOURCE_MAX_AGE", "")
		assert.Equal(t, http.DEFAULT_SOURCE_MAX_AGE,
			getSourceMaxAgeCfgVal(newSourceConfigCommand(), "LOGDY_SOURCE_MAX_AGE"))
	})

	t.Run("from environment", func(t *testing.T) {
		t.Setenv("LOGDY_SOURCE_MAX_AGE", "30d")
		assert.Equal(t, 30*24*time.Hour,
			getSourceMaxAgeCfgVal(newSourceConfigCommand(), "LOGDY_SOURCE_MAX_AGE"))
	})

	t.Run("flag wins over environment", func(t *testing.T) {
		t.Setenv("LOGDY_SOURCE_MAX_AGE", "30d")
		cmd := newSourceConfigCommand()
		require.NoError(t, cmd.Flags().Set("source-max-age", "2h"))
		assert.Equal(t, 2*time.Hour, getSourceMaxAgeCfgVal(cmd, "LOGDY_SOURCE_MAX_AGE"))
	})

	t.Run("invalid value keeps the default", func(t *testing.T) {
		t.Setenv("LOGDY_SOURCE_MAX_AGE", "soon")
		assert.Equal(t, http.DEFAULT_SOURCE_MAX_AGE,
			getSourceMaxAgeCfgVal(newSourceConfigCommand(), "LOGDY_SOURCE_MAX_AGE"))
	})
}

func TestParseAgeDuration(t *testing.T) {
	cases := []struct {
		raw  string
		want time.Duration
		ok   bool
	}{
		{"0", 0, true},
		{"30d", 30 * 24 * time.Hour, true},
		{"2D", 48 * time.Hour, true},
		{"1.5d", 36 * time.Hour, true},
		{"12h", 12 * time.Hour, true},
		{"12H", 12 * time.Hour, true},
		{"45m", 45 * time.Minute, true},
		{"45M", 45 * time.Minute, true},
		{"30s", 30 * time.Second, true},
		{"30S", 30 * time.Second, true},
		{"1h30m", 90 * time.Minute, true},
		{"10ms", 10 * time.Millisecond, true},
		{"soon", 0, false},
		{"d", 0, false},
		{"5", 0, false},
		{"1.5", 0, false},
	}

	for _, c := range cases {
		got, ok := parseAgeDuration(c.raw)
		assert.Equal(t, c.ok, ok, c.raw)
		assert.Equal(t, c.want, got, c.raw)
	}
}

func TestParseConfigGoGC(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().Int64P("gogc", "", 0, "")
	require.NoError(t, cmd.Flags().Set("gogc", "20"))

	previous := debug.SetGCPercent(-1)
	t.Cleanup(func() { debug.SetGCPercent(previous) })
	previousConfig := config
	t.Cleanup(func() { config = previousConfig })

	parseConfig(cmd)
	assert.Equal(t, 20, config.GoGC)
}
