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

	"github.com/logdyhq/logdy-core/columns"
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

	// Use the file system to serve static files
	fs := http.FileServer(http.FS(assets))

	// The read API is registered on both mux flavours. Keeping it in one helper
	// avoids the two registration blocks drifting apart.
	columnsLoader := clients.ColumnsLoader()
	if columnsLoader == nil {
		columnsLoader = columns.NewLoader(config.ConfigFilePath)
	}

	registerReadApi := func(register func(string, func(http.ResponseWriter, *http.Request))) {
		register(config.HttpPathPrefix+READ_API_META, readApiMiddleware(config, handleV1Meta(config, clients, columnsLoader)))
		register(config.HttpPathPrefix+"api/v1/scan-status", readApiMiddleware(config, handleV1ScanStatus(clients, config.Sources)))
		register(config.HttpPathPrefix+"api/v1/buffer", handleV1Buffer(clients, config.UiPass))
		register(config.HttpPathPrefix+"api/v1/buffer/reset", handleV1BufferReset(config, clients))
		register(config.HttpPathPrefix+READ_API_RECORDS, readApiMiddleware(config, handleV1Records(config, clients, columnsLoader)))
		register(config.HttpPathPrefix+READ_API_FACETS, readApiMiddleware(config, handleV1Facets(config, clients)))
		register(config.HttpPathPrefix+READ_API_SIGNATURES, readApiMiddleware(config, handleV1Signatures(config, clients)))
		register(config.HttpPathPrefix+READ_API_HISTOGRAM, readApiMiddleware(config, handleV1Histogram(clients)))
	}

	// The container picker API is registered in every mode but only serves a
	// process started with `logdy docker`: without a source the handlers answer
	// 503 with an explanation, which is friendlier than a 404 from an older UI.
	registerDockerApi := func(register func(string, func(http.ResponseWriter, *http.Request))) {
		register(config.HttpPathPrefix+DOCKER_API_CONTAINERS, handleDockerContainers(config.Docker, config.UiPass))
		register(config.HttpPathPrefix+DOCKER_API_ATTACH, handleDockerAttach(config.Docker, config.UiPass))
		register(config.HttpPathPrefix+DOCKER_API_DETACH, handleDockerDetach(config.Docker, config.UiPass))
	}

	// The native sources API is registered in every mode but only serves a
	// process started with `logdy service`; the same 503-with-explanation
	// convention as the docker API applies.
	registerSourcesApi := func(register func(string, func(http.ResponseWriter, *http.Request))) {
		register(config.HttpPathPrefix+SOURCES_API_LIST, handleSourcesList(config.Sources, config.UiPass))
		register(config.HttpPathPrefix+SOURCES_API_ATTACH, handleSourcesAttach(config.Sources, config.UiPass))
		register(config.HttpPathPrefix+SOURCES_API_DETACH, handleSourcesDetach(config.Sources, config.UiPass))
		register(config.HttpPathPrefix+SOURCES_API_FIELDS, handleSourcesFields(config.Sources, config.UiPass))
		register(config.HttpPathPrefix+"api/sources/sample", handleSourcesSample(config.Sources, config.UiPass))
	}

	v := reflect.ValueOf(serveMux)
	if serveMux == nil || v.IsNil() {
		utils.Logger.Debug("Using net/http")
		http.Handle(config.HttpPathPrefix, http.StripPrefix(config.HttpPathPrefix, fs))
		http.HandleFunc(config.HttpPathPrefix+"api/check-pass", handleCheckPass(config.UiPass))
		http.HandleFunc(config.HttpPathPrefix+"api/status", handleStatus(config, clients))
		http.HandleFunc(config.HttpPathPrefix+"api/client/set-status", handleClientStatus(clients))
		http.HandleFunc(config.HttpPathPrefix+"api/client/load", handleClientLoad(clients))
		http.HandleFunc(config.HttpPathPrefix+"api/client/peek-log", handleClientPeek(clients))
		http.HandleFunc(config.HttpPathPrefix+"api/config/save", handleClientSettingsSave(config.UiPass))
		http.HandleFunc(config.HttpPathPrefix+"ws", handleWs(config.UiPass, clients))
		http.HandleFunc(config.HttpPathPrefix+"api/log/download", handleLogDownload(clients, config.UiPass))

		registerReadApi(http.HandleFunc)
		registerDockerApi(http.HandleFunc)
		registerSourcesApi(http.HandleFunc)

		http.HandleFunc(config.HttpPathPrefix+"api/log", apiKeyMiddleware(config.ApiKey, handleLog(Ch)))
	} else {
		utils.Logger.Debug("Using serveMux", serveMux)
		serveMux.Handle(config.HttpPathPrefix, http.StripPrefix(config.HttpPathPrefix, fs))
		serveMux.HandleFunc(config.HttpPathPrefix+"api/check-pass", handleCheckPass(config.UiPass))
		serveMux.HandleFunc(config.HttpPathPrefix+"api/status", handleStatus(config, clients))
		serveMux.HandleFunc(config.HttpPathPrefix+"api/client/set-status", handleClientStatus(clients))
		serveMux.HandleFunc(config.HttpPathPrefix+"api/client/load", handleClientLoad(clients))
		serveMux.HandleFunc(config.HttpPathPrefix+"api/client/peek-log", handleClientPeek(clients))
		serveMux.HandleFunc(config.HttpPathPrefix+"api/config/save", handleClientSettingsSave(config.UiPass))
		serveMux.HandleFunc(config.HttpPathPrefix+"ws", handleWs(config.UiPass, clients))
		serveMux.HandleFunc(config.HttpPathPrefix+"api/log/download", handleLogDownload(clients, config.UiPass))

		registerReadApi(serveMux.HandleFunc)
		registerDockerApi(serveMux.HandleFunc)
		registerSourcesApi(serveMux.HandleFunc)

		serveMux.HandleFunc(config.HttpPathPrefix+"api/log", apiKeyMiddleware(config.ApiKey, handleLog(Ch)))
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

	LogLevel       utils.LOG_LEVEL
	LogInterceptor utils.LogInterceptor
	// GoGC is the Go GC target percentage (0 = runtime default).
	GoGC int
}
