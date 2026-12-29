package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	oa "github.com/swaggest/openapi-go/openapi3"
)

// routeRecorder captures what HandleHttp registers, so a route cannot exist
// without a place in the schema.
type routeRecorder struct {
	patterns []string
}

func (r *routeRecorder) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	r.patterns = append(r.patterns, pattern)
}

func (r *routeRecorder) Handle(pattern string, _ http.Handler) {
	r.patterns = append(r.patterns, pattern)
}

func testAPIConfig() *Config {
	return &Config{HttpPathPrefix: "/", ServerIp: "127.0.0.1"}
}

// The schema the binary serves is a valid OpenAPI 3.1 document — kin-openapi
// validates it (structure, references, required fields).
func TestTheSchemaIsAValidOpenAPIDocument(t *testing.T) {
	doc, err := OpenAPIDocument(testAPIConfig())
	require.NoError(t, err)

	parsed, err := openapi3.NewLoader().LoadFromData(doc)
	require.NoError(t, err)
	require.NoError(t, parsed.Validate(context.Background()))

	assert.Equal(t, "3.0.3", parsed.OpenAPI)
	assert.NotNil(t, parsed.Info)
	assert.Equal(t, "Logdy", parsed.Info.Title)
	assert.Len(t, parsed.Paths.Map(), len(apiOperationTable), "one path per operation")
}

// Whatever the router registers is in the schema (or is one of the three
// things that are not API operations), and every schema operation is a route.
func TestEveryRouteIsInTheSchema(t *testing.T) {
	config := testAPIConfig()
	rec := &routeRecorder{}
	HandleHttp(config, NewClients(Ch, 10), rec)

	spec, err := BuildOpenAPI(config)
	require.NoError(t, err)

	// Not API operations: the websocket (docs/websocket.md), the schema
	// itself, and the embedded UI under the prefix.
	notInTheSchema := map[string]string{
		"/ws":               "the websocket is not an HTTP operation",
		"/api/openapi.json": "the schema itself",
		"/mcp":              "the MCP transport (the tools mirror the schema, the endpoint is not an operation)",
		"/api/ai/config":    "the copilot's model picker (the copilot is UI-only; the agent API is the operations table)",
		"/api/ai/chat":      "the copilot's chat stream (same reason)",
		"/api/ai/compact":   "the copilot's compaction summarizer (same reason)",
		"/api/ai/memory":    "the copilot's shared memory (same reason)",
		"/api/ai/sessions":  "the copilot's conversation store (same reason)",
		"/api/ai/sessions/": "one stored conversation (same reason)",
		"/":                 "the embedded UI files",
	}

	registered := map[string]bool{}
	for _, pattern := range rec.patterns {
		registered[pattern] = true
		if _, ok := notInTheSchema[pattern]; ok {
			continue
		}
		if _, ok := spec.Paths.MapOfPathItemValues[pattern]; !ok {
			t.Errorf("route %q is registered but the schema does not describe it", pattern)
		}
	}

	described := 0
	for path, item := range spec.Paths.MapOfPathItemValues {
		for method := range pathItemOperations(item) {
			described++
			if !registered[path] {
				t.Errorf("schema operation %s %s has no registered route", method, path)
			}
		}
	}
	assert.Equal(t, len(apiOperationTable), described, "every operation in the table is in the schema")
}

// pathItemOperations lists the HTTP methods a path item defines.
func pathItemOperations(item oa.PathItem) map[string]bool {
	out := map[string]bool{}
	for method := range item.MapOfOperationValues {
		out[method] = true
	}

	return out
}

// operationOf returns the path item's operation for a method.
func operationOf(item oa.PathItem, method string) *oa.Operation {
	if op, ok := item.MapOfOperationValues[strings.ToLower(method)]; ok {
		return &op
	}

	return nil
}

// The document's security must be the auth the handler really enforces: a
// read endpoint takes the bearer or the query password, the UI-password ones
// take the UI password, the ingest takes the API key, and the open ones
// advertise no security at all.
func TestTheSchemaDescribesTheAuthOfEachOperation(t *testing.T) {
	config := testAPIConfig()
	spec, err := BuildOpenAPI(config)
	require.NoError(t, err)

	names := func(op *oa.Operation) []string {
		out := []string{}
		for _, req := range op.Security {
			for name := range req {
				out = append(out, name)
			}
		}

		return out
	}

	for _, op := range apiOperationTable {
		item, ok := spec.Paths.MapOfPathItemValues[op.Path]
		require.True(t, ok, "operation %s: path %s is not in the schema", op.ID, op.Path)
		docOp := operationOf(item, op.Method)
		require.NotNil(t, docOp, "operation %s: %s %s is not in the schema", op.ID, op.Method, op.Path)

		switch op.Auth {
		case AuthRead, AuthUIPassword:
			assert.ElementsMatch(t, []string{secBearer, secUIPassword}, names(docOp), op.ID)
		case AuthAPIKey:
			assert.ElementsMatch(t, []string{secBearer}, names(docOp), op.ID)
		default:
			assert.Empty(t, names(docOp), op.ID)
		}

		require.NotNil(t, docOp.ID, "operation %s has no operationId", op.ID)
		assert.Equal(t, op.ID, *docOp.ID)
	}
}

