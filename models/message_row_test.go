package models

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogTypeCodesRoundTrip(t *testing.T) {
	cases := []struct {
		logType LogType
		code    uint8
	}{
		{MessageTypeStdout, 1},
		{MessageTypeStderr, 2},
		{LogType(0), 0},
		{LogType(9), 9},
	}

	for _, c := range cases {
		assert.Equal(t, c.code, logTypeCode(c.logType), "code for %d", c.logType)
		assert.Equal(t, c.logType, logTypeFromCode(c.code), "type for %d", c.code)
	}
}

func TestMessageRowKeepsTheBufferedFields(t *testing.T) {
	payload := `{"a":1}`
	msg := Message{
		Id:          "1734567890123456",
		IdMicros:    99,
		Seq:         12,
		Ts:          1700000000000,
		Mtype:       MessageTypeStdout,
		Content:     "hello",
		JsonContent: json.RawMessage(payload),
		IsJson:      true,
		ContentRef:  ContentRef{Seg: 3, Off: 7, Len: 5},
	}

	row := msg.Row()
	assert.Equal(t, int64(1734567890123456), row.IdMicros, "the numeric id wins over IdMicros")
	assert.Equal(t, uint64(12), row.Seq)
	assert.Equal(t, int64(1700000000000), row.Ts)
	assert.Equal(t, uint8(1), row.Mtype)
	assert.True(t, row.IsJson)
	assert.Equal(t, msg.ContentRef, row.Ref)
	assert.Equal(t, uint32(len(msg.Content)+len(payload)), row.InlineLen)
	assert.True(t, row.HasRef())

	wire := row.Message()
	assert.Equal(t, "log", wire.MessageType)
	assert.Equal(t, "1734567890123456", wire.Id)
	assert.Equal(t, uint64(12), wire.Seq)
	assert.Equal(t, int64(1700000000000), wire.Ts)
	assert.Equal(t, MessageTypeStdout, wire.Mtype)
	assert.True(t, wire.IsJson)
	assert.Equal(t, msg.ContentRef, wire.ContentRef)
	assert.Empty(t, wire.Content, "the body is fetched from the store, not the row")
	assert.True(t, wire.HasRef())
}

func TestRowIdTypeAndInlineLengthFallbacks(t *testing.T) {
	fromMicros := Message{
		IdMicros: 1734567890123456,
		Mtype:    MessageTypeStderr,
		Content:  "abc",
	}.Row()
	assert.Equal(t, int64(1734567890123456), fromMicros.IdMicros, "an empty id falls back to IdMicros")
	assert.Equal(t, uint8(2), fromMicros.Mtype)
	assert.Equal(t, uint32(3), fromMicros.InlineLen)
	assert.False(t, fromMicros.HasRef(), "no reference means the body is inline")
	wire := fromMicros.Message()
	assert.Equal(t, "1734567890123456", wire.Id)
	assert.Equal(t, MessageTypeStderr, wire.Mtype)

	nonNumeric := Message{Id: "request-7", IdMicros: 42, Mtype: LogType(9)}.Row()
	assert.Zero(t, nonNumeric.IdMicros, "an unparseable id has no microsecond form")
	assert.Equal(t, uint8(9), nonNumeric.Mtype, "unknown log types keep their numeric value")
	assert.Equal(t, LogType(9), nonNumeric.Message().Mtype)
	assert.Zero(t, nonNumeric.InlineLen)
}

func TestMessageBodyAccessors(t *testing.T) {
	msg := Message{
		Content:     `{"from":"content"}`,
		JsonContent: json.RawMessage(`{"from":"payload"}`),
		IsJson:      true,
	}

	var parsed map[string]any
	require.NoError(t, msg.DecodeJSON(&parsed))
	assert.Equal(t, "payload", parsed["from"], "the stored payload wins over the content")
	assert.Equal(t, string(msg.JsonContent), string(msg.JSONBody()))
	assert.False(t, msg.HasRef())

	msg.ContentRef.Len = 1
	assert.True(t, msg.HasRef())

	jsonOnly := Message{Content: `{"n":2}`, IsJson: true}
	parsed = nil
	require.NoError(t, jsonOnly.DecodeJSON(&parsed))
	assert.Equal(t, float64(2), parsed["n"])
	assert.Equal(t, jsonOnly.Content, string(jsonOnly.JSONBody()))

	plain := Message{Content: "plain text"}
	assert.Nil(t, plain.JSONBody())
	assert.ErrorContains(t, plain.DecodeJSON(&parsed), "record is not json")
}
