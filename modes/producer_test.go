package modes

import (
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProduceMessageStripsAnsiByDefault(t *testing.T) {
	ch := make(chan models.Message, 1)

	ProduceMessageString(ch, "\x1b[31mred\x1b[0m text", models.MessageTypeStdout, nil)

	msg := <-ch
	assert.Equal(t, "red text", msg.Content)
}

func TestProduceMessageCanKeepAnsi(t *testing.T) {
	previous := DisableANSICodeStripping
	DisableANSICodeStripping = true
	t.Cleanup(func() { DisableANSICodeStripping = previous })

	ch := make(chan models.Message, 1)

	ProduceMessageString(ch, "\x1b[31mred\x1b[0m text", models.MessageTypeStdout, nil)

	msg := <-ch
	assert.Contains(t, msg.Content, "\x1b[31m")
}

func TestProduceMessageWithFallthroughWritesBothStreams(t *testing.T) {
	previousFallthrough := FallthroughGlobal
	FallthroughGlobal = true
	t.Cleanup(func() { FallthroughGlobal = previousFallthrough })

	ch := make(chan models.Message, 2)

	ProduceMessageString(ch, "to stdout", models.MessageTypeStdout, nil)
	ProduceMessageString(ch, "to stderr", models.MessageTypeStderr, nil)

	first := <-ch
	second := <-ch
	assert.Equal(t, "to stdout", first.Content)
	assert.Equal(t, "to stderr", second.Content)
}

func TestProduceMessageDetectsJsonAndOrigin(t *testing.T) {
	ch := make(chan models.Message, 1)

	ProduceMessageString(ch, `{"level":"info"}`, models.MessageTypeStdout, &models.MessageOrigin{
		File: "/var/log/app.log",
		Port: "8475",
	})

	msg := <-ch
	require.True(t, msg.IsJson)
	assert.JSONEq(t, `{"level":"info"}`, string(msg.JsonContent))
	require.NotNil(t, msg.Origin)
	assert.Equal(t, "/var/log/app.log", msg.Origin.File)
}

func TestProduceMessageUsesTheTimestampFromTheLine(t *testing.T) {
	ch := make(chan models.Message, 1)

	// 2026-10-01T12:00:00Z
	line := `{"level":"info","_logdy_ts":1790769600000}`
	ProduceMessageStringTimestamped(ch, line, models.MessageTypeStdout, &models.MessageOrigin{}, time.Now())

	msg := <-ch

	assert.Equal(t, int64(1790769600000), msg.Ts)
	assert.True(t, msg.IsJson)
}

func TestProduceMessageKeepsArrivalTimeForOtherLines(t *testing.T) {
	for _, line := range []string{
		`{"level":"info","ts":1790769600000}`,
		`{"level":"info","_logdy_ts":"yesterday"}`,
		`{"level":"info","_logdy_ts":0}`,
		`{"level":"info","_logdy_ts":-5}`,
		`plain text line`,
	} {
		ch := make(chan models.Message, 1)
		arrival := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)

		ProduceMessageStringTimestamped(ch, line, models.MessageTypeStdout, &models.MessageOrigin{}, arrival)

		msg := <-ch
		assert.Equal(t, arrival.UnixMilli(), msg.Ts, line)
	}
}

func TestTimestampFieldIsExplicit(t *testing.T) {
	// a normal log field named ts must not change the arrival time
	line := `{"ts":123,"msg":"hello"}`
	ch := make(chan models.Message, 1)
	arrival := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)

	ProduceMessageStringTimestamped(ch, line, models.MessageTypeStdout, &models.MessageOrigin{}, arrival)

	msg := <-ch
	assert.Equal(t, arrival.UnixMilli(), msg.Ts)
}
