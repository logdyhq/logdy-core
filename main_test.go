package main

import (
	"testing"

	"github.com/spf13/cobra"
)

func TestForwardIPFlag(t *testing.T) {
	flag := forwardCmd.PersistentFlags().Lookup("ip")
	if flag == nil {
		t.Fatal("forward command is missing the ip flag")
	}
	if flag.DefValue != "" {
		t.Fatalf("expected empty ip default, got %q", flag.DefValue)
	}

	originalValue := flag.Value.String()
	originalChanged := flag.Changed
	t.Cleanup(func() {
		if err := flag.Value.Set(originalValue); err != nil {
			t.Fatal(err)
		}
		flag.Changed = originalChanged
	})

	if err := forwardCmd.ParseFlags([]string{"--ip", "127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	ip, err := forwardCmd.Flags().GetString("ip")
	if err != nil {
		t.Fatal(err)
	}
	if ip != "127.0.0.1" {
		t.Fatalf("expected parsed ip 127.0.0.1, got %q", ip)
	}
}

func TestUiTitleFlag(t *testing.T) {
	flag := rootCmd.PersistentFlags().Lookup("ui-title")
	if flag == nil {
		t.Fatal("root command is missing the ui-title flag")
	}
	if flag.DefValue != "" {
		t.Fatalf("expected empty ui-title default, got %q", flag.DefValue)
	}

	originalValue := flag.Value.String()
	originalChanged := flag.Changed
	t.Cleanup(func() {
		if err := flag.Value.Set(originalValue); err != nil {
			t.Fatal(err)
		}
		flag.Changed = originalChanged
	})

	if err := rootCmd.PersistentFlags().Set("ui-title", "payments-api logs"); err != nil {
		t.Fatal(err)
	}
	title, err := rootCmd.PersistentFlags().GetString("ui-title")
	if err != nil {
		t.Fatal(err)
	}
	if title != "payments-api logs" {
		t.Fatalf("expected parsed title %q, got %q", "payments-api logs", title)
	}
}

func TestParseConfigUiTitle(t *testing.T) {
	t.Run("from environment", func(t *testing.T) {
		t.Setenv("LOGDY_UI_TITLE", "env title")

		cmd := newConfigTestCommand()
		parseConfig(cmd)

		if config.UiTitle != "env title" {
			t.Fatalf("expected the env title, got %q", config.UiTitle)
		}
	})

	t.Run("flag wins over environment", func(t *testing.T) {
		t.Setenv("LOGDY_UI_TITLE", "env title")

		cmd := newConfigTestCommand()
		if err := cmd.Flags().Set("ui-title", "flag title"); err != nil {
			t.Fatal(err)
		}
		parseConfig(cmd)

		if config.UiTitle != "flag title" {
			t.Fatalf("expected the flag title, got %q", config.UiTitle)
		}
	})

	t.Run("empty when nothing is configured", func(t *testing.T) {
		t.Setenv("LOGDY_UI_TITLE", "")

		cmd := newConfigTestCommand()
		parseConfig(cmd)

		if config.UiTitle != "" {
			t.Fatalf("expected an empty title, got %q", config.UiTitle)
		}
	})
}

func newConfigTestCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().StringP("ui-title", "", "", "")
	cmd.Flags().StringP("ui-pass", "", "", "")
	return cmd
}
