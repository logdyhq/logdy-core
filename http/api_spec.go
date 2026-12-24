package http

import (
	"net/http"

	"github.com/logdyhq/logdy-core/columns"
	"github.com/logdyhq/logdy-core/docker"
	"github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/sources"
)

// APIAuth names the credential an operation is guarded by. The schema
// documents it; the registration wraps the handler with the matching check.
type APIAuth string

const (
	// AuthRead is the read-API middleware: the API key, the UI password, or
	// (with no secret configured at all) a loopback bind.
	AuthRead APIAuth = "read"
	// AuthUIPassword is the UI password alone.
	AuthUIPassword APIAuth = "ui-password"
	// AuthAPIKey is the ingest key (POST /api/log).
	AuthAPIKey APIAuth = "api-key"
	// AuthNone answers without credentials (the schema itself, the password
	// check, and status — which hides the layout until the password arrives).
	AuthNone APIAuth = "none"
)

// MCPTool describes the operation as an MCP tool: the name the agent sees and
// the hints a client uses to decide whether to ask before calling it.
type MCPTool struct {
	Name        string
	ReadOnly    bool
	Destructive bool
	Idempotent  bool
}

// APIOperation is one HTTP operation of the server. The table below is the
// single source the router, the OpenAPI document and the MCP tools are built
// from — an operation exists in all three or in none.
type APIOperation struct {
	// ID is the operationId in the schema and the MCP tool name (when Tool is
	// set): snake_case, stable.
	ID          string
	Method      string
	Path        string // relative to the UI path prefix, leading slash
	Summary     string
	Description string
	Tags        []string
	Auth        APIAuth
	// Request is a pointer to a struct: its query/header/json tags are the
	// operation's parameters and body (nil: none).
	Request any
	// Response is a value of the success response type (nil: no body).
	Response any
	// ContentTypes overrides application/json (the export has two).
	ContentTypes []string
	// Status is the success status; 0 means 200.
	Status int
	// Errors lists the extra failure statuses the operation documents (400
	// and the credential failures are added from Auth).
	Errors []int
	// Tool marks the operation as an MCP tool.
	Tool *MCPTool
	// Handler builds the handler for a running configuration.
	Handler func(config *Config, clients *ClientsStruct) http.HandlerFunc
}

// API path constants used by the table and the UI.
const (
	apiPathOpenAPI = "api/openapi.json"
)

// --- request structs ---------------------------------------------------------
//
// One struct per operation: the field tags are what OpenAPI reflects and what
// the MCP tool's inputSchema is derived from, so the parameter names here are
// the parameter names the handlers read.

type recordsQuery struct {
	Limit     int      `query:"limit" description:"Records to return (default 50, max 500)"`
	Bytes     int      `query:"bytes" description:"Payload budget in bytes (default 262144, max 1048576)"`
	Scan      string   `query:"scan" description:"Records to examine: a positive cap or 'all' (the whole window; progress in scan_status). Default 20000. With a facet selection scan=all stops at the page — add facets=1 to count the whole window"`
	Q         string   `query:"q" description:"A Breser query over {data, raw, ts, origin}, at most 4 KiB"`
	From      int64    `query:"from" description:"Window start in unix milliseconds (bounds the scan)"`
	To        int64    `query:"to" description:"Window end in unix milliseconds (bounds the scan)"`
	Facet     []string `query:"facet" collectionFormat:"multi" description:"A facet selection Name:value (repeatable; one name's values are OR, different names AND, matched against the facet index, never the body)"`
	Facets    string   `query:"facets" description:"1 adds the facet counts over the examined window"`
	Columns   string   `query:"columns" description:"0 skips the layout column rendering"`
	Order     string   `query:"order" enum:"asc,desc" description:"Sort order (default asc)"`
	AfterSeq  uint64   `query:"after_seq" description:"Continue after this seq"`
	BeforeSeq uint64   `query:"before_seq" description:"Page backwards: the newest matches below this seq"`
	Cursor    string   `query:"cursor" description:"Continue after a seq bound to the process generation (a cursor from another process answers 409)"`
	AroundSeq uint64   `query:"around_seq" description:"Center the page on this seq (with before/after)"`
	Before    int      `query:"before" description:"Records before around_seq (default 5, max 500)"`
	After     int      `query:"after" description:"Records after around_seq (default 5, max 500)"`
}

