package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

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
