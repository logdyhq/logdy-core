package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The schema endpoint: JSON by default, YAML on request, the same document
// twice (it is rendered once per prefix), a method it does not answer.
func TestTheSchemaEndpoint(t *testing.T) {
	get := func(t *testing.T, h http.HandlerFunc, target string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		recorder := httptest.NewRecorder()
		h(recorder, req)

		return recorder
	}

	config := testAPIConfig()
	h := handleOpenAPI(config)

	first := get(t, h, "/api/openapi.json")
	require.Equal(t, http.StatusOK, first.Code)
	assert.Contains(t, first.Header().Get("Content-Type"), "application/json")

	var doc map[string]any
	require.NoError(t, json.Unmarshal(first.Body.Bytes(), &doc))
	assert.Equal(t, "3.0.3", doc["openapi"])
	paths := doc["paths"].(map[string]any)
	assert.Contains(t, paths, "/api/v1/records")
	assert.Contains(t, paths, "/api/v1/ui-link")

	second := get(t, h, "/api/openapi.json")
	assert.Equal(t, first.Body.String(), second.Body.String(), "the cached render is the same document")

	yaml := get(t, h, "/api/openapi.json?format=yaml")
	require.Equal(t, http.StatusOK, yaml.Code)
	assert.Contains(t, yaml.Header().Get("Content-Type"), "application/yaml")
	assert.True(t, strings.HasPrefix(yaml.Body.String(), "openapi:"), "YAML asks for the YAML rendering")

	head := httptest.NewRecorder()
	h(head, httptest.NewRequest(http.MethodHead, "/api/openapi.json", nil))
	assert.Equal(t, http.StatusOK, head.Code, "HEAD reads the schema too")

	post := httptest.NewRecorder()
	h(post, httptest.NewRequest(http.MethodPost, "/api/openapi.json", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, post.Code)

	// the document function is the cached render: same prefix, same bytes
	fresh := &Config{HttpPathPrefix: "/cached/", ServerIp: "127.0.0.1"}
	firstDoc, err := OpenAPIDocument(fresh)
	require.NoError(t, err)
	again, err := OpenAPIDocument(fresh)
	require.NoError(t, err)
	assert.Equal(t, firstDoc, again)

	// the server-side render of a second call is what the endpoint answers
	againRecorder := get(t, handleOpenAPI(fresh), "/cached/api/openapi.json")
	require.Equal(t, http.StatusOK, againRecorder.Code)
	assert.JSONEq(t, string(firstDoc), againRecorder.Body.String())

	// an instance under a path prefix describes the URLs it really answers
	prefixed := handleOpenAPI(&Config{HttpPathPrefix: "/logdy/", ServerIp: "127.0.0.1"})
	recorder := get(t, prefixed, "/logdy/api/openapi.json")
	require.Equal(t, http.StatusOK, recorder.Code)
	var prefixedDoc map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &prefixedDoc))
	assert.Contains(t, prefixedDoc["paths"].(map[string]any), "/logdy/api/v1/records")
}
