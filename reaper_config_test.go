package main

import (
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/http"
	"github.com/spf13/cobra"
)

func newReaperConfigCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().BoolP("source-reaper", "", true, "")
	cmd.Flags().StringP("source-reaper-idle", "", "10m", "")
	return cmd
}

func TestParseConfigReaper(t *testing.T) {
	t.Run("on by default with a ten minute window", func(t *testing.T) {
		t.Setenv("LOGDY_SOURCE_REAPER_IDLE", "")
		parseConfig(newReaperConfigCommand())
		if !config.Reaper {
			t.Fatal("the reaper must be on by default")
		}
		if config.ReaperIdle != 10*time.Minute {
			t.Fatalf("expected the 10m default, got %v", config.ReaperIdle)
		}
	})

	t.Run("flag turns it off", func(t *testing.T) {
		cmd := newReaperConfigCommand()
		if err := cmd.Flags().Set("source-reaper", "false"); err != nil {
			t.Fatal(err)
		}
		parseConfig(cmd)
		if config.Reaper {
			t.Fatal("--source-reaper=false must turn the reaper off")
		}
	})

	t.Run("idle window from the environment", func(t *testing.T) {
		t.Setenv("LOGDY_SOURCE_REAPER_IDLE", "30m")
		parseConfig(newReaperConfigCommand())
		if config.ReaperIdle != 30*time.Minute {
			t.Fatalf("expected 30m, got %v", config.ReaperIdle)
		}
	})

	t.Run("flag wins over the environment", func(t *testing.T) {
		t.Setenv("LOGDY_SOURCE_REAPER_IDLE", "30m")
		cmd := newReaperConfigCommand()
		if err := cmd.Flags().Set("source-reaper-idle", "2h"); err != nil {
			t.Fatal(err)
		}
		parseConfig(cmd)
		if config.ReaperIdle != 2*time.Hour {
			t.Fatalf("expected 2h, got %v", config.ReaperIdle)
		}
	})

	t.Run("an unparseable window keeps the default", func(t *testing.T) {
		t.Setenv("LOGDY_SOURCE_REAPER_IDLE", "soon")
		parseConfig(newReaperConfigCommand())
		if config.ReaperIdle != http.DEFAULT_REAPER_IDLE {
			t.Fatalf("expected the default, got %v", config.ReaperIdle)
		}
	})
}
