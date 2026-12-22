package http

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestV1BufferResetEmptiesTheBufferAndDetachesSources(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)
	f.ingestJSON(t, 5)
	f.config.UiPass = "secret"
	src := newFakeSources()
	_, err := src.Attach("nginx")
	require.NoError(t, err)
	f.config.Sources = src
	require.Equal(t, 5, f.clients.Window().Count)

	// the password and the method guard the reset like they guard the limits
	rec := httptest.NewRecorder()
	handleV1BufferReset(f.config, f.clients)(rec, httptest.NewRequest(
		http.MethodPost, "/api/v1/buffer/reset?password=wrong", nil))
	assert.Equal(t, http.StatusForbidden, rec.Code)

	rec = httptest.NewRecorder()
	handleV1BufferReset(f.config, f.clients)(rec, httptest.NewRequest(
		http.MethodGet, "/api/v1/buffer/reset?password=secret", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	handleV1BufferReset(f.config, f.clients)(rec, httptest.NewRequest(
		http.MethodPost, "/api/v1/buffer/reset?password=secret", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	assert.Equal(t, 0, f.clients.Window().Count, "the buffer is emptied")
	assert.Empty(t, src.attached, "every attached source is detached")
}
