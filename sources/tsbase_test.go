package sources

import (
	"regexp"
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
		Type:    ParseRegex,
		Pattern: `^\[\s*(?P<ts>[\d.]+)\]\s*(?P<message>.*)$`,
		TsField: "ts",
		TsBase:  "boot",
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

// pm2 apps write JSON with a timestamp property: the shipped descriptor must
// take the record time (and level) from the line, not from the load moment.
func TestPm2DescriptorTakesTimestampsFromJsonLines(t *testing.T) {
	d := shippedDescriptor(t, "pm2")
	parser, err := ParseWith(d.Parse)
	require.NoError(t, err)

	out := parser(`{"timestamp":"2026-12-11T20:42:05.311Z","level":"debug","message":"insertMany"}`)
	require.NotNil(t, out.Fields)
	require.True(t, out.TsOK, "the timestamp property is the record time")
	assert.Equal(t, 2026, out.Ts.Year())

	labs := NewLabeler(d.Map).Labels(applyLabelsForTest(t, out.Fields, "api-out.log"))
	assert.Equal(t, "debug", labs.Level, "the line's own level beats the file-name hint")
	assert.Equal(t, "api", labs.Service)

	// plain lines still parse: no fields, file-name level, arrival time
	plain := parser("[api] handled GET /items")
	assert.Nil(t, plain.Fields)
	assert.False(t, plain.TsOK)
}

// applyLabelsForTest mirrors the manager's file_pattern merge for one file.
func applyLabelsForTest(t *testing.T, fields map[string]string, file string) map[string]string {
	if fields == nil {
		fields = map[string]string{}
	}
	re := regexp.MustCompile(shippedDescriptorForTest(t).Parse.FilePattern)
	if m := re.FindStringSubmatch(file); m != nil {
		for i, name := range re.SubexpNames() {
			if i > 0 && name != "" && fields[name] == "" {
				fields[name] = m[i]
			}
		}
	}
	return fields
}

func shippedDescriptorForTest(t *testing.T) *Descriptor {
	t.Helper()
	d, err := ParseDescriptor([]byte(shippedYAML(t, "pm2")))
	require.NoError(t, err)
	return d
}
