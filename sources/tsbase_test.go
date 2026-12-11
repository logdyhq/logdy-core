package sources

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The kernel ring speaks in uptime: `[ 1234.56]` is seconds since boot, not a
// date. ts_base: boot places those on the wall clock via /proc/uptime.
func TestTsBaseBootConvertsUptimeToWallClock(t *testing.T) {
	boot := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
	orig := readBootClock
	readBootClock = func() (time.Time, bool) { return boot, true }
	defer func() { readBootClock = orig }()

	parser, err := ParseWith(ParseSpec{
		Type:     ParseRegex,
		Pattern:  `^\[\s*(?P<ts>[\d.]+)\]\s*(?P<message>.*)$`,
		TsField:  "ts",
		TsBase:   "boot",
	})
	require.NoError(t, err)

	out := parser("[ 1234.50] Out of memory: Kill process 42")
	require.True(t, out.TsOK)
	assert.Equal(t, boot.Add(1234500*time.Millisecond), out.Ts.UTC(),
		"1234.5s after boot lands on the wall clock, not in 1970")

	// without /proc/uptime a freshly compiled parser keeps the raw parse and
	// the ingest policy restamps the record later
	readBootClock = func() (time.Time, bool) { return time.Time{}, false }
	fallback, err := ParseWith(ParseSpec{
		Type:    ParseRegex,
		Pattern: `^\[\s*(?P<ts>[\d.]+)\]\s*(?P<message>.*)$`,
		TsField: "ts",
		TsBase:  "boot",
	})
	require.NoError(t, err)
	out = fallback("[ 10.00] hello")
	require.True(t, out.TsOK)
	assert.Equal(t, time.Unix(10, 0).UTC(), out.Ts.UTC())
}

func TestTsBaseValidation(t *testing.T) {
	_, err := ParseDescriptor([]byte(`
source: x
detect: [{file: /x}]
read: {type: tail, paths: [/x]}
parse: {type: plain, ts_base: banana}
`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ts_base")
}
