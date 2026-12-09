package tests

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// logdyBinary is built once by TestMain. The suite used to run `go run ../.`
// for every test, which paid the compilation cost four times and made the
// timeouts flaky on cold CI runners.
var logdyBinary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "logdy-e2e")
	if err != nil {
		fmt.Println("cannot create temp dir:", err)
		os.Exit(1)
	}

	logdyBinary = filepath.Join(dir, "logdy")

	build := exec.Command("go", "build", "-o", logdyBinary, "..")
	build.Stdout = os.Stdout
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		fmt.Println("cannot build logdy:", err)
		_ = os.RemoveAll(dir)
		os.Exit(1)
	}

	code := m.Run()

	_ = os.RemoveAll(dir)
	os.Exit(code)
}
