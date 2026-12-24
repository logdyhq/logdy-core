package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mcpTestCommand builds the command runMCPServer reads its flags from.
func mcpTestCommand(url, password, apiKey string) *cobra.Command {
	cmd := &cobra.Command{}
	cmd.Flags().String("url", url, "")
	cmd.Flags().String("password", password, "")
	cmd.Flags().String("api-key", apiKey, "")
	cmd.Flags().String("api-prefix", "", "")

	return cmd
}

// The stdio server over a running instance: initialize, a tool call that
// succeeds, one the instance refuses (a tool result with isError), and the
// instance that is not there at all.
func TestMCPServerOverStdio(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/meta":
			if r.Header.Get("Authorization") != "Bearer pw" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}
			_, _ = w.Write([]byte(`{"records":3}`))
		case "/api/v1/records":
			_, _ = w.Write([]byte(`{"items":[],"returned":0}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"meta","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"records","arguments":{"limit":2}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"sources_list","arguments":{}}}`,
	}

	out := &bytes.Buffer{}
	require.NoError(t, runMCPServer(mcpTestCommand(srv.URL, "pw", ""), strings.NewReader(strings.Join(requests, "\n")+"\n"), out))

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, lines, 4)

	assert.Contains(t, lines[0], `"protocolVersion":"2025-06-18"`)
	assert.Contains(t, lines[1], `\"records\":3`, "the meta tool's body came from the instance")
	assert.Contains(t, lines[2], `\"returned\":0`)
	assert.Contains(t, lines[3], `"isError":true`, "a 404 is a tool result, not a protocol error")
	assert.Contains(t, lines[3], "not found")

	// the api key is the bearer when there is one
	var sawKey bool
	keyed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawKey = r.Header.Get("Authorization") == "Bearer key"
		_, _ = w.Write([]byte(`{}`))
	}))
	defer keyed.Close()

	out.Reset()
	require.NoError(t, runMCPServer(mcpTestCommand(keyed.URL, "", "key"), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"meta","arguments":{}}}`+"\n"), out))
	assert.True(t, sawKey)
	assert.Contains(t, out.String(), `"result"`)
}

// An instance that does not answer, and a URL that is not one: both come back
// as a tool result with an explanation, never as a crash.
func TestMCPServerUnreachableInstance(t *testing.T) {
	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := closed.URL
	closed.Close()

	for name, target := range map[string]string{
		"closed port": url,
		"bad url":     "://not-a-url",
	} {
		t.Run(name, func(t *testing.T) {
			in := io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"meta","arguments":{}}}` + "\n"))
			out := &bytes.Buffer{}
			require.NoError(t, runMCPServer(mcpTestCommand(target, "pw", ""), in, out))
			assert.Contains(t, out.String(), `"isError":true`)
		})
	}
}

// A huge URL is a request that cannot be built, and the answer says so.
func TestMCPServerUnbuildableRequest(t *testing.T) {
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"meta","arguments":{}}}` + "\n")
	out := &bytes.Buffer{}
	require.NoError(t, runMCPServer(mcpTestCommand("http://127.0.0.1:8080\n", "", ""), in, out))
	assert.NotEmpty(t, out.String())
}

func TestMustJSON(t *testing.T) {
	assert.Equal(t, `"a\"b"`, mustJSON(`a"b`))
}