type facetsQuery struct {
	Q     string   `query:"q" description:"A Breser query over {data, raw, ts, origin}"`
	Facet []string `query:"facet" collectionFormat:"multi" description:"A facet selection Name:value (repeatable)"`
	From  int64    `query:"from" description:"Window start in unix milliseconds"`
	To    int64    `query:"to" description:"Window end in unix milliseconds"`
	Scan  string   `query:"scan" description:"Records to examine: a positive cap, or 0/absent for the whole window ('all' is refused)"`
}

type histogramQuery struct {
	Q       string   `query:"q" description:"A Breser query over {data, raw, ts, origin}"`
	Facet   []string `query:"facet" collectionFormat:"multi" description:"A facet selection Name:value (repeatable)"`
	From    int64    `query:"from" description:"Window start in unix milliseconds"`
	To      int64    `query:"to" description:"Window end in unix milliseconds"`
	Buckets int      `query:"buckets" description:"Buckets over the time axis (default 100, max 500)"`
	Group   string   `query:"group" description:"Split every bucket by this facet, or by 'origins'"`
	Scan    string   `query:"scan" description:"Records to examine: a positive cap, or 0/absent for the whole window"`
}

type signaturesQuery struct {
	Q        string   `query:"q" description:"Only group records matching this Breser query"`
	Facet    []string `query:"facet" collectionFormat:"multi" description:"A facet selection Name:value (repeatable)"`
	From     int64    `query:"from" description:"Window start in unix milliseconds"`
	To       int64    `query:"to" description:"Window end in unix milliseconds"`
	Scan     int      `query:"scan" description:"Records to examine (default 20000)"`
	Limit    int      `query:"limit" description:"Signatures to return (default 20, max 100)"`
	Context  int      `query:"context" description:"Neighbour records to attach to each sample (default 0, max 5)"`
	Position int      `query:"position" description:"Zero-based offset into the signature list (paging)"`
}

type uiLinkQuery struct {
	Q      string `query:"q" description:"A Breser query to prefill the search bar with"`
	From   int64  `query:"from" description:"Window start in unix milliseconds"`
	To     int64  `query:"to" description:"Window end in unix milliseconds"`
	Record uint64 `query:"record" description:"The seq of a record to open in the drawer: its time becomes the window (±5 s) unless from/to are given"`
}

type uiLinkResponse struct {
	URL string `json:"url" description:"The link to send: it opens the UI on that query, window and record"`
}

type bufferLimitsBody struct {
	Records int64 `json:"records" description:"Record limit (0 keeps the current value)"`
	Bytes   int64 `json:"bytes" description:"Byte limit (0 keeps the current value; clamped to the allowed range)"`
}

type bufferLimitsResponse struct {
	RecordsLimit int   `json:"records_limit"`
	BytesLimit   int64 `json:"bytes_limit"`
}

type bufferResetResponse struct {
	Reset bool `json:"reset"`
}

type sourcesFieldsQuery struct {
	Source string `query:"source" description:"The source name from sources_list" required:"true"`
	Item   string `query:"item" description:"Restrict the inventory to one item id (a file path or a unit)"`
}

type sourcesSampleQuery struct {
	Source string   `query:"source" description:"The source name from sources_list" required:"true"`
	Item   []string `query:"item" collectionFormat:"multi" description:"The item ids to sample (repeatable)" required:"true"`
	Lines  int      `query:"lines" description:"Lines to sample per item (default 100, max 200)"`
}

type sourcesAttachResponse struct {
	Results     []attachOutcome          `json:"results"`
	Attachments []sources.AttachmentInfo `json:"attachments"`
}

type sourcesDetachResponse struct {
	Detached    bool                     `json:"detached"`
	Removed     int                      `json:"removed"`
	Attachments []sources.AttachmentInfo `json:"attachments"`
}

type sourcesSampleResponse struct {
	Source  string         `json:"source"`
	Samples []sampleResult `json:"samples"`
}

type dockerContainersQuery struct {
	All string `query:"all" description:"1 lists stopped containers too"`
}

type dockerDetachResponse struct {
	Detached bool `json:"detached"`
}

type configSaveBody struct {
	Layout string `json:"layout" description:"The layout document (columns, middlewares, parser) as a JSON string"`
}

type configSaveResponse struct {
	Location string `json:"location"`
}

type exportQuery struct {
	Format string `query:"format" enum:"jsonl,csv" description:"jsonl (default) or csv"`
	Limit  int    `query:"limit" description:"Records to export (default 100, max 10000)"`
}

