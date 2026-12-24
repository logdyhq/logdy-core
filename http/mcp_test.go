package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	. "github.com/logdyhq/logdy-core/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tools are the operations the table marks, one for one: a tool without
// an operation, or an operation that should be a tool and is not, fails here.
func TestMCPToolsAreTheToolMarkedOperations(t *testing.T) {
	tools := MCPTools()

	want := map[string]bool{}
	for _, op := range apiOperationTable {
		if op.Tool != nil {
			want[op.Tool.Name] = true
		}
	}

	got := map[string]bool{}
	for _, tool := range tools {
		got[tool.Name] = true
		assert.NotEmpty(t, tool.Description, tool.Name)
		require.NotNil(t, tool.InputSchema, tool.Name)
		assert.Equal(t, "object", tool.InputSchema["type"], tool.Name)
	}
	assert.Equal(t, want, got)
}

// A tool's input schema is the operation's own parameters and body: the same
// names, the same required set — the schema the API serves is the schema the
// agent sees.
func TestMCPToolInputSchemasMatchTheOpenAPI(t *testing.T) {
	spec, err := BuildOpenAPI(&Config{HttpPathPrefix: "/", ServerIp: "127.0.0.1"})
	require.NoError(t, err)

	for _, tool := range MCPTools() {
		item, ok := spec.Paths.MapOfPathItemValues[tool.Operation.Path]
		require.True(t, ok, tool.Name)
		docOp, ok := item.MapOfOperationValues[strings.ToLower(tool.Operation.Method)]
		require.True(t, ok, tool.Name)

		props := tool.InputSchema["properties"].(map[string]any)

		fromDoc := map[string]bool{}
		for _, param := range docOp.Parameters {
			if param.Parameter != nil {
				fromDoc[param.Parameter.Name] = true
			}
		}
		if docOp.RequestBody != nil && docOp.RequestBody.RequestBody != nil {
			if mt, ok := docOp.RequestBody.RequestBody.Content["application/json"]; ok && mt.Schema != nil {
				if mt.Schema.SchemaReference != nil {
					name := strings.TrimPrefix(mt.Schema.SchemaReference.Ref, "#/components/schemas/")
					if target, ok := spec.ComponentsEns().Schemas.MapOfSchemaOrRefValues[name]; ok && target.Schema != nil {
						for prop := range target.Schema.Properties {
							fromDoc[prop] = true
						}
					}
				} else if mt.Schema.Schema != nil {
					for prop := range mt.Schema.Schema.Properties {
						fromDoc[prop] = true
					}
				}
			}
		}

		seen := map[string]bool{}
		for name := range props {
			seen[name] = true
			assert.True(t, fromDoc[name], "%s: tool property %q is not a parameter of the operation", tool.Name, name)
		}
		for name := range fromDoc {
			assert.True(t, seen[name], "%s: parameter %q is in the API but not in the tool", tool.Name, name)
		}
	}
}

// The HTTP transport answers initialize, tools/list and tools/call over
// POST /mcp, in-process: a tool runs the handler the router registered.
func TestMCPHttpTransport(t *testing.T) {
	config := testAPIConfig()
	f := newHandlersFixture(t)
	f.ingest(linesWithLevel()...)

	handler := handleMCP(config, f.clients)

	post := func(t *testing.T, body string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler(recorder, req)
		require.Equal(t, http.StatusOK, recorder.Code, body)

		var out map[string]any
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &out))

		return out
	}

	init := post(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	result := init["result"].(map[string]any)
	assert.Equal(t, "2025-06-18", result["protocolVersion"])
	assert.Equal(t, "logdy", result["serverInfo"].(map[string]any)["name"])

	list := post(t, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	assert.Len(t, list["result"].(map[string]any)["tools"], len(MCPTools()))

	call := post(t, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"records","arguments":{"limit":5}}}`)
	content := call["result"].(map[string]any)["content"].([]any)
	text := content[0].(map[string]any)["text"].(string)

	var page recordsResponse
	require.NoError(t, json.Unmarshal([]byte(text), &page))
	assert.Equal(t, 5, page.Returned, "the records tool returns the API's records page")

	unknown := post(t, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"nope","arguments":{}}}`)
	rpcErr := unknown["error"].(map[string]any)
	assert.Equal(t, float64(-32602), rpcErr["code"])
}

