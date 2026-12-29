package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/pprof"
	"reflect"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/logdyhq/logdy-core/utils"

	"github.com/sirupsen/logrus"
)

func getClientId(r *http.Request) (string, error) {
	kname := "logdy-client-id"
	cid := r.Header.Get(kname)

	if cid == "" {
		cid = r.URL.Query().Get(kname)
	}

	if cid == "" {
		return "", errors.New("missing client id")
	}

	return cid, nil
}

func getClientOrErr(r *http.Request, w http.ResponseWriter, clients *ClientsStruct) *Client {
	cid, err := getClientId(r)

	if err != nil {
		utils.Logger.Error("Missing client id")
		w.WriteHeader(http.StatusBadRequest)
		return nil
	}

	cl, ok := clients.GetClient(cid)

	if !ok {
		utils.Logger.WithField("client_id", cid).Error("Missing client")
		w.WriteHeader(http.StatusBadRequest)
		return nil
	}

	return cl
}

func httpError(err string, w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{
		"error": err,
	})
}

func normalizeHttpPathPrefix(config *Config) {
	if len(config.HttpPathPrefix) > 0 && config.HttpPathPrefix[0] != byte('/') {
		config.HttpPathPrefix = "/" + config.HttpPathPrefix
	}

	if len(config.HttpPathPrefix) == 0 {
		config.HttpPathPrefix = "/"
	}

	if strings.LastIndex(config.HttpPathPrefix, "/") != len(config.HttpPathPrefix)-1 {
		config.HttpPathPrefix = config.HttpPathPrefix + "/"
	}
}

type hand interface {
	HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
	Handle(pattern string, handler http.Handler)
}

func HandleHttp(config *Config, clients *ClientsStruct, serveMux hand) {

	assets, _ := Assets()

	if config.BulkWindowMs > 0 {
		BULK_WINDOW_MS = config.BulkWindowMs
	} else {
		BULK_WINDOW_MS = 100
	}

	normalizeHttpPathPrefix(config)

	// --cors-origin: the origins, besides the page's own, whose browser
	// requests are admitted and answered with CORS headers. Empty keeps the
	// API same-origin only.
	setCORSOrigins(config.AllowedOrigins)

	// The embedded UI is served gzipped when the browser accepts it, and
	// cacheable: the hashed files under assets/ are immutable, the rest
	// revalidates through the ETag.
	ui := newStaticAssets(assets)
	ui.warm()
	fs := ui.handler()

	// Every operation in the table is registered from the table: the router,
	// the OpenAPI document and the MCP tools cannot drift apart, because all
	// three come from the same list (api_spec.go).
	registerAPI := func(register func(string, func(http.ResponseWriter, *http.Request))) {
		for _, op := range apiOperationTable {
			register(config.HttpPathPrefix+strings.TrimPrefix(op.Path, "/"), corsMiddleware(apiHandler(op, config, clients)))
		}
	}

	// The websocket is not an HTTP operation (the schema does not describe
	// it; docs/websocket.md does), and the schema itself is not an operation
	// of the API it describes.
	registerOutsideAPI := func(register func(string, func(http.ResponseWriter, *http.Request))) {
		register(config.HttpPathPrefix+"ws", corsMiddleware(handleWs(config.UiPass, clients)))
		register(config.HttpPathPrefix+apiPathOpenAPI, corsMiddleware(handleOpenAPI(config)))
		register(config.HttpPathPrefix+"mcp", corsMiddleware(handleMCP(config, clients)))
		// The copilot's own endpoints: the UI-only half of it (the model
		// endpoint, the chat stream). They are not operations of the read API
		// — the agent API is the operations table — so they stay out of the
		// schema, like the MCP transport.
		register(config.HttpPathPrefix+"api/ai/config", corsMiddleware(handleAIConfig(config)))
		register(config.HttpPathPrefix+"api/ai/chat", corsMiddleware(handleAIChat(config, clients)))
		register(config.HttpPathPrefix+"api/ai/compact", corsMiddleware(handleAICompact(config)))
		register(config.HttpPathPrefix+"api/ai/memory", corsMiddleware(handleAIMemory(config)))
		register(config.HttpPathPrefix+"api/ai/sessions", corsMiddleware(handleAISessions(config)))
		register(config.HttpPathPrefix+"api/ai/sessions/", corsMiddleware(handleAISessions(config)))
	}

	v := reflect.ValueOf(serveMux)
	if serveMux == nil || v.IsNil() {
		utils.Logger.Debug("Using net/http")
		http.Handle(config.HttpPathPrefix, http.StripPrefix(config.HttpPathPrefix, fs))
		registerAPI(http.HandleFunc)
		registerOutsideAPI(http.HandleFunc)
	} else {
		utils.Logger.Debug("Using serveMux", serveMux)
		serveMux.Handle(config.HttpPathPrefix, http.StripPrefix(config.HttpPathPrefix, fs))
		registerAPI(serveMux.HandleFunc)
		registerOutsideAPI(serveMux.HandleFunc)
	}

}

