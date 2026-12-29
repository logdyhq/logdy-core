package http

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

// The Web UI is embedded in the binary, and its JavaScript bundle is large
// (the layout handler compiler alone is a few megabytes). Two things make it
// bearable over a slow link: it goes out gzipped when the browser accepts it
// (the bundle shrinks about threefold), and the browser can cache it — the
// hashed files under assets/ never change under the same name, everything else
// (index.html, the wasm, fonts) revalidates with a cheap 304 through the ETag.
type staticAssets struct {
	fsys  fs.FS
	mu    sync.Mutex
	files map[string]*staticAsset
}

type staticAsset struct {
	raw    []byte
	etag   string
	gz     []byte
	gzErr  error
	gzOnce sync.Once
}

func newStaticAssets(fsys fs.FS) *staticAssets {
	return &staticAssets{fsys: fsys, files: map[string]*staticAsset{}}
}

// staticContentTypes pins the types the UI is built from: the system mime
// database is not available on every host, and a wrong type for the module
// script or the wasm breaks the page.
var staticContentTypes = map[string]string{
	".html":        "text/html; charset=utf-8",
	".htm":         "text/html; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".mjs":         "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".json":        "application/json; charset=utf-8",
	".map":         "application/json; charset=utf-8",
	".svg":         "image/svg+xml",
	".wasm":        "application/wasm",
	".ico":         "image/x-icon",
	".png":         "image/png",
	".jpg":         "image/jpeg",
	".jpeg":        "image/jpeg",
	".gif":         "image/gif",
	".webp":        "image/webp",
	".ttf":         "font/ttf",
	".otf":         "font/otf",
	".woff":        "font/woff",
	".woff2":       "font/woff2",
	".txt":         "text/plain; charset=utf-8",
	".xml":         "application/xml; charset=utf-8",
	".webmanifest": "application/manifest+json",
}

func staticContentType(name string) string {
	if ct, ok := staticContentTypes[strings.ToLower(path.Ext(name))]; ok {
		return ct
	}
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

// staticCompressible says which files are worth gzipping: text and wasm shrink
// a lot, images and fonts are already compressed.
func staticCompressible(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".js", ".mjs", ".css", ".html", ".htm", ".json", ".svg", ".txt", ".wasm", ".map", ".xml":
		return true
	}
	return false
}

func acceptsGzip(header string) bool {
	for _, part := range strings.Split(header, ",") {
		token := strings.TrimSpace(part)
		if token == "" {
			continue
		}
		name, params, _ := strings.Cut(token, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		// gzip;q=0 explicitly refuses the encoding
		if strings.Contains(strings.ReplaceAll(params, " ", ""), "q=0") {
			return false
		}
		return true
	}
	return false
}

func etagMatches(header, etag string) bool {
	for _, candidate := range strings.Split(header, ",") {
		c := strings.TrimSpace(candidate)
		if c == "*" {
			return true
		}
		c = strings.TrimPrefix(c, "W/")
		if c == etag {
			return true
		}
	}
	return false
}

func (s *staticAssets) get(name string) (*staticAsset, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if asset, ok := s.files[name]; ok {
		return asset, nil
	}
	raw, err := fs.ReadFile(s.fsys, name)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	asset := &staticAsset{raw: raw, etag: `"` + hex.EncodeToString(sum[:12]) + `"`}
	s.files[name] = asset
	return asset, nil
}

func (a *staticAsset) gzipped() ([]byte, error) {
	a.gzOnce.Do(func() {
		var buf bytes.Buffer
		w := gzip.NewWriter(&buf)
		if _, err := w.Write(a.raw); err != nil {
			a.gzErr = err
			return
		}
		if err := w.Close(); err != nil {
			a.gzErr = err
			return
		}
		a.gz = buf.Bytes()
	})
	return a.gz, a.gzErr
}

// warm compresses the big compressible files in the background so the first
// browser request does not pay for it. The bundle is the one that matters.
func (s *staticAssets) warm() {
	go func() {
		_ = fs.WalkDir(s.fsys, ".", func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !staticCompressible(name) {
				return nil
			}
			asset, err := s.get(name)
			if err != nil {
				return nil
			}
			_, _ = asset.gzipped()
			return nil
		})
	}()
}

// handler serves the embedded UI. The request path is relative to the prefix
// (the router strips it), and "/" is index.html.
func (s *staticAssets) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			httpError("method not allowed", w, http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" || name == "." {
			name = "index.html"
		}
		info, err := fs.Stat(s.fsys, name)
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		asset, err := s.get(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}

		compressible := staticCompressible(name)
		etag := asset.etag
		payload := asset.raw
		useGzip := compressible && acceptsGzip(r.Header.Get("Accept-Encoding"))
		if useGzip {
			if gz, err := asset.gzipped(); err == nil {
				payload = gz
				etag = strings.TrimSuffix(asset.etag, `"`) + `-gz"`
			}
		}

		h := w.Header()
		h.Set("Content-Type", staticContentType(name))
		h.Set("ETag", etag)
		if compressible {
			h.Add("Vary", "Accept-Encoding")
		}
		// the build hashes the names under assets/: they never change, so the
		// browser can keep them for a year; the rest revalidates with the ETag
		if strings.HasPrefix(name, "assets/") {
			h.Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			h.Set("Cache-Control", "no-cache")
		}
		if etagMatches(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if useGzip {
			h.Set("Content-Encoding", "gzip")
		}
		h.Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(payload)
	})
}
