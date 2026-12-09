package modes

import (
	"testing"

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