// listenAndServe is a seam so tests can exercise the address wiring without
// binding a port. The default server sets the timeouts the bare ListenAndServe
// lacks: a client that opens a connection and dribbles headers (slowloris)
// must not hold a goroutine forever.
var listenAndServe = func(addr string, handler http.Handler) error {
	return (&http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}).ListenAndServe()
}

// startDebugListener serves pprof on localhost only — never on the public
// address. A heap profile is how "117MB for 36MB of data" gets attributed
// to allocation sites instead of estimates.
func startDebugListener() {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)

	go func() {
		utils.Logger.Info("debug listener on http://127.0.0.1:6060/debug/pprof/ (localhost only)")
		if err := http.ListenAndServe("127.0.0.1:6060", mux); err != nil {
			utils.Logger.WithField("error", err.Error()).Warn("debug listener stopped")
		}
	}()
}

// scavengeLoop returns the Go runtime's idle span pool to the OS when it
// outgrows the data. Polls copy rows (a big buffer turns one poll into
// tens of MB of short-lived garbage) and the scavenger is lazy while the
// box has free memory — so "8% of RAM" reads as usage that is really just
// warm heap. FreeOSMemory forces a GC and gives every idle page back.
func scavengeLoop() {
	const (
		ticker = time.Minute
		// an idle pool beyond this is warm garbage, not working memory
		idleFloor = 64 << 20
	)
	t := time.NewTicker(ticker)
	defer t.Stop()
	for range t.C {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		if ms.HeapIdle > ms.HeapReleased+idleFloor {
			debug.FreeOSMemory()
		}
	}
}

func StartWebserver(config *Config) {
	if config.Pprof {
		startDebugListener()
	}
	if !isLoopbackBind(config.ServerIp) && config.UiPass == "" {
		// Exposing the UI (and with it the layout save, sources, docker) on a
		// network interface without a password is a remote open book. Refuse
		// rather than warn: the operator must opt in with --ui-pass.
		utils.Logger.WithFields(logrus.Fields{"ui-ip": config.ServerIp}).Fatal(
			"Refusing to expose the UI on a non-loopback address without --ui-pass: anyone on the network could read the buffer and change the layout. Set --ui-pass (or LOGDY_UI_PASS), or bind to 127.0.0.1")
	}
	go scavengeLoop()
	utils.Logger.Debug("Starting webserver")
	utils.Logger.WithFields(logrus.Fields{
		"port": config.ServerPort,
	}).Info("WebUI started, visit http://" + config.ServerIp + ":" + config.ServerPort + config.HttpPathPrefix)

	err := listenAndServe(config.ServerIp+":"+config.ServerPort, hostCheck(http.DefaultServeMux))

	if err != nil {
		panic(err)
	}
}

