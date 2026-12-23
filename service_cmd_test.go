package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	logdyhttp "github.com/logdyhq/logdy-core/http"
	"github.com/logdyhq/logdy-core/sources"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeDescriptor(t *testing.T, dir, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0644))
}

func TestServiceDetectOnly(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(logFile, []byte("x"), 0644))

	descDir := t.TempDir()
	writeDescriptor(t, descDir, "custom.yaml", `
source: custom
description: my app log
detect:
  - file: `+logFile+`
read:
  type: tail
  paths: ["`+logFile+`"]
parse:
  type: plain
`)

	// An unmatched source must stay silent in the report.
	writeDescriptor(t, descDir, "never.yaml", `
source: never
description: never present
detect:
  - file: /definitely/not/present/logdy-test
read:
  type: tail
  paths: ["/tmp/x.log"]
parse:
  type: plain
`)

	require.NoError(t, serviceCmd.Flags().Set("sources", descDir))
	require.NoError(t, serviceCmd.Flags().Set("detect-only", "true"))
	defer func() {
		_ = serviceCmd.Flags().Set("detect-only", "false")
		_ = serviceCmd.Flags().Set("sources", "/etc/logdy/sources.d")
	}()

	var out bytes.Buffer
	require.NoError(t, startServiceMode(serviceCmd, nil, &out))

	report := out.String()
	assert.Contains(t, report, "custom")
	assert.Contains(t, report, logFile)
	assert.NotContains(t, report, "never", "unmatched sources do not clutter the report")
}

func TestServiceDetectOnlyUnreadableHint(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: unreadable files are still readable")
	}
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret.log")
	require.NoError(t, os.WriteFile(secret, []byte("x"), 0000))

	descDir := t.TempDir()
	writeDescriptor(t, descDir, "secret.yaml", `
source: secret
description: secret logs
detect:
  - file: `+secret+`
read:
  type: tail
  paths: ["`+secret+`"]
parse:
  type: plain
`)

	require.NoError(t, serviceCmd.Flags().Set("sources", descDir))
	require.NoError(t, serviceCmd.Flags().Set("detect-only", "true"))
	defer func() {
		_ = serviceCmd.Flags().Set("detect-only", "false")
		_ = serviceCmd.Flags().Set("sources", "/etc/logdy/sources.d")
	}()

	var out bytes.Buffer
	require.NoError(t, startServiceMode(serviceCmd, nil, &out))

	report := out.String()
	assert.Contains(t, report, "not readable", "permission problems are reported, never silent")
	assert.Contains(t, report, "check file permissions or group membership")
}

func TestServiceAttachUnknownSourceReports(t *testing.T) {
	// the attach path writes into the process config; a lone run of this test
	// must not depend on another test having created it
	previousConfig := config
	config = &logdyhttp.Config{}
	t.Cleanup(func() { config = previousConfig })

	descDir := t.TempDir()
	require.NoError(t, serviceCmd.Flags().Set("sources", descDir))
	require.NoError(t, serviceCmd.Flags().Set("detect-only", "false"))
	require.NoError(t, serviceCmd.Flags().Set("attach", "nope"))
	defer func() {
		_ = serviceCmd.Flags().Set("attach", "")
		_ = serviceCmd.Flags().Set("sources", "/etc/logdy/sources.d")
	}()

	var out bytes.Buffer
	require.NoError(t, startServiceMode(serviceCmd, nil, &out))
	assert.Contains(t, out.String(), "nope")
}

func TestPrintDetectionReportEmpty(t *testing.T) {
	var out bytes.Buffer
	printDetectionReport(&out, nil, &sources.Registry{})
	assert.Contains(t, out.String(), "none")
	assert.Contains(t, out.String(), "logdy follow")
}

func TestServiceDefaultLayoutValidJSON(t *testing.T) {
	assert.True(t, strings.Contains(string(serviceDefaultLayout), `"source"`))
	assert.True(t, strings.Contains(string(serviceDefaultLayout), `"faceted": true`))
	assert.True(t, json.Valid(serviceDefaultLayout), "the layout must parse as JSON or the UI falls back")
}

// A file location given on the command line becomes the `files` source: the
// built-ins do not know about it, the user does — so it must be listed, with
// its items, like any other source.
func TestServiceFilesArgument(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(logFile, []byte(`{"level":"info","msg":"hi"}`+"\n"), 0644))

	require.NoError(t, serviceCmd.Flags().Set("sources", t.TempDir()))
	require.NoError(t, serviceCmd.Flags().Set("detect-only", "true"))
	defer func() {
		_ = serviceCmd.Flags().Set("detect-only", "false")
		_ = serviceCmd.Flags().Set("sources", "/etc/logdy/sources.d")
	}()

	var out bytes.Buffer
	require.NoError(t, startServiceMode(serviceCmd, []string{logFile}, &out))

	report := out.String()
	assert.Contains(t, report, "files")
	assert.Contains(t, report, "Files given on the command line")
	assert.Contains(t, report, logFile)
}

func TestServiceFilesArgumentReportsUnmatchedPath(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.log")

	require.NoError(t, serviceCmd.Flags().Set("sources", t.TempDir()))
	require.NoError(t, serviceCmd.Flags().Set("detect-only", "true"))
	defer func() {
		_ = serviceCmd.Flags().Set("detect-only", "false")
		_ = serviceCmd.Flags().Set("sources", "/etc/logdy/sources.d")
	}()

	var out bytes.Buffer
	require.NoError(t, startServiceMode(serviceCmd, []string{missing}, &out))

	assert.Contains(t, out.String(), missing+" matched no files",
		"a path that matches nothing is reported, not silently dropped")
}
