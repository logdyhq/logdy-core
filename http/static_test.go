package http

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func staticTestFS() fs.FS {
	return fstest.MapFS{
		"index.html":           {Data: []byte("<html><body>logdy</body></html>")},
		"assets/index-a1b.js":  {Data: []byte(strings.Repeat("console.log(1);", 200))},
		"assets/index-c3d.css": {Data: []byte(strings.Repeat("body{color:red}", 50))},
		"main.wasm":            {Data: []byte("\x00asm\x01\x00\x00\x00" + strings.Repeat("wasm", 100))},
		"icon.ico":             {Data: []byte{0, 1, 2, 3}},
		"fonts/ui.ttf":         {Data: []byte{0, 1, 2, 3}},
		"manual.pdf":           {Data: []byte("%PDF-1.4")},
	}
}

func staticTestHandler() http.Handler {
	return newStaticAssets(staticTestFS()).handler()
}

func TestStaticIndex(t *testing.T) {
	rec := httptest.NewRecorder()
	staticTestHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "text/html; charset=utf-8", rec.Header().Get("Content-Type"))
	assert.Equal(t, "no-cache", rec.Header().Get("Cache-Control"))
	assert.NotEmpty(t, rec.Header().Get("ETag"))
	assert.Contains(t, rec.Header().Get("Vary"), "Accept-Encoding")
	assert.Equal(t, "<html><body>logdy</body></html>", rec.Body.String())
	assert.Equal(t, "31", rec.Header().Get("Content-Length"))
}

func TestStaticHashedAssetIsImmutable(t *testing.T) {
	rec := httptest.NewRecorder()
	staticTestHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/index-a1b.js", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "text/javascript; charset=utf-8", rec.Header().Get("Content-Type"))
	assert.Equal(t, "public, max-age=31536000, immutable", rec.Header().Get("Cache-Control"))
	assert.Empty(t, rec.Header().Get("Content-Encoding"))
	assert.Equal(t, strings.Repeat("console.log(1);", 200), rec.Body.String())

	// index.html is revalidated, the assets named with a hash are not
	rec = httptest.NewRecorder()
	staticTestHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/index.html", nil))
	assert.Equal(t, "no-cache", rec.Header().Get("Cache-Control"))
}

func TestStaticGzip(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/assets/index-a1b.js", nil)
	req.Header.Set("Accept-Encoding", "br, gzip")
	staticTestHandler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "gzip", rec.Header().Get("Content-Encoding"))
	assert.Contains(t, rec.Header().Get("Vary"), "Accept-Encoding")
	assert.Less(t, rec.Body.Len(), 600, "the test bundle compresses")
	assert.Equal(t, strconv.Itoa(rec.Body.Len()), rec.Header().Get("Content-Length"))

	zr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	require.NoError(t, err)
	body, err := io.ReadAll(zr)
	require.NoError(t, err)
	assert.Equal(t, strings.Repeat("console.log(1);", 200), string(body))

	// a refused encoding falls back to the raw file
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/assets/index-a1b.js", nil)
	req.Header.Set("Accept-Encoding", "gzip;q=0")
	staticTestHandler().ServeHTTP(rec, req)
	assert.Empty(t, rec.Header().Get("Content-Encoding"))
	assert.Equal(t, strings.Repeat("console.log(1);", 200), rec.Body.String())
}

func TestStaticETagRevalidation(t *testing.T) {
	handler := staticTestHandler()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/assets/index-c3d.css", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	gzEtag := rec.Header().Get("ETag")
	assert.True(t, strings.HasSuffix(gzEtag, `-gz"`))

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/assets/index-c3d.css", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("If-None-Match", gzEtag)
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotModified, rec.Code)
	assert.Empty(t, rec.Body.String())

	// the raw representation has its own tag, and a weak or listed form matches
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/assets/index-c3d.css", nil)
	handler.ServeHTTP(rec, req)
	rawEtag := rec.Header().Get("ETag")
	assert.NotEqual(t, gzEtag, rawEtag)

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/assets/index-c3d.css", nil)
	req.Header.Set("If-None-Match", `"other", `+rawEtag)
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotModified, rec.Code)

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/assets/index-c3d.css", nil)
	req.Header.Set("If-None-Match", "W/"+rawEtag)
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotModified, rec.Code)
}

func TestStaticWasmAndUncompressible(t *testing.T) {
	handler := staticTestHandler()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/main.wasm", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "application/wasm", rec.Header().Get("Content-Type"))
	assert.Equal(t, "gzip", rec.Header().Get("Content-Encoding"))
	assert.Equal(t, "no-cache", rec.Header().Get("Cache-Control"))

	for _, path := range []string{"/icon.ico", "/fonts/ui.ttf"} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		handler.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, path)
		assert.Empty(t, rec.Header().Get("Content-Encoding"), path)
		assert.Empty(t, rec.Header().Get("Vary"), path)
	}
}

func TestStaticMethodsAndMissing(t *testing.T) {
	handler := staticTestHandler()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/assets/index-a1b.js", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "3000", rec.Header().Get("Content-Length"))
	assert.Empty(t, rec.Body.String())

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nope.js", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)

	// a directory is not a file, and a traversal never leaves the embedded UI
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/../../secret", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestStaticHelpers(t *testing.T) {
	assert.True(t, acceptsGzip("gzip"))
	assert.True(t, acceptsGzip("br, gzip"))
	assert.True(t, acceptsGzip("GZIP"))
	assert.False(t, acceptsGzip("gzip;q=0"))
	assert.False(t, acceptsGzip("br"))
	assert.False(t, acceptsGzip(""))

	assert.True(t, staticCompressible("a/b.js"))
	assert.True(t, staticCompressible("main.wasm"))
	assert.False(t, staticCompressible("icon.ico"))
	assert.False(t, staticCompressible("fonts/ui.woff2"))

	assert.Equal(t, "text/javascript; charset=utf-8", staticContentType("x.js"))
	assert.Equal(t, "application/wasm", staticContentType("main.wasm"))
	assert.Equal(t, "image/png", staticContentType("a.PNG"))
	assert.Equal(t, "application/octet-stream", staticContentType("noext"))
	// the mime table answers types the UI does not ship
	assert.Equal(t, "application/pdf", staticContentType("manual.pdf"))
}

func TestStaticStarETag(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manual.pdf", nil)
	req.Header.Set("If-None-Match", "*")
	staticTestHandler().ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotModified, rec.Code)

	rec = httptest.NewRecorder()
	staticTestHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manual.pdf", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "application/pdf", rec.Header().Get("Content-Type"))
	assert.Empty(t, rec.Header().Get("Content-Encoding"), "pdf is not compressed")
}

func TestStaticWarmCompressesInBackground(t *testing.T) {
	assets := newStaticAssets(staticTestFS())
	assets.warm()
	require.Eventually(t, func() bool {
		asset, err := assets.get("assets/index-a1b.js")
		if err != nil {
			return false
		}
		asset.gzOnce.Do(func() {})
		return len(asset.gz) > 0
	}, 3*time.Second, 5*time.Millisecond, "warm() compresses the bundle in the background")
}

func TestStaticUsesTheEmbeddedUI(t *testing.T) {
	assets, err := Assets()
	require.NoError(t, err)
	index, err := fs.ReadFile(assets, "index.html")
	require.NoError(t, err)
	assert.Contains(t, string(index), "<div id=\"app\">")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	newStaticAssets(assets).handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "text/html; charset=utf-8", rec.Header().Get("Content-Type"))
	assert.Equal(t, "gzip", rec.Header().Get("Content-Encoding"))
}