type Config struct {
	AnalyticsDisabled bool
	UiPass            string
	ConfigFilePath    string
	BulkWindowMs      int64
	HttpPathPrefix    string
	ApiKey            string
	// Pprof exposes the debug endpoints on 127.0.0.1:6060; opt-in, because a
	// heap or goroutine dump can contain log contents and secrets.
	Pprof bool

	// AllowedOrigins is --cors-origin: scheme://host[:port] origins whose
	// browser pages may call the API and the WebSocket (a frontend served
	// from another origin). Empty keeps the same-origin-only default.
	AllowedOrigins []string

	ServerPort string
	ServerIp   string
	UiTitle    string

	// Docker streams container logs into the buffer when the process was
	// started with `logdy docker`. Nil means the docker API is disabled and the
	// endpoints answer 503.
	Docker DockerLogs
	// Sources serves the native log-source API when the process was started
	// with `logdy service`. Nil means the endpoints answer 503.
	Sources SourcesLogs
	// DefaultLayout is the layout a mode brings with it, used when the user has
	// no logdy.config.json. `logdy docker` ships one so container logs arrive with
	// columns and facets instead of raw JSON.
	DefaultLayout []byte

	AppendToFile              string
	AppendToFileRotateMaxSize string
	AppendToFileRaw           bool
	MaxMessageCount           int64
	// BufferBytes caps the message buffer by accounted size; 0 means the
	// default (DEFAULT_BUFFER_BYTES).
	BufferBytes int64
	// MaxSourceShare is how much of the message buffer a single source may
	// hold before it starts rotating its own tail instead of evicting other
	// sources' records; 0 means DEFAULT_SOURCE_SHARE.
	MaxSourceShare float64
	// MaxSourceLines caps how many lines one source keeps in the buffer;
	// 0 means DEFAULT_SOURCE_MAX_LINES.
	MaxSourceLines int64
	// MaxSourceAge drops source records older than this on the way in;
	// 0 means DEFAULT_SOURCE_MAX_AGE.
	MaxSourceAge time.Duration
	// Reaper clears the message buffer after ReaperIdle without a data read,
	// so an instance nobody queries does not hold a loaded window's memory
	// forever. On by default (--source-reaper); ReaperIdle=0 means
	// DEFAULT_REAPER_IDLE.
	Reaper     bool
	ReaperIdle time.Duration
	// ContentDir is where record bodies live on disk (the content store).
	// Empty means ./logdy-content.
	ContentDir string

	// AIInstances are the OpenAI-compatible copilot endpoints,
	// --ai-instances / LOGDY_AI_INSTANCES. Empty disables the copilot; the
	// picker only ever sees the names and models, never the keys.
	AIInstances []AIInstance

	// AIDir is where the copilot keeps its server-side state: the conversations
	// (sessions/<id>.json) and the shared memory (memory.json). Empty means
	// ./logdy-ai (--ai-dir / LOGDY_AI_DIR).
	AIDir string

	// AIMemory enables the shared, agent-managed memory across conversations:
	// the prompt appendix, the memory_update tool and api/ai/memory
	// (--ai-memory, on by default; false turns the feature off).
	AIMemory bool

	// AISessions enables keeping the conversations on the server
	// (api/ai/sessions, --ai-sessions, on by default; false makes the browser
	// hold the transcript in memory only).
	AISessions bool

	// AIRedact scrubs secrets out of the conversation before it goes to the
	// model (--ai-redact / LOGDY_AI_REDACT): presets and custom regexes. The
	// UI, the transcript and the session files keep the raw logs.
	AIRedact []aiRedactRule

	// AIBudget is the daily cap in USD for the copilot's model calls
	// (--ai-budget / LOGDY_AI_BUDGET, 0 = none). It prices the tokens with the
	// instances' priceIn/priceOut from the ledger under AIDir.
	AIBudget float64

	LogLevel       utils.LOG_LEVEL
	LogInterceptor utils.LogInterceptor
	// GoGC is the Go GC target percentage (0 = runtime default).
	GoGC int
}
