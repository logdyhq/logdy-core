package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/logdyhq/logdy-core/sources"
)

// SourcesLogs is the side of the source registry the web UI talks to. Like
// DockerLogs it is an interface so the handlers can be tested without running
// real readers.
type SourcesLogs interface {
	Detect() []sources.Detection
	Attach(source string) (*sources.AttachmentInfo, error)
	AttachItems(source string, ids []string, follow bool) (*sources.AttachmentInfo, error)
	AttachWithOptions(source string, ids []string, opts sources.AttachOptions) (*sources.AttachmentInfo, error)
	Detach(source string) bool
	Attachments() []sources.AttachmentInfo
	// FieldStats is the field inventory of a source (or one of its items):
	// every field the parser has seen there, with presence, kind and samples.
	FieldStats(source, item string) sources.FieldStats
	// LoadProgress is the aggregate backfill state: what source loading has
	// read against the files' totals.
	LoadProgress() sources.LoadProgress

	// DetachAll stops every attached source: a load from scratch starts
	// with nothing attached.
	DetachAll()
}

// Paths of the sources API, relative to the UI prefix.
const (
	SOURCES_API_LIST   = "api/sources"
	SOURCES_API_ATTACH = "api/sources/attach"
	SOURCES_API_DETACH = "api/sources/detach"
	SOURCES_API_FIELDS = "api/sources/fields"
)

const sourcesDisabledMessage = "Native sources are not enabled: start Logdy with `logdy service` to detect and follow local log sources"

// sourcesResponse is what GET api/sources returns: what was detected on this
// host and what is currently attached.
type sourcesResponse struct {
	Detections  []sources.Detection      `json:"detections"`
	Attachments []sources.AttachmentInfo `json:"attachments"`
}

// attachOutcome is one source's answer in a sources/attach response: a
// failure is reported here, never as a failed request.
type attachOutcome struct {
	Source   string                  `json:"source"`
	Attached *sources.AttachmentInfo `json:"attached,omitempty"`
	Error    string                  `json:"error,omitempty"`
}

// sampleResult is one item's answer in a sources/sample response.
type sampleResult struct {
	Item   string                `json:"item"`
	Lines  []string              `json:"lines"`
	Fields []sources.FieldSample `json:"fields"`
	Error  string                `json:"error,omitempty"`
}

// sourcesAttachRequest is the POST api/sources/attach body. Items restricts
// a source to picked files/units; a source without an entry loads whole.
type sourcesAttachRequest struct {
	Sources []string            `json:"sources"`
	Items   map[string][]string `json:"items,omitempty"`
	// Follow keeps reading new lines after the load (default true); false
	// loads what is there and stops — a snapshot.
	Follow *bool `json:"follow,omitempty"`
	// Reset makes this load start from scratch: everything attached is
	// detached and the buffer is cleared before the pick is attached.
	Reset bool `json:"reset,omitempty"`
	// TailLines loads only the last N lines of each existing file (0 = the
	// whole file): a big rotated log can be loaded from its recent end.
	TailLines int64 `json:"tail_lines,omitempty" description:"Load the last N lines of each existing file (0 = the whole file)"`
}

// sourcesDetachRequest is the POST api/sources/detach body.
type sourcesDetachRequest struct {
	Source string `json:"source"`
}

// handleSourcesList answers GET api/sources.
func handleSourcesList(src SourcesLogs, uiPass string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if !uiPasswordAllowed(r, w, uiPass) {
			return
		}
		if src == nil {
			jsonError(w, http.StatusServiceUnavailable, sourcesDisabledMessage)
			return
		}
		if r.Method != http.MethodGet {
			jsonError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		writeJSON(w, http.StatusOK, sourcesResponse{
			Detections:  src.Detect(),
			Attachments: src.Attachments(),
		})
	}
}

// handleSourcesAttach answers POST api/sources/attach: it starts reading the
// named sources. Missing or already-attached names are reported per name —
// like the docker picker, one bad name must not fail the whole request.
func handleSourcesAttach(src SourcesLogs, uiPass string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if !uiPasswordAllowed(r, w, uiPass) {
			return
		}
		if Clients != nil {
			Clients.NoteQuery()
		}
		if src == nil {
			jsonError(w, http.StatusServiceUnavailable, sourcesDisabledMessage)
			return
		}
		if r.Method != http.MethodPost {
			jsonError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req sourcesAttachRequest
		if err := decodeJSONBody(r, &req, MAX_DOCKER_ATTACH_BODY); err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		if len(req.Sources) == 0 {
			jsonError(w, http.StatusBadRequest, "missing 'sources' field: nothing to attach")
			return
		}

		if req.Reset {
			// a load from scratch: nothing stays attached, the buffer is
			// emptied, then the pick is attached into a clean buffer
			src.DetachAll()
			if Clients != nil {
				Clients.Reset()
			}
		}

		outcomes := make([]attachOutcome, 0, len(req.Sources))
		for _, name := range req.Sources {
			var info *sources.AttachmentInfo
			var err error
			follow := req.Follow == nil || *req.Follow
			opts := sources.AttachOptions{Follow: follow, TailLines: req.TailLines}
			if req.TailLines > 0 || !follow {
				// the tail or a snapshot is an explicit attach choice: the
				// whole-source shortcut (Attach) would drop it
				info, err = src.AttachWithOptions(name, req.Items[name], opts)
			} else if ids := req.Items[name]; len(ids) > 0 {
				info, err = src.AttachItems(name, ids, follow)
			} else {
				info, err = src.Attach(name)
			}
			out := attachOutcome{Source: name, Attached: info}
			if err != nil {
				out.Error = err.Error()
			}
			outcomes = append(outcomes, out)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"results":     outcomes,
			"attachments": src.Attachments(),
		})
	}
}

