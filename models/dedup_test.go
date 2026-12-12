package models

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A JSON line that is its own payload keeps one copy: Dedup reclaims the
// stored payload and DecodeJSON derives it from the content.
func TestDedupReclaimsThePayloadCopy(t *testing.T) {
	body := `{"level":"info","n":1}`
	msg := Message{Content: body, JsonContent: json.RawMessage(body), IsJson: true}

	msg.Dedup()
	assert.Empty(t, msg.JsonContent, "the copy is gone")

	var parsed map[string]any
	require.NoError(t, msg.DecodeJSON(&parsed))
	assert.Equal(t, "info", parsed["level"], "the payload still decodes")
	assert.Equal(t, body, string(msg.JSONBody()), "the body is still serialisable")
}

// Records whose payload differs from the content (middleware rewrites,
// wrapped lines) keep both copies.
func TestDedupKeepsDivergentPayloads(t *testing.T) {
	msg := Message{
		Content:     `wrapped {"a":1}`,
		JsonContent: json.RawMessage(`{"a":1}`),
		IsJson:      true,
	}
	msg.Dedup()
	assert.NotEmpty(t, msg.JsonContent)

	plain := Message{Content: "not json", IsJson: false}
	plain.Dedup()
	assert.Empty(t, plain.JsonContent)
	assert.Error(t, plain.DecodeJSON(&map[string]any{}))
}