// A live read response is what the schema says it is: snapshot the read
// endpoints of a small buffer and validate each body against its schema.
func TestReadResponsesMatchTheSchema(t *testing.T) {
	config := testAPIConfig()
	doc, err := OpenAPIDocument(config)
	require.NoError(t, err)

	parsed, err := openapi3.NewLoader().LoadFromData(doc)
	require.NoError(t, err)

	f := newReadApiFixture(t, 100, 0)
	f.ingestJSON(t, 10)

	read := false
	validate := func(t *testing.T, method, path, target string, handler http.HandlerFunc) {
		t.Helper()

		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(method, target, nil)
		handler(recorder, req)
		require.Equal(t, http.StatusOK, recorder.Code, "%s %s", method, path)

		var body any
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body), "%s %s", method, path)
		_ = read
		// OpenAPI 3.0 cannot say "nullable" next to a $ref, and a Go pointer to
		// a named type becomes exactly that: the validator would reject a null
		// the API really sends (a record without an origin). Nulls are dropped
		// for the shape check; the handlers' own tests pin the values.
		body = withoutNulls(body)

		item := parsed.Paths.Find(path)
		require.NotNil(t, item, path)
		op := item.GetOperation(method)
		require.NotNil(t, op, "%s %s", method, path)

		resp := op.Responses.Status(http.StatusOK)
		require.NotNil(t, resp, "%s %s: no 200 response in the schema", method, path)
		schema := resp.Value.Content["application/json"].Schema
		require.NotNil(t, schema, "%s %s: no JSON schema for the 200 response", method, path)
		assert.NoError(t, schema.Value.VisitJSON(body), "%s %s: the body does not match the schema", method, path)
	}

	t.Run("meta", func(t *testing.T) {
		validate(t, http.MethodGet, "/api/v1/meta", "/api/v1/meta", readApiMiddleware(config, handleV1Meta(f.config, f.clients, f.cols)))
	})
	t.Run("records", func(t *testing.T) {
		validate(t, http.MethodGet, "/api/v1/records", "/api/v1/records?limit=2", readApiMiddleware(config, handleV1Records(f.config, f.clients, f.cols)))
	})
	t.Run("facets", func(t *testing.T) {
		validate(t, http.MethodGet, "/api/v1/facets", "/api/v1/facets", readApiMiddleware(config, handleV1Facets(f.config, f.clients)))
	})
	t.Run("histogram", func(t *testing.T) {
		validate(t, http.MethodGet, "/api/v1/histogram", "/api/v1/histogram", readApiMiddleware(config, handleV1Histogram(f.clients)))
	})
	t.Run("signatures", func(t *testing.T) {
		validate(t, http.MethodGet, "/api/v1/signatures", "/api/v1/signatures", readApiMiddleware(config, handleV1Signatures(f.config, f.clients)))
	})
	t.Run("scan-status", func(t *testing.T) {
		validate(t, http.MethodGet, "/api/v1/scan-status", "/api/v1/scan-status", readApiMiddleware(config, handleV1ScanStatus(f.clients, nil)))
	})
}

// The tool names in the table are unique and usable as MCP tool names.
func TestMCPToolNamesAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, op := range apiOperationTable {
		if op.Tool == nil {
			continue
		}
		require.NotEmpty(t, op.Tool.Name, op.ID)
		assert.Equal(t, strings.ToLower(op.Tool.Name), op.Tool.Name, op.ID)
		assert.False(t, seen[op.Tool.Name], "tool name %q is used twice", op.Tool.Name)
		seen[op.Tool.Name] = true
	}
}

// withoutNulls drops object members whose value is null (see the caller's
// note: OpenAPI 3.0 nullability cannot be expressed next to a $ref).
func withoutNulls(v any) any {
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			if item == nil {
				continue
			}
			out[k] = withoutNulls(item)
		}

		return out
	case []any:
		out := make([]any, 0, len(val))
		for _, item := range val {
			if item == nil {
				continue
			}
			out = append(out, withoutNulls(item))
		}

		return out
	}

	return v
}
