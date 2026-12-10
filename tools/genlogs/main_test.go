package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJSONLinesAreComplete(t *testing.T) {
	g := newGenerator(42)

	line := g.jsonLine()

	var record map[string]any
	require.NoError(t, json.Unmarshal([]byte(line), &record))

	for _, field := range []string{"time", "level", "service", "method", "path", "status", "duration_ms", "user_id", "request_id", "message"} {
		assert.Contains(t, record, field)
	}

	assert.Contains(t, []string{"info", "warn", "error"}, record["level"])
	assert.GreaterOrEqual(t, record["duration_ms"].(float64), float64(0))
	assert.Less(t, record["duration_ms"].(float64), float64(800))
}

func TestErrorRecordsCarryServerErrors(t *testing.T) {
	g := newGenerator(7)

	for i := 0; i < 200; i++ {
		r := g.next()
		if r.Level != "error" {
			continue
		}

		assert.Contains(t, []int{500, 502}, r.Status, "an error record must not look like a success")
	}
}

func TestTextLinesAreReadable(t *testing.T) {
	g := newGenerator(3)

	line := g.textLine()

	assert.Regexp(t, regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\S+ +(INFO|WARN|ERROR) +\[\w+\] (GET|POST|PUT|DELETE) /\S+ \d{3} \d+ms user=u_\d+ req=req_[0-9a-f]+ ".*"$`), line)
}

func TestMixedFormatAlternates(t *testing.T) {
	g := newGenerator(1)

	first := g.line("mixed", 0)
	second := g.line("mixed", 1)

	assert.True(t, strings.HasPrefix(first, "{"), "even lines are JSON")
	assert.False(t, strings.HasPrefix(second, "{"), "odd lines are text")
}

func TestTheSameSeedProducesTheSameLines(t *testing.T) {
	fixed := func() time.Time { return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) }

	first := newGenerator(99)
	first.now = fixed
	second := newGenerator(99)
	second.now = fixed

	assert.Equal(t, first.jsonLine(), second.jsonLine())
}

func TestWriteLinesWritesToAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")

	file, err := os.Create(path)
	require.NoError(t, err)

	written, err := writeLines(file, newGenerator(5), 25, "json", 0)
	require.NoError(t, err)
	require.NoError(t, file.Close())

	assert.Equal(t, 25, written)

	body, err := os.ReadFile(path)
	require.NoError(t, err)

	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	assert.Len(t, lines, 25)

	for _, line := range lines {
		assert.True(t, json.Valid([]byte(line)), "line is not JSON: %s", line)
	}
}

func TestStreamKeepsAppendingUntilStopped(t *testing.T) {
	var buffer bytes.Buffer
	stop := make(chan struct{})
	done := make(chan error, 1)

	go func() {
		done <- stream(&buffer, newGenerator(11), "json", 100, stop, 0)
	}()

	time.Sleep(120 * time.Millisecond)
	close(stop)
	require.NoError(t, <-done)

	lines := strings.Split(strings.TrimSpace(buffer.String()), "\n")
	assert.GreaterOrEqual(t, len(lines), 3, "stream should have produced a few lines")
}

func TestStreamWithAZeroRateWritesNothing(t *testing.T) {
	var buffer bytes.Buffer

	require.NoError(t, stream(&buffer, newGenerator(11), "json", 0, make(chan struct{}), 0))
	assert.Empty(t, buffer.String())
}

func TestRunWritesALogFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")

	var stderr bytes.Buffer
	code := run([]string{"-lines", "12", "-out", path, "-format", "text"}, &bytes.Buffer{}, &stderr, nil)

	require.Equal(t, 0, code, stderr.String())

	body, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Len(t, strings.Split(strings.TrimSpace(string(body)), "\n"), 12)
}

func TestRunReportsAnUnwritablePath(t *testing.T) {
	var stderr bytes.Buffer
	code := run([]string{"-out", filepath.Join(t.TempDir(), "missing", "app.log")}, &bytes.Buffer{}, &stderr, nil)

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), "cannot open output file")
}

func TestRunRejectsUnknownFlags(t *testing.T) {
	var stderr bytes.Buffer

	assert.Equal(t, 2, run([]string{"-nope"}, &bytes.Buffer{}, &stderr, nil))
	assert.Contains(t, stderr.String(), "flag provided but not defined")
}

func TestRunStreamsUntilStopped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	stop := make(chan struct{})

	done := make(chan int, 1)
	go func() {
		done <- run([]string{"-lines", "0", "-per-second", "100", "-out", path}, &bytes.Buffer{}, &bytes.Buffer{}, stop)
	}()

	time.Sleep(150 * time.Millisecond)
	close(stop)

	require.Equal(t, 0, <-done)

	body, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(strings.Split(strings.TrimSpace(string(body)), "\n")), 3)
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, os.ErrClosed }

func TestWriteLinesReportsWriteErrors(t *testing.T) {
	written, err := writeLines(failingWriter{}, newGenerator(1), 5, "json", 0)

	assert.Error(t, err)
	assert.Equal(t, 0, written)
}

func TestSpreadBackdatesLines(t *testing.T) {
	g := newGenerator(17)
	g.spread = 60 * 24 * time.Hour

	now := time.Now().UTC()
	line := g.lineAt("json", 0, g.timestampFor(0, 100))

	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(line), &payload))

	raw, ok := payload["_logdy_ts"].(float64)
	require.True(t, ok, "a backdated line must carry the timestamp the process should use")

	ts := time.UnixMilli(int64(raw))
	assert.True(t, ts.Before(now), "the line is in the past")
	assert.True(t, ts.After(now.Add(-61*24*time.Hour)), "but inside the spread window")
}

func TestSpreadPutsAQuarterOfTheLinesInPeaks(t *testing.T) {
	g := newGenerator(3)
	g.spread = 60 * 24 * time.Hour

	// the peak windows are 2 to 10 hours wide inside 60 days: without the
	// weighting almost none of the lines would land inside them
	end := time.Now().UTC()
	inPeak := 0

	for i := 0; i < 1000; i++ {
		ts := g.timestampFor(i, 1000)
		for _, peak := range peakWindows {
			start := end.Add(-peak.start)
			if !ts.Before(start) && ts.Before(start.Add(peak.length)) {
				inPeak++
				break
			}
		}
	}

	assert.InDelta(t, 250, inPeak, 60, "a quarter of the lines should land in a peak")
}

func TestParseSpread(t *testing.T) {
	for raw, expected := range map[string]time.Duration{
		"60d":   60 * 24 * time.Hour,
		"1440h": 1440 * time.Hour,
		"90m":   90 * time.Minute,
	} {
		window, err := parseSpread(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, expected, window, raw)
	}

	for _, raw := range []string{"", "0d", "abc", "-5h"} {
		_, err := parseSpread(raw)
		assert.Error(t, err, raw)
	}
}

func TestRunWithSpreadWritesBackdatedJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	var stderr bytes.Buffer

	code := run([]string{"-lines", "5", "-out", path, "-spread", "60d"}, &bytes.Buffer{}, &stderr, nil)
	require.Equal(t, 0, code, stderr.String())

	body, err := os.ReadFile(path)
	require.NoError(t, err)

	for _, line := range strings.Split(strings.TrimSpace(string(body)), "\n") {
		var payload map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &payload))

		_, ok := payload["_logdy_ts"]
		assert.True(t, ok, "backdated lines carry their timestamp")
	}
}

func TestRunWithSpreadForcesJSONLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	var stderr bytes.Buffer

	code := run([]string{"-lines", "3", "-out", path, "-spread", "7d", "-format", "text"}, &bytes.Buffer{}, &stderr, nil)
	require.Equal(t, 0, code)

	assert.Contains(t, stderr.String(), "switching format to json")

	body, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.True(t, json.Valid([]byte(strings.Split(string(body), "\n")[0])))
}

func TestRunRejectsAnInvalidSpread(t *testing.T) {
	var stderr bytes.Buffer

	code := run([]string{"-spread", "not-a-duration"}, &bytes.Buffer{}, &stderr, nil)

	assert.Equal(t, 2, code)
	assert.Contains(t, stderr.String(), "invalid spread")
}

func TestRunReportsWriteErrors(t *testing.T) {
	var stderr bytes.Buffer

	// /dev/full exists on linux; a directory is the portable way to fail a write
	code := run([]string{"-lines", "2", "-out", t.TempDir()}, &bytes.Buffer{}, &stderr, nil)

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), "cannot open output file")
}

func TestScheduleIsChronological(t *testing.T) {
	g := newGenerator(11)
	g.spread = 60 * 24 * time.Hour

	schedule := g.schedule(500)

	require.Len(t, schedule, 500)
	for i := 1; i < len(schedule); i++ {
		assert.False(t, schedule[i].Before(schedule[i-1]),
			"line %d must not be older than line %d: a feed arrives in order", i, i-1)
	}

	// and the window is still populated: a quarter or so in the peaks, the rest spread
	now := time.Now().UTC()
	assert.True(t, schedule[0].After(now.Add(-61*24*time.Hour)))
	assert.True(t, !schedule[len(schedule)-1].After(now))
}
