package columns

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A layout-level per-line parser turns plain text into fields; the timestamp
// column stamps the record from the parsed fields.
func TestLineParserMakesFieldsAndTimestamp(t *testing.T) {
	layout := `{
		"parser": {"tsCode": "(line) => { const m = line.match(/^(\\S+ \\S+) (\\w+) (.*)$/); return m ? { timestamp: m[1], level: m[2], message: m[3] } : {} }"},
		"columns": [
			{"id": "1", "name": "Time", "from": "timestamp", "type": "timestamp"},
			{"id": "2", "name": "Level", "from": "level", "type": "string"},
			{"id": "3", "name": "Message", "from": "message", "type": "string"}
		]
	}`

	set, err := Compile([]byte(layout))
	require.NoError(t, err)
	require.True(t, set.HasParser())

	payload, tsMillis := set.ParseLine("2026-12-14 10:04:30 error something broke")
	require.NotNil(t, payload)
	assert.JSONEq(t, `{"timestamp":"2026-12-14 10:04:30","level":"error","message":"something broke"}`, string(payload))
	assert.Greater(t, tsMillis, int64(0), "the timestamp column resolves the record time")

	// a line the parser cannot read yields nothing
	payload, tsMillis = set.ParseLine("nothing here")
	assert.Nil(t, payload)
	assert.Zero(t, tsMillis)
}
