package http

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func okHandler(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ok"))
}

// The read API is the web UI's own data path since records stopped travelling
// over the websocket: the UI password must unlock it, the api key keeps
// working for agents, and an unauthenticated remote reader still gets 403.
func TestReadApiMiddlewareAuth(t *testing.T) {
	cases := []struct {
		name   string
		config Config
		req    func(*http.Request)
		url    string
		want   int
	}{
		{
			name:   "ui password via query unlocks reads",
			config: Config{UiPass: "secret", ServerIp: "0.0.0.0"},
			url:    "/api/v1/records?password=secret",
			want:   http.StatusOK,
		},
		{
			name:   "ui password via bearer unlocks reads",
			config: Config{UiPass: "secret", ServerIp: "0.0.0.0"},
			req:    func(r *http.Request) { r.Header.Set(API_KEY_HEADER_NAME, "Bearer secret") },
			want:   http.StatusOK,
		},
		{
			name:   "wrong ui password stays refused remotely",
			config: Config{UiPass: "secret", ServerIp: "0.0.0.0"},
			url:    "/api/v1/records?password=wrong",
			want:   http.StatusForbidden,
		},
		{
			name:   "unauthenticated remote read is refused",
			config: Config{ServerIp: "0.0.0.0"},
			want:   http.StatusForbidden,
		},
		{
			name:   "loopback without credentials stays usable",
			config: Config{ServerIp: "127.0.0.1"},
			want:   http.StatusOK,
		},
		{
			name:   "api key still required when configured",
			config: Config{ApiKey: "k3y", ServerIp: "0.0.0.0"},
			want:   http.StatusUnauthorized,
		},
		{
			name:   "api key unlocks agent reads",
			config: Config{ApiKey: "k3y", ServerIp: "0.0.0.0"},
			req:    func(r *http.Request) { r.Header.Set(API_KEY_HEADER_NAME, "Bearer k3y") },
			want:   http.StatusOK,
		},
		{
			name:   "ui password works when an api key is also set",
			config: Config{ApiKey: "k3y", UiPass: "secret", ServerIp: "0.0.0.0"},
			url:    "/api/v1/records?password=secret",
			want:   http.StatusOK,
		},
		{
			name:   "api key works when a ui password is also set",
			config: Config{ApiKey: "k3y", UiPass: "secret", ServerIp: "0.0.0.0"},
			req:    func(r *http.Request) { r.Header.Set(API_KEY_HEADER_NAME, "Bearer k3y") },
			want:   http.StatusOK,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			url := tc.url
			if url == "" {
				url = "/api/v1/records"
			}
			req := httptest.NewRequest(http.MethodGet, url, nil)
			if tc.req != nil {
				tc.req(req)
			}
			rec := httptest.NewRecorder()

			readApiMiddleware(&tc.config, okHandler)(rec, req)
			assert.Equal(t, tc.want, rec.Code)
		})
	}
}
