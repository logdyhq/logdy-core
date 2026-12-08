package main

import "testing"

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
