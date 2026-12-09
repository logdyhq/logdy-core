package utils

import (
	"bytes"
	"io"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func restoreLogger(t *testing.T) {
	t.Helper()

	InitLogger()
	t.Cleanup(InitLogger)
}

func TestSetLoggerLevel(t *testing.T) {
	restoreLogger(t)

	SetLoggerLevel(true)
	assert.Equal(t, logrus.TraceLevel, Logger.Level)

	SetLoggerLevel(false)
	assert.Equal(t, logrus.InfoLevel, Logger.Level)
}

func TestSetLoggerDiscard(t *testing.T) {
	restoreLogger(t)

	SetLoggerDiscard(true)
	assert.Equal(t, io.Discard, Logger.Out)

	SetLoggerDiscard(false)
	assert.NotEqual(t, io.Discard, Logger.Out)
}

func TestSetLoggerInterceptor(t *testing.T) {
	restoreLogger(t)

	var captured []*LogEntry
	SetLoggerInterceptor(func(entry *LogEntry) {
		captured = append(captured, entry)
	})

	Logger.WithField("key", "value").Info("intercepted")

	require.Len(t, captured, 1)
	assert.Equal(t, "intercepted", captured[0].Message)
	assert.Equal(t, "value", captured[0].Data["key"])
	assert.Equal(t, int(logrus.InfoLevel), captured[0].Level)
}

func TestCustomHookLevels(t *testing.T) {
	hook := &CustomHook{fn: func(*LogEntry) {}}

	assert.Equal(t, logrus.AllLevels, hook.Levels())
}

func TestCustomHookFire(t *testing.T) {
	hook := &CustomHook{fn: func(entry *LogEntry) {
		entry.Message = "mutated"
	}}

	entry := &logrus.Entry{Message: "original", Data: logrus.Fields{"a": "b"}}
	require.NoError(t, hook.Fire(entry))
}

func TestLoggerWritesWhenNotDiscarded(t *testing.T) {
	restoreLogger(t)

	var buffer bytes.Buffer
	Logger.Out = &buffer
	Logger.SetLevel(logrus.InfoLevel)

	Logger.Info("hello")

	assert.Contains(t, buffer.String(), "hello")
}
