package modes

import (
	"testing"
	"time"

	"github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"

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

func TestProduceMessageParsedLineKeepsRefAndStripsAnsi(t *testing.T) {
	previous := DisableANSICodeStripping
	DisableANSICodeStripping = false
	t.Cleanup(func() { DisableANSICodeStripping = previous })

	ref := models.ContentRef{Seg: 3, Off: 7, Len: 5}
	arrival := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	ch := make(chan models.Message, 1)

	ProduceMessageParsedLine(ch, "\x1b[31m{\"a\":1}\x1b[0m", models.MessageTypeStderr,
		&models.MessageOrigin{File: "/var/log/app.log", Port: "8475"}, arrival, ref)

	msg := <-ch
	assert.Equal(t, `{"a":1}`, msg.Content)
	assert.Equal(t, ref, msg.ContentRef)
	assert.Equal(t, arrival.UnixMilli(), msg.Ts)
	assert.Equal(t, models.MessageTypeStderr, msg.Mtype)
	assert.True(t, msg.IsJson)

	DisableANSICodeStripping = true
	ch = make(chan models.Message, 1)
	ProduceMessageParsedLine(ch, "\x1b[31mred\x1b[0m", models.MessageTypeStdout, nil, arrival, models.ContentRef{})
	msg = <-ch
	assert.Contains(t, msg.Content, "\x1b[31m")
	assert.False(t, msg.IsJson)
	assert.Nil(t, msg.Origin)
}

func TestProduceMessageDebugPathWithOriginFields(t *testing.T) {
	previousLevel := utils.Logger.GetLevel()
	utils.Logger.SetLevel(logrus.DebugLevel)
	t.Cleanup(func() { utils.Logger.SetLevel(previousLevel) })

	ch := make(chan models.Message, 3)
	arrival := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	ProduceMessageParsedLine(ch, `{"level":"info"}`, models.MessageTypeStdout,
		&models.MessageOrigin{File: "/var/log/app.log", Port: "8475"}, arrival, models.ContentRef{})
	ProduceMessageParsedLine(ch, `plain`, models.MessageTypeStdout,
		&models.MessageOrigin{}, arrival, models.ContentRef{})
	ProduceMessageParsedLine(ch, `plain`, models.MessageTypeStdout, nil, arrival, models.ContentRef{})

	assert.Len(t, ch, 3, "the debug path still delivers every message")
	for i := 0; i < 3; i++ {
		<-ch
	}
}

func TestLooksLikeJSON(t *testing.T) {
	cases := []struct {
		line string
		want bool
	}{
		{`{"a":1}`, true},
		{`[1,2]`, true},
		{"  \t{\"a\":1}", true},
		{"\n[1]", true},
		{`plain text`, false},
		{"", false},
		{"   ", false},
		{`x{"a":1}`, false},
	}

	for _, c := range cases {
		assert.Equal(t, c.want, looksLikeJSON(c.line), "%q", c.line)
	}
}
