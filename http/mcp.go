package http

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"

	oa "github.com/swaggest/openapi-go/openapi3"
)

// The MCP surface is a projection of the OpenAPI document: one tool per
// operation the table marks as a tool, the tool's inputSchema built from the
// parameters and the request body of the operation. Both transports — the
// stdio server (`logdy mcp`) and POST /mcp on a running Logdy — use these
// definitions and this dispatcher.

const (
	mcpServerName      = "logdy"
	mcpProtocolVersion = "2025-06-18"
	// mcpMaxBody caps a tool result (the export of a big buffer is the case
	// that reaches it): an agent gets an error with the limit instead of a
	// context window full of CSV.
	mcpMaxBody = 8 << 20
)

// mcpKnownProtocols are the protocol revisions this server answers in; a
// client asking for one of them gets it back, anything else gets the latest.
var mcpKnownProtocols = map[string]bool{
	"2024-11-05": true,
	"2025-03-26": true,
	"2025-06-18": true,
}

// MCPToolDef is one MCP tool: the definition the client sees plus everything
// the dispatcher needs to turn arguments into a request.
type MCPToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations,omitempty"`

	// Operation is the API operation behind the tool. QueryArgs/BodyArgs say
	// where an argument goes — the operation's parameters, or the JSON body.
	Operation APIOperation `json:"-"`
	QueryArgs []string     `json:"-"`
	BodyArgs  []string     `json:"-"`
}

// MCPTools is the tool list both transports serve, in the table's order.
func MCPTools() []MCPToolDef {
	spec, err := BuildOpenAPI(&Config{HttpPathPrefix: "/", ServerIp: "127.0.0.1"})
	if err != nil {
		return nil
	}

	components := spec.ComponentsEns().Schemas.MapOfSchemaOrRefValues
	tools := make([]MCPToolDef, 0, len(apiOperationTable))

	for _, op := range apiOperationTable {
		if op.Tool == nil {
			continue
		}

		item, ok := spec.Paths.MapOfPathItemValues[op.Path]
		if !ok {
			continue
		}
		docOp, ok := item.MapOfOperationValues[strings.ToLower(op.Method)]
		if !ok {
			continue
		}

		tool := MCPToolDef{
			Name:        op.Tool.Name,
			Description: strings.TrimSpace(op.Summary + "\n\n" + op.Description),
			Operation:   op,
		}

		props := map[string]any{}
		required := []string{}

		for _, paramOrRef := range docOp.Parameters {
			param := paramOrRef.Parameter
			if param == nil {
				continue
			}
			in := strings.ToLower(string(param.In))
			if in != "query" && in != "header" {
				continue
			}
			schema := resolveMCPRef(components, schemaJSON(param.Schema), 0)
			if param.Description != nil {
				schema["description"] = *param.Description
			}
			props[param.Name] = schema
			tool.QueryArgs = append(tool.QueryArgs, param.Name)
			if param.Required != nil && *param.Required {
				required = append(required, param.Name)
			}
		}

		if docOp.RequestBody != nil && docOp.RequestBody.RequestBody != nil {
			if mt, ok := docOp.RequestBody.RequestBody.Content["application/json"]; ok && mt.Schema != nil {
				body := resolveMCPRef(components, schemaJSON(mt.Schema), 0)
				for name, prop := range schemaProps(body) {
					props[name] = prop
					tool.BodyArgs = append(tool.BodyArgs, name)
				}
				required = append(required, schemaRequired(body)...)
			}
		}

		sort.Strings(tool.QueryArgs)
		sort.Strings(tool.BodyArgs)

		input := map[string]any{
			"type":                 "object",
			"properties":           props,
			"additionalProperties": false,
		}
		if len(required) > 0 {
			sort.Strings(required)
			input["required"] = required
		}
		tool.InputSchema = input

		annotations := map[string]any{
			"readOnlyHint":    op.Tool.ReadOnly,
			"destructiveHint": op.Tool.Destructive,
			"idempotentHint":  op.Tool.Idempotent,
		}
		tool.Annotations = annotations

		tools = append(tools, tool)
	}

	return tools
}