type ingestBody struct {
	Logs   []LogItemRequest `json:"logs" description:"One or more entries; each has a ts and a log"`
	Source string           `json:"source" description:"A label for the records' origin"`
}

type clientStatusQuery struct {
	Status     string `query:"status" enum:"following,stopped" description:"Pause or resume this client's stream" required:"true"`
	FromCursor string `query:"from_cursor" description:"Resume from the client's cursor"`
	ClientID   string `header:"logdy-client-id" description:"The client id from the websocket's clientJoined message" required:"true"`
}

type clientLoadQuery struct {
	Start    int    `query:"start" description:"First index to load" required:"true"`
	Count    int    `query:"count" description:"How many records" required:"true"`
	ClientID string `header:"logdy-client-id" description:"The client id from the websocket's clientJoined message" required:"true"`
}

type clientPeekBody struct {
	Idxs     []int  `json:"idxs" description:"Indices into the client's buffer"`
	ClientID string `header:"logdy-client-id" description:"The client id from the websocket's clientJoined message" required:"true"`
}

type checkPassQuery struct {
	Password string `query:"password" description:"The password to check" required:"true"`
}

// APIOperations is the table: every HTTP operation of the server, in the order
// the schema lists them. The router registers exactly this list (plus the
// websocket and the static files), the OpenAPI document is rendered from it,
// and the MCP tools are a projection of the document.
func APIOperations() []APIOperation {
	ops := make([]APIOperation, 0, len(apiOperationTable))
	for _, op := range apiOperationTable {
		ops = append(ops, op)
	}

	return ops
}

