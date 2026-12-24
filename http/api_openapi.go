package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/swaggest/openapi-go"
	"github.com/swaggest/openapi-go/openapi3"
)

// BuildVersion is the build's version, reported in the schema's info.version.
// `main` sets it from its ldflags-injected Version at startup; a library user
// can leave it empty.
var BuildVersion = "0.0.0"

// apiError is the error body every JSON endpoint answers with.
type apiError struct {
	Error string `json:"error"`
}

// securitySchemeName / description constants for the two credentials the
// server accepts: the bearer form (the API key or the UI password) and the
// query password the browser sends.
const (
	secBearer     = "bearerAuth"
	secUIPassword = "uiPassword"
)

// BuildOpenAPI renders the table as an OpenAPI 3.0.3 document. The paths carry
// the UI path prefix, so a document served under `--ui-path /logdy` describes
// the URLs that instance actually answers.
func BuildOpenAPI(config *Config) (*openapi3.Spec, error) {
	r := openapi3.NewReflector()
	r.Spec.Info.
		WithTitle("Logdy").
		WithVersion(BuildVersion).
		WithDescription("The Logdy log buffer: the same API the browser UI reads — records, facets, histograms, signatures, the sources panel, the container picker and the buffer controls. The UI uses it, an agent uses it, a script uses it.\n\nAuthentication: the read endpoints take the API key (--api-key) or the UI password (--ui-pass) as `Authorization: Bearer <secret>`, or the UI password as `?password=` — what the browser sends. With no secret configured the API is served on a loopback bind only. The password-guarded endpoints (buffer, sources, docker, config save, export) take the UI password only. POST /api/log takes the API key.\n\nMCP: the same operations are exposed as tools over stdio (`logdy mcp`) and HTTP (`POST /mcp`); the tools' input schemas are derived from this document.")

	tag := func(name, description string) openapi3.Tag {
		return openapi3.Tag{Name: name, Description: &description}
	}
	r.Spec.WithTags(
		tag("read", "The read API: records, facets, histograms, signatures, the buffer's meta and the scan status."),
		tag("buffer", "The running buffer: its limits and the reset."),
		tag("sources", "The host's log sources (logdy service): detection, items, attach and detach."),
		tag("docker", "Container logs (logdy docker): the picker and its streams."),
		tag("ui", "What the browser UI calls beyond the read API: the layout, the export, the bootstrap."),
		tag("ingest", "Pushing records into the buffer."),
	)

	r.SpecEns().SetHTTPBearerTokenSecurity(secBearer, "", "The read API key (--api-key) or the UI password (--ui-pass), as Authorization: Bearer <secret>.")
	r.SpecEns().SetAPIKeySecurity(secUIPassword, "password", openapi.InQuery, "The UI password as a query parameter — what the browser UI sends. The same password also works as Authorization: Bearer <password>.")

	prefix := strings.TrimSuffix(config.HttpPathPrefix, "/")
	for _, op := range apiOperationTable {
		oc, err := r.NewOperationContext(op.Method, prefix+op.Path)
		if err != nil {
			return nil, fmt.Errorf("operation %s: %w", op.ID, err)
		}

		oc.SetID(op.ID)
		oc.SetSummary(op.Summary)
		if op.Description != "" {
			oc.SetDescription(op.Description)
		}
		if len(op.Tags) > 0 {
			oc.SetTags(op.Tags...)
		}

		switch op.Auth {
		case AuthRead:
			oc.AddSecurity(secBearer)
			oc.AddSecurity(secUIPassword)
		case AuthUIPassword:
			oc.AddSecurity(secUIPassword)
			oc.AddSecurity(secBearer)
		case AuthAPIKey:
			oc.AddSecurity(secBearer)
		}

		if op.Request != nil {
			req := op.Request
			if v := reflect.ValueOf(req); v.Kind() == reflect.Ptr && v.IsNil() {
				req = reflect.New(v.Type().Elem()).Interface()
			}
			oc.AddReqStructure(req)
		}

		status := op.Status
		if status == 0 {
			status = http.StatusOK
		}
		if op.Response != nil {
			cts := op.ContentTypes
			if len(cts) == 0 {
				cts = []string{"application/json"}
			}
			for _, ct := range cts {
				oc.AddRespStructure(op.Response, openapi.WithHTTPStatus(status), openapi.WithContentType(ct))
			}
		} else {
			oc.AddRespStructure(nil, openapi.WithHTTPStatus(status))
		}

		// The shared failure shapes, per credential.
		oc.AddRespStructure(apiError{}, openapi.WithHTTPStatus(http.StatusBadRequest))
		switch op.Auth {
		case AuthRead:
			oc.AddRespStructure(apiError{}, openapi.WithHTTPStatus(http.StatusUnauthorized))
			oc.AddRespStructure(apiError{}, openapi.WithHTTPStatus(http.StatusForbidden))
		case AuthUIPassword:
			oc.AddRespStructure(apiError{}, openapi.WithHTTPStatus(http.StatusForbidden))
		case AuthAPIKey:
			oc.AddRespStructure(apiError{}, openapi.WithHTTPStatus(http.StatusUnauthorized))
		}
		for _, status := range op.Errors {
			oc.AddRespStructure(apiError{}, openapi.WithHTTPStatus(status))
		}

		if err := r.AddOperation(oc); err != nil {
			return nil, fmt.Errorf("operation %s: %w", op.ID, err)
		}
	}

	return r.Spec, nil
}

// apiDocCache keeps the rendered document per UI path prefix: the table is
// static, the prefix is fixed for a process, and a request for the schema
// should not re-reflect every type.
var apiDocCache sync.Map // map[string][]byte

// OpenAPIDocument is the schema this process serves: the table rendered as
// OpenAPI 3.0.3 JSON. The binary serves it at /api/openapi.json — the schema is
// produced by the server, from the operations it actually handles.
func OpenAPIDocument(config *Config) ([]byte, error) {
	if cached, ok := apiDocCache.Load(config.HttpPathPrefix); ok {
		return cached.([]byte), nil
	}

	spec, err := BuildOpenAPI(config)
	if err != nil {
		return nil, err
	}

	doc, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return nil, err
	}

	apiDocCache.Store(config.HttpPathPrefix, doc)

	return doc, nil
}

// handleOpenAPI serves the schema: JSON by default, YAML with ?format=yaml.
func handleOpenAPI(config *Config) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			httpError("method not allowed", w, http.StatusMethodNotAllowed)
			return
		}

		spec, err := BuildOpenAPI(config)
		if err != nil {
			httpError(err.Error(), w, http.StatusInternalServerError)
			return
		}

		if strings.EqualFold(r.URL.Query().Get("format"), "yaml") {
			doc, err := spec.MarshalYAML()
			if err != nil {
				httpError(err.Error(), w, http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
			_, _ = w.Write(doc)
			return
		}

		if cached, ok := apiDocCache.Load(config.HttpPathPrefix); ok {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write(cached.([]byte))
			return
		}

		doc, err := json.MarshalIndent(spec, "", "  ")
		if err != nil {
			httpError(err.Error(), w, http.StatusInternalServerError)
			return
		}
		apiDocCache.Store(config.HttpPathPrefix, doc)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(doc)
	}
}

// openApiInfo keeps the time import meaningful for the doc comment above
// (the schema's info has no timestamp: two renders of the same process are the
// same document).
var _ = time.Time{}