// schemaJSON renders an OpenAPI schema reference as a plain JSON value: the
// schema itself, or {"$ref": "#/components/schemas/Name"} for a named one.
func schemaJSON(s *oa.SchemaOrRef) map[string]any {
	if s == nil {
		return map[string]any{}
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{}
	}

	return out
}

// schemaProps lists a schema's properties as JSON values.
func schemaProps(schema map[string]any) map[string]any {
	props := map[string]any{}
	if raw, ok := schema["properties"].(map[string]any); ok {
		for name, prop := range raw {
			if m, ok := prop.(map[string]any); ok {
				props[name] = m
			}
		}
	}

	return props
}

// schemaRequired lists a schema's required property names.
func schemaRequired(schema map[string]any) []string {
	out := []string{}
	if list, ok := schema["required"].([]any); ok {
		for _, item := range list {
			if name, ok := item.(string); ok {
				out = append(out, name)
			}
		}
	}

	return out
}

// resolveMCPRef inlines #/components/schemas references: a tool's input schema
// has to stand on its own — the model never sees the document's components.
func resolveMCPRef(components map[string]oa.SchemaOrRef, value map[string]any, depth int) map[string]any {
	if depth > 8 || value == nil {
		return value
	}
	if ref, ok := value["$ref"].(string); ok {
		name := strings.TrimPrefix(ref, "#/components/schemas/")
		if target, ok := components[name]; ok {
			return resolveMCPRef(components, schemaJSON(&target), depth+1)
		}

		return value
	}

	out := make(map[string]any, len(value))
	for key, item := range value {
		switch val := item.(type) {
		case map[string]any:
			out[key] = resolveMCPRef(components, val, depth+1)
		case []any:
			resolved := make([]any, 0, len(val))
			for _, sub := range val {
				if m, ok := sub.(map[string]any); ok {
					resolved = append(resolved, resolveMCPRef(components, m, depth+1))
				} else {
					resolved = append(resolved, sub)
				}
			}
			out[key] = resolved
		default:
			out[key] = item
		}
	}

	return out
}

func mcpBuildRequest(tool MCPToolDef, args map[string]any) (url.Values, []byte, error) {
	query := url.Values{}
	body := map[string]any{}

	querySet := map[string]bool{}
	for _, name := range tool.QueryArgs {
		querySet[name] = true
	}
	bodySet := map[string]bool{}
	for _, name := range tool.BodyArgs {
		bodySet[name] = true
	}

	names := make([]string, 0, len(args))
	for name := range args {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		value := args[name]
		switch {
		case bodySet[name]:
			body[name] = value
		case querySet[name]:
			for _, item := range mcpQueryValues(value) {
				query.Add(name, item)
			}
		default:
			return nil, nil, fmt.Errorf("unknown argument %q for tool %q", name, tool.Name)
		}
	}

	if len(body) == 0 {
		return query, nil, nil
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, nil, err
	}

	return query, raw, nil
}

// mcpQueryValues renders one argument as query parameter values: an array
// repeats the parameter (the collectionFormat: multi parameters).
func mcpQueryValues(v any) []string {
	switch val := v.(type) {
	case nil:
		return nil
	case string:
		return []string{val}
	case bool:
		if val {
			return []string{"true"}
		}
		return []string{"false"}
	case float64:
		if val == float64(int64(val)) {
			return []string{fmt.Sprintf("%d", int64(val))}
		}
		return []string{fmt.Sprintf("%v", val)}
	case []any:
		out := []string{}
		for _, item := range val {
			out = append(out, mcpQueryValues(item)...)
		}
		return out
	default:
		return []string{fmt.Sprintf("%v", val)}
	}
}