// handleSourcesFields answers GET api/sources/fields?source=pm2[&item=/path]:
// the map of every field the parser has seen in a source or one of its
// items, with presence, kind, samples and a capped distinct count — the
// inventory behind "pull this field out as a column".
func handleSourcesFields(src SourcesLogs, uiPass string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if !uiPasswordAllowed(r, w, uiPass) {
			return
		}
		if src == nil {
			jsonError(w, http.StatusServiceUnavailable, sourcesDisabledMessage)
			return
		}
		if r.Method != http.MethodGet {
			jsonError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		source := r.URL.Query().Get("source")
		if source == "" {
			jsonError(w, http.StatusBadRequest, "missing 'source' query parameter")
			return
		}

		writeJSON(w, http.StatusOK, src.FieldStats(source, r.URL.Query().Get("item")))
	}
}

// handleSourcesSample answers GET api/sources/sample?source=…&item=…&lines=N:
// random lines from across a picked file plus the field paths a column can be
// built from — the wizard's raw material. Only items the detection offers are
// readable here: this is not a general file reader.
func handleSourcesSample(src SourcesLogs, uiPass string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if !uiPasswordAllowed(r, w, uiPass) {
			return
		}
		if src == nil {
			jsonError(w, http.StatusServiceUnavailable, sourcesDisabledMessage)
			return
		}
		if r.Method != http.MethodGet {
			jsonError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		source := r.URL.Query().Get("source")
		items := r.URL.Query()["item"]
		if source == "" || len(items) == 0 {
			jsonError(w, http.StatusBadRequest, "missing 'source' or 'item'")
			return
		}

		known := map[string]bool{}
		for _, detection := range src.Detect() {
			if detection.Source != source {
				continue
			}
			for _, it := range detection.Items {
				if it.Kind == "file" {
					known[it.ID] = true
				}
			}
		}

		lines := 100
		if raw := r.URL.Query().Get("lines"); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
				lines = n
			}
		}

		// one sample per file: the wizard merges the fields and shows in
		// which files each one appears. A file that cannot be read is
		// reported, not fatal — the rest still describe their schema.
		results := make([]sampleResult, 0, len(items))
		for _, item := range items {
			if !known[item] {
				results = append(results, sampleResult{Item: item, Error: "not part of the detected sources"})
				continue
			}
			sample, err := sources.ReadSample(item, lines)
			if err != nil {
				results = append(results, sampleResult{Item: item, Error: err.Error()})
				continue
			}
			results = append(results, sampleResult{
				Item:   item,
				Lines:  sample,
				Fields: sources.SampleFields(sample),
			})
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"source":  source,
			"samples": results,
		})
	}
}

// handleSourcesDetach answers POST api/sources/detach.
func handleSourcesDetach(src SourcesLogs, uiPass string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if Clients != nil {
			Clients.NoteQuery()
		}
		if !uiPasswordAllowed(r, w, uiPass) {
			return
		}
		if src == nil {
			jsonError(w, http.StatusServiceUnavailable, sourcesDisabledMessage)
			return
		}
		if r.Method != http.MethodPost {
			jsonError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req sourcesDetachRequest
		if err := decodeJSONBody(r, &req, MAX_DOCKER_ATTACH_BODY); err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		if req.Source == "" {
			jsonError(w, http.StatusBadRequest, "missing 'source' field: nothing to detach")
			return
		}
		detached := src.Detach(req.Source)

		// Detaching removes the source's lines from the buffer: stopping a
		// source means its records are gone, not left among the wanted ones.
		removed := 0
		if detached && Clients != nil {
			removed = Clients.PurgeSource(req.Source)
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"detached":    detached,
			"removed":     removed,
			"attachments": src.Attachments(),
		})
	}
}

// decodeJSONBody reads and decodes a bounded JSON request body.
func decodeJSONBody(r *http.Request, out any, maxBytes int64) error {
	r.Body = http.MaxBytesReader(nil, r.Body, maxBytes)
	if err := json.NewDecoder(r.Body).Decode(out); err != nil {
		return errors.New("invalid JSON body: " + err.Error())
	}
	return nil
}

// jsonError writes a JSON error response.
func jsonError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