// linesWithLevel is a small buffer the MCP test can query: two levels, the
// same shape the read API tests use.
func linesWithLevel() []string {
	return []string{
		`{"level":"error","msg":"disk full"}`,
		`{"level":"info","msg":"ok"}`,
		`{"level":"error","msg":"disk full again"}`,
		`{"level":"info","msg":"ok"}`,
		`{"level":"error","msg":"third"}`,
	}
}

// The stdio transport answers the same messages: tools/list lists the table's
// tools, tools/call turns arguments into the operation's query and body.
func TestMCPStdioMessages(t *testing.T) {
	tools := MCPTools()

	var got opCall
	call := func(op APIOperation, query url.Values, body []byte) (int, []byte) {
		got = opCall{method: op.Method, path: op.Path, query: query.Encode(), body: string(body)}

		return http.StatusOK, []byte(`{"ok":true}`)
	}

	answer := MCPHandleMessage([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"records","arguments":{"limit":3,"q":"level == \"error\"","facet":["Level:error","Level:info"]}}}`), tools, call)
	require.NotNil(t, answer)

	assert.Equal(t, http.MethodGet, got.method)
	assert.Equal(t, "/api/v1/records", got.path)
	assert.Contains(t, got.query, "limit=3")
	assert.Contains(t, got.query, "q=level+%3D%3D+%22error%22")
	assert.Contains(t, got.query, "facet=Level%3Aerror")
	assert.Contains(t, got.query, "facet=Level%3Ainfo")
	assert.Empty(t, got.body)

	// a body goes to the JSON body, a query argument to the query
	MCPHandleMessage([]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"sources_attach","arguments":{"sources":["nginx"],"follow":false}}}`), tools, call)
	assert.Equal(t, http.MethodPost, got.method)
	assert.Equal(t, "/api/sources/attach", got.path)
	assert.JSONEq(t, `{"sources":["nginx"],"follow":false}`, got.body)
	assert.Empty(t, got.query)

	// an argument that is neither: the tool reports it, the request is not sent
	answer = MCPHandleMessage([]byte(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"records","arguments":{"nope":1}}}`), tools, call)
	assert.Contains(t, string(answer), "unknown argument")

	// a notification has no answer, an unknown method is an error
	assert.Nil(t, MCPHandleMessage([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`), tools, call))
	assert.Contains(t, string(MCPHandleMessage([]byte(`{"jsonrpc":"2.0","id":4,"method":"nope"}`), tools, call)), "-32601")
}

type opCall struct {
	method string
	path   string
	query  string
	body   string
}