// MCPCallFunc executes one operation: the query and body already built from
// the tool arguments, the operation's method and path. It returns the status
// and the raw response.
type MCPCallFunc func(op APIOperation, query url.Values, body []byte) (int, []byte)

// MCPDispatch is the in-process call the HTTP transport uses: the same
// handler the router registered, run on a captured ResponseWriter.
func MCPDispatch(config *Config, clients *ClientsStruct, creds MCPCredentials) MCPCallFunc {
	return func(op APIOperation, query url.Values, body []byte) (int, []byte) {
		target := strings.TrimSuffix(config.HttpPathPrefix, "/") + op.Path
		if len(query) > 0 {
			target += "?" + query.Encode()
		}

		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(body)
		}
		req, err := http.NewRequest(op.Method, target, reader)
		if err != nil {
			return http.StatusInternalServerError, []byte(`{"error":"` + err.Error() + `"}`)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		creds.apply(req)

		capture := &mcpCapture{header: http.Header{}}
		apiHandler(op, config, clients)(capture, req)
		status := capture.status
		if status == 0 {
			status = http.StatusOK
		}

		return status, capture.body.Bytes()
	}
}

// MCPCredentials is what the MCP transport authenticates with: the bearer
// (the API key or the UI password) and/or the UI password as a query value.
type MCPCredentials struct {
	Bearer   string
	Password string
}

// apply copies the credentials onto a request.
func (c MCPCredentials) apply(req *http.Request) {
	if c.Bearer != "" {
		req.Header.Set(API_KEY_HEADER_NAME, "Bearer "+c.Bearer)
	}
	if c.Password != "" {
		q := req.URL.Query()
		q.Set("password", c.Password)
		req.URL.RawQuery = q.Encode()
	}
}

// mcpCapture is a ResponseWriter the in-process dispatch records into.
type mcpCapture struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (c *mcpCapture) Header() http.Header         { return c.header }
func (c *mcpCapture) WriteHeader(status int)      { c.status = status }
func (c *mcpCapture) Write(p []byte) (int, error) { return c.body.Write(p) }

// --- JSON-RPC ---------------------------------------------------------------

type mcpRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpRPCError    `json:"error,omitempty"`
}