var apiOperationTable = []APIOperation{
	{
		ID: "meta", Method: http.MethodGet, Path: "/" + READ_API_META, Tags: []string{"read"},
		Summary:     "What the buffer holds right now",
		Description: "The generations, the retained seq window, the record count against its limits, dropped totals, the compiled layout columns and the memory footprint. Start here: the limits and the columns tell you what the other reads can answer.",
		Auth:        AuthRead,
		Response:    metaResponse{},
		Tool:        &MCPTool{Name: "meta", ReadOnly: true, Idempotent: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleV1Meta(config, clients, columnsLoaderFor(config, clients))
		},
	},
	{
		ID: "records", Method: http.MethodGet, Path: "/" + READ_API_RECORDS, Tags: []string{"read"},
		Summary:     "Search the buffered records",
		Description: "A bounded page of records, filtered by a Breser query, facet selections and a time window. Paging is by seq (after_seq / before_seq / cursor) or by ts range. Facet-only pages do not materialise bodies; a query walks and filters. The response's facets describe the examined window, not the page.",
		Auth:        AuthRead,
		Errors:      []int{http.StatusConflict},
		Request:     (*recordsQuery)(nil),
		Response:    recordsResponse{},
		Tool:        &MCPTool{Name: "records", ReadOnly: true, Idempotent: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleV1Records(config, clients, columnsLoaderFor(config, clients))
		},
	},
	{
		ID: "ui_link", Method: http.MethodGet, Path: "/api/v1/ui-link", Tags: []string{"read"},
		Summary:     "A link to the UI showing this query, window and record",
		Description: "Builds the URL a person opens to see exactly what the agent saw: the search query, the time window and, with record=<seq>, that record's drawer. The base is this server's Host (the UI is served from the same origin), the parameters are the ones the UI reads on load: q, from/to (unix ms) and record (a seq). The link does not change anything; nothing is written.",
		Auth:        AuthRead,
		Request:     (*uiLinkQuery)(nil),
		Response:    uiLinkResponse{},
		Tool:        &MCPTool{Name: "ui_link", ReadOnly: true, Idempotent: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleV1UILink(config, clients)
		},
	},
	{
		ID: "facets", Method: http.MethodGet, Path: "/" + READ_API_FACETS, Tags: []string{"read"},
		Summary:     "Count the values of every faceted column",
		Description: "Counts over the whole buffer for the same q / from / to — never a page. Facet selection is self-excluding per group. Counts are incremental: a repeat counts only newly arrived records and the answer is the absolute count.",
		Auth:        AuthRead,
		Errors:      []int{http.StatusConflict},
		Request:     (*facetsQuery)(nil),
		Response:    facetsResponse{},
		Tool:        &MCPTool{Name: "facets", ReadOnly: true, Idempotent: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleV1Facets(config, clients)
		},
	},
	{
		ID: "histogram", Method: http.MethodGet, Path: "/" + READ_API_HISTOGRAM, Tags: []string{"read"},
		Summary:     "Buckets of matching records over time",
		Description: "The chart's data: one count per time bucket, optionally split by a facet (group) or by origins. The facet selection narrows the remembered matches rather than starting a new question.",
		Auth:        AuthRead,
		Errors:      []int{http.StatusConflict},
		Request:     (*histogramQuery)(nil),
		Response:    HistogramResult{},
		Tool:        &MCPTool{Name: "histogram", ReadOnly: true, Idempotent: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleV1Histogram(clients)
		},
	},
	{
		ID: "signatures", Method: http.MethodGet, Path: "/" + READ_API_SIGNATURES, Tags: []string{"read"},
		Summary:     "Group matching records by their message shape",
		Description: "Fingerprints of the matching records' message patterns: same message, different ids, numbers, addresses and paths, with counts and samples. Answers 'what is failing, and how often' without reading thousands of lines.",
		Auth:        AuthRead,
		Errors:      []int{http.StatusConflict},
		Request:     (*signaturesQuery)(nil),
		Response:    signaturesResponse{},
		Tool:        &MCPTool{Name: "signatures", ReadOnly: true, Idempotent: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleV1Signatures(config, clients)
		},
	},
	{
		ID: "scan_status", Method: http.MethodGet, Path: "/api/v1/scan-status", Tags: []string{"read"},
		Summary:     "Progress of the heavy reads",
		Description: "A map keyed by operation (records, facets, histogram) with running, scanned, total and elapsed_ms; when a service is attached it also reports the source loading under sources. Poll it while a scan=all query runs.",
		Auth:        AuthRead,
		Response:    map[string]ScanStatus{},
		Tool:        &MCPTool{Name: "scan_status", ReadOnly: true, Idempotent: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleV1ScanStatus(clients, config.Sources)
		},
	},
	{
		ID: "buffer_limits", Method: http.MethodPost, Path: "/api/v1/buffer", Tags: []string{"buffer"},
		Summary:     "Change the running buffer limits",
		Description: "Sets how many records and how many bytes the buffer may hold while the process runs (0 keeps the current value). The UI's buffer budget in the Sources panel is this call.",
		Auth:        AuthUIPassword,
		Request:     (*bufferLimitsBody)(nil),
		Response:    bufferLimitsResponse{},
		Tool:        &MCPTool{Name: "buffer_limits", Idempotent: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleV1Buffer(clients, config.UiPass)
		},
	},
	{
		ID: "buffer_reset", Method: http.MethodPost, Path: "/api/v1/buffer/reset", Tags: []string{"buffer"},
		Summary:     "Empty the buffer and detach every source",
		Description: "The UI's Reset buffer: everything attached is detached and the buffer is cleared. Destructive — the records are gone.",
		Auth:        AuthUIPassword,
		Response:    bufferResetResponse{},
		Tool:        &MCPTool{Name: "buffer_reset", Destructive: true, Idempotent: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleV1BufferReset(config, clients)
		},
	},
	{
		ID: "sources_list", Method: http.MethodGet, Path: "/" + SOURCES_API_LIST, Tags: []string{"sources"},
		Summary:     "What log sources this host has, and what is attached",
		Description: "The detection report (matched, readable, the concrete items with their sizes and dates) and the current attachments. Needs `logdy service`; other modes answer 503 with an explanation.",
		Auth:        AuthUIPassword,
		Errors:      []int{http.StatusServiceUnavailable},
		Response:    sourcesResponse{},
		Tool:        &MCPTool{Name: "sources_list", ReadOnly: true, Idempotent: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleSourcesList(config.Sources, config.UiPass)
		},
	},
	{
		ID: "sources_attach", Method: http.MethodPost, Path: "/" + SOURCES_API_ATTACH, Tags: []string{"sources"},
		Summary:     "Attach sources (or specific items) and start reading them",
		Description: "items restricts a source to the items its detection lists (an arbitrary path is refused). follow=false loads a snapshot; reset=true detaches everything and clears the buffer first. Per-source failures are reported in results[], never as a failed request.",
		Auth:        AuthUIPassword,
		Errors:      []int{http.StatusServiceUnavailable},
		Request:     (*sourcesAttachRequest)(nil),
		Response:    sourcesAttachResponse{},
		Tool:        &MCPTool{Name: "sources_attach"},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleSourcesAttach(config.Sources, config.UiPass)
		},
	},
	{
		ID: "sources_detach", Method: http.MethodPost, Path: "/" + SOURCES_API_DETACH, Tags: []string{"sources"},
		Summary:     "Stop reading a source",
		Description: "Detaching removes that source's records from the buffer (stopping a source means its records are gone).",
		Auth:        AuthUIPassword,
		Errors:      []int{http.StatusServiceUnavailable},
		Request:     (*sourcesDetachRequest)(nil),
		Response:    sourcesDetachResponse{},
		Tool:        &MCPTool{Name: "sources_detach", Destructive: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleSourcesDetach(config.Sources, config.UiPass)
		},
	},
	{
		ID: "sources_fields", Method: http.MethodGet, Path: "/" + SOURCES_API_FIELDS, Tags: []string{"sources"},
		Summary:     "The field inventory of a source (or one item)",
		Description: "Every field the parser has seen: presence, kind and samples — the columns wizard's raw material.",
		Auth:        AuthUIPassword,
		Errors:      []int{http.StatusServiceUnavailable},
		Request:     (*sourcesFieldsQuery)(nil),
		Response:    sources.FieldStats{},
		Tool:        &MCPTool{Name: "sources_fields", ReadOnly: true, Idempotent: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleSourcesFields(config.Sources, config.UiPass)
		},
	},
	{
		ID: "sources_sample", Method: http.MethodGet, Path: "/api/sources/sample", Tags: []string{"sources"},
		Summary:     "Sample lines and fields from the picked items",
		Description: "Random lines from across the given items plus the field paths a column can be built from; one result per item. A file that cannot be read answers with an error for that item while the rest still describe their schema.",
		Auth:        AuthUIPassword,
		Errors:      []int{http.StatusServiceUnavailable},
		Request:     (*sourcesSampleQuery)(nil),
		Response:    sourcesSampleResponse{},
		Tool:        &MCPTool{Name: "sources_sample", ReadOnly: true, Idempotent: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleSourcesSample(config.Sources, config.UiPass)
		},
	},
	{
		ID: "docker_containers", Method: http.MethodGet, Path: "/" + DOCKER_API_CONTAINERS, Tags: []string{"docker"},
		Summary:     "What containers the daemon has and what is streaming",
		Description: "Needs `logdy docker`; other modes answer 503 with an explanation.",
		Auth:        AuthUIPassword,
		Errors:      []int{http.StatusServiceUnavailable},
		Request:     (*dockerContainersQuery)(nil),
		Response:    dockerContainersResponse{},
		Tool:        &MCPTool{Name: "docker_containers", ReadOnly: true, Idempotent: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleDockerContainers(config.Docker, config.UiPass)
		},
	},
	{
		ID: "docker_attach", Method: http.MethodPost, Path: "/" + DOCKER_API_ATTACH, Tags: []string{"docker"},
		Summary:     "Start one log stream per container",
		Description: "Omitted fields keep the defaults; tail is how much history to load (0 = new lines only), follow=false loads a snapshot, since accepts what docker logs accepts (30m, 7d, RFC 3339).",
		Auth:        AuthUIPassword,
		Errors:      []int{http.StatusServiceUnavailable},
		Request:     (*dockerAttachRequest)(nil),
		Response:    docker.AttachResult{},
		Tool:        &MCPTool{Name: "docker_attach"},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleDockerAttach(config.Docker, config.UiPass)
		},
	},
	{
		ID: "docker_detach", Method: http.MethodPost, Path: "/" + DOCKER_API_DETACH, Tags: []string{"docker"},
		Summary:     "Stop streaming a container",
		Description: "The lines already loaded stay in the buffer — detaching is not destructive.",
		Auth:        AuthUIPassword,
		Errors:      []int{http.StatusServiceUnavailable},
		Request:     (*dockerDetachRequest)(nil),
		Response:    dockerDetachResponse{},
		Tool:        &MCPTool{Name: "docker_detach", Idempotent: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleDockerDetach(config.Docker, config.UiPass)
		},
	},
	{
		ID: "config_save", Method: http.MethodPost, Path: "/api/config/save", Tags: []string{"ui"},
		Summary:     "Save the layout (columns, middlewares, parser)",
		Description: "Writes logdy.config.json next to the process: the layout carries the column TypeScript handlers that run on every record, so this is a privileged write — the UI password and a same-origin request are required. The layout becomes live immediately.",
		Auth:        AuthUIPassword,
		Request:     (*configSaveBody)(nil),
		Response:    configSaveResponse{},
		Tool:        &MCPTool{Name: "config_save", Destructive: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleClientSettingsSave(config.UiPass)
		},
	},
	{
		ID: "log_download", Method: http.MethodGet, Path: "/api/log/download", Tags: []string{"ui"},
		Summary:      "Export the buffered records",
		Description:  "The newest records as a downloadable file: jsonl (application/x-ndjson) or csv.",
		Auth:         AuthUIPassword,
		Request:      (*exportQuery)(nil),
		Response:     "",
		ContentTypes: []string{"text/csv", "application/x-ndjson"},
		Tool:         &MCPTool{Name: "log_download", ReadOnly: true, Idempotent: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleLogDownload(clients, config.UiPass)
		},
	},
	{
		ID: "log_ingest", Method: http.MethodPost, Path: "/api/log", Tags: []string{"ingest"},
		Summary:     "Push log records into the buffer",
		Description: "The ingest endpoint: one or more entries, each with a timestamp and a log (string or JSON). Needs --api-key (Authorization: Bearer <key>).",
		Auth:        AuthAPIKey,
		Request:     (*ingestBody)(nil),
		Status:      http.StatusAccepted,
		Tool:        &MCPTool{Name: "log_ingest"},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return apiKeyMiddleware(config.ApiKey, handleLog(Ch))
		},
	},
	{
		ID: "status", Method: http.MethodGet, Path: "/api/status", Tags: []string{"ui"},
		Summary:     "The UI's bootstrap information",
		Description: "Auth required, the layout document (only for an authenticated caller), the API prefix, the UI title, whether docker is enabled and the newest release. The layout is the same document config_save writes.",
		Auth:        AuthNone,
		Response:    models.InitMessage{},
		Tool:        &MCPTool{Name: "status", ReadOnly: true, Idempotent: true},
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleStatus(config, clients)
		},
	},
	{
		ID: "check_pass", Method: http.MethodGet, Path: "/api/check-pass", Tags: []string{"ui"},
		Summary:     "Check the UI password",
		Description: "200 when the password matches (or no password is configured), 403 otherwise.",
		Auth:        AuthNone,
		Request:     (*checkPassQuery)(nil),
		Tool:        nil,
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleCheckPass(config.UiPass)
		},
	},
	{
		ID: "client_status", Method: http.MethodGet, Path: "/api/client/set-status", Tags: []string{"ui"},
		Summary:     "Pause or resume a websocket client's stream",
		Description: "The UI's own client plumbing: a websocket client id and a status. Pause/follow over the read API is a records read, not this.",
		Auth:        AuthNone,
		Request:     (*clientStatusQuery)(nil),
		Tool:        nil,
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleClientStatus(clients)
		},
	},
	{
		ID: "client_load", Method: http.MethodGet, Path: "/api/client/load", Tags: []string{"ui"},
		Summary:     "Load a slice into a websocket client's buffer",
		Description: "The UI's own client plumbing (a websocket client id). The read API's records is the supported paging surface.",
		Auth:        AuthNone,
		Request:     (*clientLoadQuery)(nil),
		Tool:        nil,
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleClientLoad(clients)
		},
	},
	{
		ID: "client_peek", Method: http.MethodPost, Path: "/api/client/peek-log", Tags: []string{"ui"},
		Summary:     "Read records from a websocket client's buffer by index",
		Description: "The UI's own client plumbing (a websocket client id).",
		Auth:        AuthNone,
		Request:     (*clientPeekBody)(nil),
		Tool:        nil,
		Handler: func(config *Config, clients *ClientsStruct) http.HandlerFunc {
			return handleClientPeek(clients)
		},
	},
}

// apiHandler builds the handler for an operation with the middleware its
// credential calls for. The router and the in-process MCP transport call the
// same function, so a tool runs exactly the handler a request runs.
func apiHandler(op APIOperation, config *Config, clients *ClientsStruct) http.HandlerFunc {
	h := op.Handler(config, clients)
	if op.Auth == AuthRead {
		h = readApiMiddleware(config, h)
	}

	return h
}

// columnsLoaderFor resolves the layout loader the read API compiles columns
// with: the one the clients already carry, or the config file's.
func columnsLoaderFor(config *Config, clients *ClientsStruct) *columns.Loader {
	loader := clients.ColumnsLoader()
	if loader == nil {
		loader = columns.NewLoader(config.ConfigFilePath)
	}

	return loader
}