// POST /mcp takes the read API's credentials: the UI password (bearer or the
// query the browser uses), the API key, or — with no secret — loopback only.
func TestMCPHttpAuth(t *testing.T) {
	f := newHandlersFixture(t)

	cases := []struct {
		name     string
		config   *Config
		password string
		bearer   string
		want     int
	}{
		{"password in the query", &Config{HttpPathPrefix: "/", UiPass: "secret"}, "secret", "", http.StatusOK},
		{"password as the bearer", &Config{HttpPathPrefix: "/", UiPass: "secret"}, "", "secret", http.StatusOK},
		{"no credentials", &Config{HttpPathPrefix: "/", UiPass: "secret"}, "", "", http.StatusForbidden},
		{"wrong password", &Config{HttpPathPrefix: "/", UiPass: "secret"}, "nope", "", http.StatusForbidden},
		{"api key as the bearer", &Config{HttpPathPrefix: "/", ApiKey: "key"}, "", "key", http.StatusOK},
		{"api key as a query password", &Config{HttpPathPrefix: "/", ApiKey: "key"}, "key", "", http.StatusForbidden},
		{"loopback with no secret", &Config{HttpPathPrefix: "/", ServerIp: "127.0.0.1"}, "", "", http.StatusOK},
		{"off loopback with no secret", &Config{HttpPathPrefix: "/", ServerIp: "0.0.0.0"}, "", "", http.StatusForbidden},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := handleMCP(tc.config, f.clients)
			req := httptest.NewRequest(http.MethodPost, "/mcp?password="+tc.password, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
			if tc.bearer != "" {
				req.Header.Set("Authorization", "Bearer "+tc.bearer)
			}
			recorder := httptest.NewRecorder()
			handler(recorder, req)
			assert.Equal(t, tc.want, recorder.Code)
		})
	}

	handler := handleMCP(testAPIConfig(), f.clients)

	get := httptest.NewRecorder()
	handler(get, httptest.NewRequest(http.MethodGet, "/mcp", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, get.Code)

	notification := httptest.NewRecorder()
	handler(notification, httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)))
	assert.Equal(t, http.StatusAccepted, notification.Code, "a notification has no answer")

	broken := httptest.NewRecorder()
	handler(broken, httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{not json`)))
	assert.Equal(t, http.StatusOK, broken.Code)
	assert.Contains(t, broken.Body.String(), "-32700")
}

// The protocol's edges: parse errors, batches, ping, bad params, the argument
// types, a failed operation as a tool result and a truncated one.
func TestMCPMessageEdgeCases(t *testing.T) {
	tools := MCPTools()

	var seenQuery, seenBody string
	call := func(op APIOperation, query url.Values, body []byte) (int, []byte) {
		seenQuery, seenBody = query.Encode(), string(body)
		if op.ID == "log_ingest" {
			return http.StatusInternalServerError, []byte(`{"error":"nope"}`)
		}
		return http.StatusOK, []byte(`{"ok":true}`)
	}

	assert.Nil(t, MCPHandleMessage([]byte("  \n "), tools, call), "an empty line is not a message")
	assert.Nil(t, MCPHandleMessage([]byte(`[{"jsonrpc":"2.0","method":"notifications/initialized"}]`), tools, call), "a batch of notifications has no answer")

	assert.Contains(t, string(MCPHandleMessage([]byte(`{not json`), tools, call)), "-32700")
	assert.Contains(t, string(MCPHandleMessage([]byte(`[1,2]`), tools, call)), "-32700")

	batch := MCPHandleMessage([]byte(`[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/initialized"}]`), tools, call)
	var answers []map[string]any
	require.NoError(t, json.Unmarshal(batch, &answers))
	assert.Len(t, answers, 1, "the notification in the batch has no answer")

	assert.Contains(t, string(MCPHandleMessage([]byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`), tools, call)), `"result"`)

	assert.Contains(t, string(MCPHandleMessage([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":"nope"}`), tools, call)), "-32602")

	// every argument type reaches the query or the body in its own form
	MCPHandleMessage([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"records","arguments":{"limit":3,"q":"x","bytes":1.5,"columns":false,"facet":["A:1","B:2"],"order":null}}}`), tools, call)
	assert.Equal(t, "bytes=1.5&columns=false&facet=A%3A1&facet=B%3A2&limit=3&q=x", seenQuery)

	// a nested array repeats the values; something that is not a scalar or an
	// array is rendered as text rather than dropped
	MCPHandleMessage([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"records","arguments":{"facet":[["A:1"],["B:2"]],"q":{"no":"way"}}}}`), tools, call)
	assert.Contains(t, seenQuery, "facet=A%3A1")
	assert.Contains(t, seenQuery, "q=map%5Bno%3Away%5D")

	MCPHandleMessage([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"log_ingest","arguments":{"logs":[{"ts":1,"log":"x"}],"source":"agent"}}}`), tools, call)
	assert.Contains(t, seenBody, `"source":"agent"`)

	// a failed operation is a tool result with isError and the API's body
	failed := MCPHandleMessage([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"log_ingest","arguments":{"logs":[]}}}`), tools, call)
	assert.Contains(t, string(failed), `"isError":true`)
	assert.Contains(t, string(failed), `nope`)

	// an empty failure body still says what happened
	empty := MCPHandleMessage([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"records","arguments":{}}}`), tools, func(APIOperation, url.Values, []byte) (int, []byte) {
		return http.StatusForbidden, nil
	})
	assert.Contains(t, string(empty), "status 403")

	// an answer larger than the cap is truncated, not shipped whole
	big := MCPHandleMessage([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"records","arguments":{}}}`), tools, func(APIOperation, url.Values, []byte) (int, []byte) {
		return http.StatusOK, []byte(strings.Repeat("x", mcpMaxBody+10))
	})
	assert.Contains(t, string(big), "truncated")
	assert.Less(t, len(big), mcpMaxBody+1024)
}