// MCPHandleMessage answers one JSON-RPC message (or a batch of them) against
// the tool list and the call function. A notification (no id) yields nil.
func MCPHandleMessage(raw []byte, tools []MCPToolDef, call MCPCallFunc) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}

	if trimmed[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			return mcpMarshal(mcpRPCResponse{JSONRPC: "2.0", Error: &mcpRPCError{Code: -32700, Message: "parse error"}})
		}
		answers := make([]json.RawMessage, 0, len(batch))
		for _, item := range batch {
			if answer := MCPHandleMessage(item, tools, call); answer != nil {
				answers = append(answers, answer)
			}
		}
		if len(answers) == 0 {
			return nil
		}
		out := make([]json.RawMessage, 0, len(answers))
		out = append(out, answers...)
		encoded, _ := json.Marshal(out)

		return encoded
	}

	var req mcpRPCRequest
	if err := json.Unmarshal(trimmed, &req); err != nil {
		return mcpMarshal(mcpRPCResponse{JSONRPC: "2.0", Error: &mcpRPCError{Code: -32700, Message: "parse error"}})
	}

	isNotification := len(req.ID) == 0

	respond := func(result any, rpcErr *mcpRPCError) []byte {
		if isNotification {
			return nil
		}
		return mcpMarshal(mcpRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: result, Error: rpcErr})
	}

	switch req.Method {
	case "initialize":
		params := struct {
			ProtocolVersion string `json:"protocolVersion"`
		}{}
		_ = json.Unmarshal(req.Params, &params)

		version := mcpProtocolVersion
		if mcpKnownProtocols[params.ProtocolVersion] {
			version = params.ProtocolVersion
		}

		return respond(map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": mcpServerName, "version": BuildVersion},
			"instructions": "Logdy holds a buffer of log records on this host and serves it over an HTTP API (GET /api/openapi.json is the schema these tools mirror). " +
				"Start with meta (what the buffer holds, the limits, the columns), then records (Breser query, facets, a time window) or signatures (what is failing and how often). " +
				"names with sources_/docker_ manage what is read; buffer_/config_ change the running process.",
		}, nil)
	case "notifications/initialized", "notifications/cancelled":
		return nil
	case "ping":
		return respond(map[string]any{}, nil)
	case "tools/list":
		return respond(map[string]any{"tools": tools}, nil)
	case "tools/call":
		params := struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}{}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return respond(nil, &mcpRPCError{Code: -32602, Message: "invalid params: " + err.Error()})
		}

		var tool *MCPToolDef
		for i := range tools {
			if tools[i].Name == params.Name {
				tool = &tools[i]
				break
			}
		}
		if tool == nil {
			return respond(nil, &mcpRPCError{Code: -32602, Message: "unknown tool: " + params.Name})
		}

		query, body, err := mcpBuildRequest(*tool, params.Arguments)
		if err != nil {
			return respond(map[string]any{
				"content": []map[string]any{{"type": "text", "text": err.Error()}},
				"isError": true,
			}, nil)
		}

		status, out := call(tool.Operation, query, body)
		text := string(out)
		if len(text) > mcpMaxBody {
			text = text[:mcpMaxBody] + "\n… truncated"
		}
		if status >= 400 {
			message := text
			if message == "" {
				message = fmt.Sprintf("request failed with status %d", status)
			}
			return respond(map[string]any{
				"content": []map[string]any{{"type": "text", "text": message}},
				"isError": true,
			}, nil)
		}

		return respond(map[string]any{
			"content": []map[string]any{{"type": "text", "text": text}},
		}, nil)
	default:
		return respond(nil, &mcpRPCError{Code: -32601, Message: "method not found: " + req.Method})
	}
}

func mcpMarshal(v any) []byte {
	out, err := json.Marshal(v)
	if err != nil {
		return []byte(`{"jsonrpc":"2.0","error":{"code":-32603,"message":"internal error"}}`)
	}

	return out
}

// handleMCP is POST /mcp: the streamable HTTP transport, stateless, JSON
// responses. The credentials of the request are the credentials the tools
// run with, so the per-operation auth is the same as over plain HTTP.
func handleMCP(config *Config, clients *ClientsStruct) func(http.ResponseWriter, *http.Request) {
	tools := MCPTools()

	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpError("method not allowed", w, http.StatusMethodNotAllowed)
			return
		}

		// The endpoint takes the same credentials as the read API: the API
		// key or the UI password. With no secret configured it is loopback
		// only, like every read.
		creds := MCPCredentials{
			Bearer:   bearerToken(r),
			Password: r.URL.Query().Get("password"),
		}
		if config.UiPass != "" || config.ApiKey != "" {
			authorized := (config.UiPass != "" && (secretEqual(creds.Password, config.UiPass) || secretEqual(creds.Bearer, config.UiPass))) ||
				(config.ApiKey != "" && secretEqual(creds.Bearer, config.ApiKey))
			if !authorized {
				httpError("The MCP endpoint requires the UI password (or --api-key)", w, http.StatusForbidden)
				return
			}
		} else if !isLoopbackBind(config.ServerIp) {
			httpError("The MCP endpoint requires --api-key unless Logdy is bound to loopback (--ui-ip 127.0.0.1)", w, http.StatusForbidden)
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, mcpMaxBody)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			httpError("reading the request: "+err.Error(), w, http.StatusBadRequest)
			return
		}

		answer := MCPHandleMessage(raw, tools, MCPDispatch(config, clients, creds))
		if answer == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(answer)
	}
}

// bearerToken reads the Authorization: Bearer value.
func bearerToken(r *http.Request) string {
	token, _ := strings.CutPrefix(r.Header.Get(API_KEY_HEADER_NAME), "Bearer ")

	return token
}