// The in-process dispatch runs the registered handler with the credentials the
// caller sent, and the credentials are both a bearer and the query password.
func TestMCPDispatch(t *testing.T) {
	// the ingest handler sends to the process channel; in a test it is ours
	oldChannel := Ch
	Ch = make(chan Message, 16)
	t.Cleanup(func() { Ch = oldChannel })

	config := testAPIConfig()
	f := newHandlersFixture(t)
	f.ingest(linesWithLevel()...)

	creds := MCPCredentials{Bearer: "b", Password: "p"}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil)
	req.URL.RawQuery = ""
	creds.apply(req)
	assert.Equal(t, "Bearer b", req.Header.Get("Authorization"))
	assert.Equal(t, "p", req.URL.Query().Get("password"))

	dispatch := MCPDispatch(config, f.clients, MCPCredentials{})
	op := operationByID(t, "records")
	status, body := dispatch(op, url.Values{"limit": {"2"}}, nil)
	require.Equal(t, http.StatusOK, status)

	var page recordsResponse
	require.NoError(t, json.Unmarshal(body, &page))
	assert.Equal(t, 2, page.Returned)

	// a read with no credentials on an instance that has a password is refused
	locked := MCPDispatch(&Config{HttpPathPrefix: "/", UiPass: "secret"}, f.clients, MCPCredentials{})
	status, body = locked(op, url.Values{"limit": {"2"}}, nil)
	assert.Equal(t, http.StatusForbidden, status)
	assert.Contains(t, string(body), "error")

	// a request the dispatch builds for a body-carrying operation; the ingest
	// wants the API key, so it gets its own instance
	ingest := operationByID(t, "log_ingest")
	status, _ = dispatch(ingest, nil, []byte(`{"logs":[{"ts":1,"log":"x"}],"source":"t"}`))
	assert.Equal(t, http.StatusUnauthorized, status, "the ingest has no key here")

	keyed := MCPDispatch(&Config{HttpPathPrefix: "/", ServerIp: "127.0.0.1", ApiKey: "key"}, f.clients, MCPCredentials{Bearer: "key"})
	status, _ = keyed(ingest, nil, []byte(`{"logs":[{"ts":1,"log":"x"}],"source":"t"}`))
	assert.Equal(t, http.StatusAccepted, status)
}

// The annotations come from the table: the reads are read-only, the three
// destructive operations are marked, a repeat of the idempotent ones is safe.
func TestMCPToolAnnotations(t *testing.T) {
	tools := map[string]MCPToolDef{}
	for _, tool := range MCPTools() {
		tools[tool.Name] = tool
	}

	assert.Equal(t, map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true}, tools["records"].Annotations)
	assert.Equal(t, map[string]any{"readOnlyHint": false, "destructiveHint": true, "idempotentHint": true}, tools["buffer_reset"].Annotations)
	assert.Equal(t, map[string]any{"readOnlyHint": false, "destructiveHint": false, "idempotentHint": false}, tools["sources_attach"].Annotations)
	assert.Equal(t, map[string]any{"readOnlyHint": false, "destructiveHint": true, "idempotentHint": false}, tools["config_save"].Annotations)
}

// operationByID finds the table's operation by its id.
func operationByID(t *testing.T, id string) APIOperation {
	t.Helper()
	for _, op := range apiOperationTable {
		if op.ID == id {
			return op
		}
	}
	t.Fatalf("no operation %q", id)

	return APIOperation{}
}
