package http

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/logdyhq/breser"
	"github.com/logdyhq/logdy-core/columns"
	"github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/utils"
)

// Defaults and hard caps for the read API. They exist so a model cannot ask for
// the whole buffer by accident, and so a page always has a bounded cost.
const (
	DEFAULT_RECORDS_LIMIT = 50
	MAX_RECORDS_LIMIT     = 500
	DEFAULT_RECORDS_BYTES = 256 << 10
	MAX_RECORDS_BYTES     = 1 << 20
	DEFAULT_SCAN_LIMIT    = 20_000
	MAX_SCAN_LIMIT        = 200_000
	DEFAULT_AROUND_COUNT  = 20
)

const (
	READ_API_META    = "api/v1/meta"
	READ_API_RECORDS = "api/v1/records"
	READ_API_FACETS  = "api/v1/facets"
)

// recordItem is one record as the API hands it out. Fields are never omitted to
// save space: a model reasons badly about shapes that change between responses.
type recordItem struct {
	Seq     uint64                `json:"seq"`
	Ts      int64                 `json:"ts"`
	TsISO   string                `json:"ts_iso"`
	Mtype   int                   `json:"mtype"`
	Origin  *models.MessageOrigin `json:"origin"`
	Content string                `json:"content"`
	JSON    json.RawMessage       `json:"json,omitempty"`
	Fields  map[string]string     `json:"fields,omitempty"`
	// Columns are the layout columns rendered for this record, keyed by column
	// id. They come from the user's column handlers, which now run in the
	// process instead of only in the browser.
	Columns map[string]columns.Cell `json:"columns,omitempty"`
}

// facetValue is one value of one facet, with how many records carried it.
type facetValue struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

type recordsResponse struct {
	Generation string `json:"generation"`
	FirstSeq   uint64 `json:"first_seq"`
	LastSeq    uint64 `json:"last_seq"`
	// NextAfterSeq is the seq a client should continue after. Omitted when the
	// read reached the end of the buffer.
	NextAfterSeq uint64 `json:"next_after_seq,omitempty"`
	// NextCursor is the same continuation, bound to this process generation.
	NextCursor string  `json:"next_cursor,omitempty"`
	StartAfter *uint64 `json:"start_after_seq,omitempty"`
	Dropped    uint64  `json:"dropped"`
	Scanned    int     `json:"scanned"`
	// ElapsedMs is how long the read took: the scan and the query on it. The UI
	// shows it next to the scanned count, so a slow query is visible as a slow
	// query rather than as a vague sluggishness.
	ElapsedMs float64      `json:"elapsed_ms"`
	Returned  int          `json:"returned"`
	Truncated bool         `json:"truncated"`
	Items     []recordItem `json:"items"`
	// Facets are counted over every record the filter matched in the scanned
	// window, not over the returned page, so they describe the whole buffer.
	Facets map[string][]facetValue `json:"facets,omitempty"`
	// FacetRecords is how many matching records the counts come from.
	FacetRecords int `json:"facet_records,omitempty"`
	// HasMoreBefore/After tell a client whether another page exists in that
	// direction (the window info alone cannot answer it for a filtered read).
	HasMoreBefore bool `json:"has_more_before,omitempty"`
	HasMoreAfter  bool `json:"has_more_after,omitempty"`
}

type metaResponse struct {
	Generation   string `json:"generation"`
	FirstSeq     uint64 `json:"first_seq"`
	LastSeq      uint64 `json:"last_seq"`
	NextSeq      uint64 `json:"next_seq"`
	Records      int    `json:"records"`
	Bytes        int64  `json:"bytes"`
	RecordsLimit int64  `json:"records_limit"`
	BytesLimit   int64  `json:"bytes_limit"`
	DroppedTotal uint64 `json:"dropped_total"`
	TsSorted     bool   `json:"ts_sorted"` // diagnostic: timestamps in order
	Engine       string `json:"engine"`
	// Columns lists the layout columns the API can render, so a client knows
	// what to expect in record items.
	Columns []columns.Column `json:"columns,omitempty"`
	// ColumnsError is set when the layout exists but could not be compiled; the
	// reason should be visible rather than a page that silently has no columns.
	ColumnsError string `json:"columns_error,omitempty"`
	// RSSBytes is the process footprint the stats line shows beside
	// the buffer size (0 where /proc is not available).
	RSSBytes int64 `json:"rss_bytes"`
	// Mem breaks the footprint down so "148MB for 36MB of data" is
	// explainable: live heap vs GC slack vs stack vs runtime.
	Mem map[string]int64 `json:"mem,omitempty"`
}

// encodeCursor binds a seq to the process generation. A cursor from a previous
// process must be rejected rather than applied, because seq restarts at 1.
func encodeCursor(generation string, seq uint64) string {
	return generation + ":" + strconv.FormatUint(seq, 10)
}

func decodeCursor(cursor string) (string, uint64, error) {
	generation, rawSeq, ok := strings.Cut(cursor, ":")
	if !ok || generation == "" {
		return "", 0, fmt.Errorf("invalid cursor %q", cursor)
	}

	seq, err := strconv.ParseUint(rawSeq, 10, 64)
	if err != nil {
		return "", 0, fmt.Errorf("invalid cursor %q", cursor)
	}

	return generation, seq, nil
}

// handleV1Meta reports the buffer window and the totals a reader needs to decide
// what it can still ask for.
func handleV1Meta(config *Config, clients *ClientsStruct, cols *columns.Loader) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			httpError("This endpoint accepts only GET method", w, http.StatusMethodNotAllowed)
			return
		}

		window := clients.Window()

		// The live limits win: they can be changed at runtime
		// (POST api/v1/buffer), and the stats line must show what is
		// actually in force.
		recordsLimit := config.MaxMessageCount
		if recordsLimit == 0 {
			recordsLimit = 1_000_000
		}
		bytesLimit := config.BufferBytes
		if bytesLimit == 0 {
			bytesLimit = DEFAULT_BUFFER_BYTES
		}
		if liveItems, liveBytes := clients.LiveLimits(); liveItems > 0 || liveBytes > 0 {
			if liveItems > 0 {
				recordsLimit = int64(liveItems)
			}
			if liveBytes > 0 {
				bytesLimit = liveBytes
			}
		}

		body := metaResponse{
			Generation:   window.Generation,
			FirstSeq:     window.FirstSeq,
			LastSeq:      window.LastSeq,
			NextSeq:      window.LastSeq + 1,
			Records:      window.Count,
			Bytes:        window.Bytes,
			RecordsLimit: recordsLimit,
			BytesLimit:   bytesLimit,
			DroppedTotal: window.Dropped,
			TsSorted:     clients.tsSorted,
			Engine:       engineVersion(),
			Columns:      cols.Current().Columns(),
			RSSBytes:     processRSS(),
		}
		{
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			body.Mem = map[string]int64{
				"heap_inuse":    int64(ms.HeapInuse),
				"heap_idle":     int64(ms.HeapIdle),
				"heap_released": int64(ms.HeapReleased),
				"stack":         int64(ms.StackSys),
				"sys_total":     int64(ms.Sys),
				"gc_total":      int64(ms.TotalAlloc),
			}
		}

		// A layout that exists but does not compile has to be visible, otherwise
		// the page silently loses its columns and nobody knows why.
		if err := cols.LastError(); err != nil {
			body.ColumnsError = err.Error()
		}

		writeJSON(w, http.StatusOK, body)
	}
}

// facetsResponse is the facet counts for a query, independent of any page.
type facetsResponse struct {
	Generation   string                  `json:"generation"`
	Facets       map[string][]facetValue `json:"facets"`
	FacetRecords int                     `json:"facet_records"`
	Scanned      int                     `json:"scanned"`
	ElapsedMs    float64                 `json:"elapsed_ms"`
	Truncated    bool                    `json:"truncated"`
}

// processRSS reports the process's resident memory in bytes (Linux); the
// stats line shows it so "36 MB of data" next to a big RSS is explained
// instead of mysterious.
func processRSS() int64 {
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	var size, resident int64
	if _, err := fmt.Sscanf(string(data), "%d %d", &size, &resident); err != nil {
		return 0
	}
	return resident * int64(os.Getpagesize())
}

// handleV1Buffer answers POST api/v1/buffer {records, bytes}: the runtime
// budgets of the message buffer (0 fields stay unchanged). The response is
// the limits in force afterwards.
func handleV1Buffer(clients *ClientsStruct, uiPass string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if !uiPasswordAllowed(r, w, uiPass) {
			return
		}
		if r.Method != http.MethodPost {
			jsonError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		var req struct {
			Records int64 `json:"records"`
			Bytes   int64 `json:"bytes"`
		}
		if err := decodeJSONBody(r, &req, 1<<20); err != nil {
			jsonError(w, http.StatusBadRequest, "invalid body")
			return
		}

		records, bytes := clients.SetBufferLimits(req.Records, req.Bytes)
		writeJSON(w, http.StatusOK, map[string]any{
			"records_limit": records,
			"bytes_limit":   bytes,
		})
	}
}

// handleV1BufferReset answers POST api/v1/buffer/reset: it detaches every
// attached source and empties the buffer, so the next load starts from
// scratch. The button is the UI's red "Reset buffer".
func handleV1BufferReset(config *Config, clients *ClientsStruct) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if !uiPasswordAllowed(r, w, config.UiPass) {
			return
		}
		if r.Method != http.MethodPost {
			jsonError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if config.Sources != nil {
			config.Sources.DetachAll()
		}
		if clients != nil {
			clients.Reset()
		}
		writeJSON(w, http.StatusOK, map[string]any{"reset": true})
	}
}

// handleV1ScanStatus reports the progress of every heavy read, including
// source loading.
func handleV1ScanStatus(clients *ClientsStruct, src SourcesLogs) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		ops := clients.ScanStatus()
		if src != nil {
			load := src.LoadProgress()
			ops["sources"] = ScanStatus{
				Running:   load.Loading,
				Scanned:   int64(load.Lines),
				Total:     int64(load.Total),
				ElapsedMs: 0,
			}
		}
		writeJSON(w, http.StatusOK, ops)
	}
}

// handleV1Facets counts facet values over the whole scanned buffer.
//
// The counts answer "what is in the buffer for this query", so they must not
// depend on which page a client happens to be reading: scrolling through the
// window left the sidebar numbers moving before this existed.
func handleV1Facets(config *Config, clients *ClientsStruct) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			httpError("This endpoint accepts only GET method", w, http.StatusMethodNotAllowed)
			return
		}
		clients.NoteQuery()

		query := r.URL.Query()

		req := ReadWindowRequest{}
		if raw := query.Get("scan"); raw != "" {
			scan, err := strconv.Atoi(raw)
			if err != nil || scan < 0 {
				httpError(fmt.Sprintf("invalid scan %q", raw), w, http.StatusBadRequest)
				return
			}
			req.Scan = scan
		}

		if raw := query.Get("from"); raw != "" {
			from, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || from < 0 {
				httpError(fmt.Sprintf("invalid from %q", raw), w, http.StatusBadRequest)
				return
			}
			req.FromTs = from
		}

		if raw := query.Get("to"); raw != "" {
			to, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || to < 0 {
				httpError(fmt.Sprintf("invalid to %q", raw), w, http.StatusBadRequest)
				return
			}
			req.ToTs = to
		}

		filter, err := clients.queryFilter(query.Get("q"))
		if err != nil {
			httpError(err.Error(), w, http.StatusBadRequest)
			return
		}
		filter = withRequestContext(r.Context(), filter)

		// Facet selections narrow the counts exactly as they narrow the records:
		// checked against the indexed facets, never by materialising a message.
		req.FacetMatch = clients.compileFacetMatch(parseFacetSelection(query["facet"]))
		req.Filter = filter
		req.Facets = clients.FacetsFor
		req.LayoutFacets = true
		// the sidebar keeps the sibling values of a selected group: a group
		// counts the records that match every other selected name
		req.SelfExclude = true
		// the question's key: the same query, selection and window count
		// incrementally; the layout epoch, the buffer generation and its
		// first sequence invalidate the counts
		req.CacheKey = query.Get("q") + "|" + strings.Join(query["facet"], ",") + "|" +
			strconv.FormatInt(req.FromTs, 10) + "|" + strconv.FormatInt(req.ToTs, 10)

		started := time.Now()
		result, err := clients.FacetCounts(req)
		elapsedMs := float64(time.Since(started).Microseconds()) / 1000
		if err != nil {
			httpError(err.Error(), w, http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(facetsResponse{
			Generation:   result.Window.Generation,
			Facets:       sortFacetCounts(result.Facets),
			FacetRecords: result.FacetRecords,
			Scanned:      result.Scanned,
			ElapsedMs:    math.Round(elapsedMs*100) / 100,
		})
	}
}

// handleV1Records serves a bounded page of records.
//
//	GET /api/v1/records?limit=50&q=<breser>
//	GET /api/v1/records?after_seq=1234&limit=50
//	GET /api/v1/records?cursor=<generation>:<seq>&limit=50
//	GET /api/v1/records?around_seq=1234&before=20&after=20
func handleV1Records(config *Config, clients *ClientsStruct, cols *columns.Loader) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			httpError("This endpoint accepts only GET method", w, http.StatusMethodNotAllowed)
			return
		}
		clients.NoteQuery()

		query := r.URL.Query()

		req, startAfter, err := parseReadWindowRequest(query)
		if err != nil {
			httpError(err.Error(), w, http.StatusBadRequest)
			return
		}

		if cursor := strings.TrimSpace(query.Get("cursor")); cursor != "" {
			cursorGeneration, seq, err := decodeCursor(cursor)
			if err != nil {
				httpError(err.Error(), w, http.StatusBadRequest)
				return
			}
			if cursorGeneration != clients.Generation() {
				writeJSON(w, http.StatusConflict, map[string]string{
					"error":      "process restarted",
					"generation": clients.Generation(),
				})
				return
			}
			req.After = &seq
			startAfter = &seq
		}

		req.Filter, err = clients.queryFilter(query.Get("q"))
		if err != nil {
			httpError(err.Error(), w, http.StatusBadRequest)
			return
		}
		req.Filter = withRequestContext(r.Context(), req.Filter)

		// A full scan walks every record; publish its progress so the UI can
		// show the search is moving. The wrapper sits outermost, so it counts
		// what the facet selections finally matched. Only a query filter needs
		// the wrapper: a facet selection reads the index and the read stops at
		// the page, and wrapping a nil filter would push that read into the
		// filter path, which walks the whole window.
		if req.Scan < 0 && req.Filter != nil {
			baseFilter := req.Filter
			clients.beginScan("records", int64(clients.Window().Count))
			defer clients.endScan("records")
			req.Filter = func(msg models.Message) (bool, error) {
				ok := true
				var err error
				if baseFilter != nil {
					ok, err = baseFilter(msg)
				}
				if err == nil {
					clients.tickScan("records", ok)
				}
				return ok, err
			}
		}

		if isTruthy(query.Get("facets")) {
			// Counting facets walks the window; the parsed Scan is always a
			// positive cap or -1 (scan=all), so an unbounded facet request is
			// bounded by the caller's scan budget.
			req.Facets = clients.FacetsFor
		}

		// Facet selections filter on the values the layout produced, not on JSON
		// fields, so they are applied against the facet index rather than as a
		// query expression — no body, no materialisation.
		req.FacetMatch = clients.compileFacetMatch(parseFacetSelection(query["facet"]))

		started := time.Now()
		result, err := clients.ReadWindow(req)
		elapsedMs := float64(time.Since(started).Microseconds()) / 1000
		if err != nil {
			// The only error source inside a read window is the query itself.
			httpError(err.Error(), w, http.StatusBadRequest)
			return
		}

		oldestSeq, newestSeq := seqRange(result.Items)

		if wantsDescendingOrder(query.Get("order")) {
			reverseMessages(result.Items)
		}

		response := recordsResponse{
			Generation:   result.Window.Generation,
			FirstSeq:     result.Window.FirstSeq,
			LastSeq:      result.Window.LastSeq,
			StartAfter:   startAfter,
			Dropped:      result.Dropped,
			Scanned:      result.Scanned,
			ElapsedMs:    math.Round(elapsedMs*100) / 100,
			Returned:     len(result.Items),
			Truncated:    result.Truncated,
			Items:        make([]recordItem, 0, len(result.Items)),
			Facets:       sortFacetCounts(result.Facets),
			FacetRecords: result.Scanned,
			HasMoreBefore: result.Window.Count > 0 && len(result.Items) > 0 &&
				oldestSeq > result.Window.FirstSeq,
			HasMoreAfter: result.Window.Count > 0 && len(result.Items) > 0 &&
				newestSeq < result.Window.LastSeq,
		}

		if result.NextSeq > 0 {
			response.NextAfterSeq = result.NextSeq
			response.NextCursor = encodeCursor(result.Window.Generation, result.NextSeq)
		}

		// Materialise bodies once, in place: the item serialisation and the
		// column rendering both read them.
		for i := range result.Items {
			result.Items[i] = clients.materialize(result.Items[i])
		}
		for _, msg := range result.Items {
			response.Items = append(response.Items, newRecordItem(msg))
		}

		renderColumns(query.Get("columns"), cols, result.Items, response.Items)

		writeJSON(w, http.StatusOK, response)
	}
}

// renderColumns attaches the rendered layout columns to the response items.
// Columns default to on when a layout defines them (that is the point), and
// ?columns=0 turns them off for a caller that only wants the raw records.
func renderColumns(flag string, cols *columns.Loader, msgs []models.Message, items []recordItem) {
	if strings.TrimSpace(flag) == "0" {
		return
	}

	set := cols.Current()
	if set == nil {
		return
	}

	rendered, err := set.EvaluateMany(msgs)
	if err != nil {
		utils.Logger.WithField("error", err).Warn("Could not render layout columns")

		return
	}

	for i := range items {
		items[i].Columns = rendered[i]
	}
}

// isTruthy reads boolean-ish query flags ("stats=1", "facets=true").
func isTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// seqRange returns the oldest and newest seq of a page, regardless of the order
// it is presented in.
func seqRange(items []models.Message) (uint64, uint64) {
	if len(items) == 0 {
		return 0, 0
	}

	oldest, newest := items[0].Seq, items[0].Seq
	for _, msg := range items[1:] {
		if msg.Seq < oldest {
			oldest = msg.Seq
		}
		if msg.Seq > newest {
			newest = msg.Seq
		}
	}

	return oldest, newest
}

func wantsDescendingOrder(raw string) bool {
	return strings.EqualFold(strings.TrimSpace(raw), "desc")
}

// sortFacetCounts turns the counted facets into a stable, client friendly shape:
// values by count (desc) and then by label.
func sortFacetCounts(counts map[string]map[string]int) map[string][]facetValue {
	if len(counts) == 0 {
		return nil
	}

	out := make(map[string][]facetValue, len(counts))

	for name, values := range counts {
		list := make([]facetValue, 0, len(values))
		for value, count := range values {
			list = append(list, facetValue{Value: value, Count: count})
		}

		sort.Slice(list, func(i, j int) bool {
			if list[i].Count != list[j].Count {
				return list[i].Count > list[j].Count
			}
			return list[i].Value < list[j].Value
		})

		out[name] = list
	}

	return out
}

func newRecordItem(msg models.Message) recordItem {
	item := recordItem{
		Seq:     msg.Seq,
		Ts:      msg.Ts,
		TsISO:   time.UnixMilli(msg.Ts).UTC().Format(time.RFC3339Nano),
		Mtype:   int(msg.Mtype),
		Origin:  msg.Origin,
		Content: msg.Content,
	}

	// Only emit the parsed document when it is actually valid JSON. A broken
	// record used to make json.Encoder fail *after* the status line was written,
	// which turned the whole page into an empty 200: one corrupt record must not
	// hide every other one.
	if body := msg.JSONBody(); len(body) > 0 && json.Valid(body) {
		item.JSON = body
	}

	return item
}

// parseReadWindowRequest validates and bounds the query string. Paging modes are
// mutually exclusive: mixing them would make "which cursor wins" ambiguous.
func parseReadWindowRequest(query map[string][]string) (ReadWindowRequest, *uint64, error) {
	get := func(name string) string {
		values := query[name]
		if len(values) == 0 {
			return ""
		}
		return strings.TrimSpace(values[0])
	}

	req := ReadWindowRequest{
		Limit: DEFAULT_RECORDS_LIMIT,
		Bytes: DEFAULT_RECORDS_BYTES,
		Scan:  DEFAULT_SCAN_LIMIT,
	}

	if raw := get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit <= 0 {
			return req, nil, fmt.Errorf("invalid limit %q", raw)
		}
		if limit > MAX_RECORDS_LIMIT {
			limit = MAX_RECORDS_LIMIT
		}
		req.Limit = limit
	}

	if raw := get("bytes"); raw != "" {
		bytes, err := strconv.Atoi(raw)
		if err != nil || bytes <= 0 {
			return req, nil, fmt.Errorf("invalid bytes %q", raw)
		}
		if bytes > MAX_RECORDS_BYTES {
			bytes = MAX_RECORDS_BYTES
		}
		req.Bytes = bytes
	}

	if raw := get("from"); raw != "" {
		from, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || from < 0 {
			return req, nil, fmt.Errorf("invalid from %q", raw)
		}
		req.FromTs = from
	}

	if raw := get("to"); raw != "" {
		to, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || to < 0 {
			return req, nil, fmt.Errorf("invalid to %q", raw)
		}
		req.ToTs = to
	}

	if raw := get("scan"); raw != "" {
		if raw == "all" {
			// a full scan: matching outside the column data must see every
			// record. It takes long enough to warrant the progress the
			// scan-status endpoint reports.
			req.Scan = -1
		} else {
			scan, err := strconv.Atoi(raw)
			if err != nil || scan <= 0 {
				return req, nil, fmt.Errorf("invalid scan %q", raw)
			}
			if scan > MAX_SCAN_LIMIT {
				scan = MAX_SCAN_LIMIT
			}
			req.Scan = scan
		}
	}

	hasAfterSeq := get("after_seq") != ""
	hasAround := get("around_seq") != ""
	hasCursor := get("cursor") != ""
	hasBeforeSeq := get("before_seq") != ""

	modes := 0
	for _, present := range []bool{hasAfterSeq, hasAround, hasCursor, hasBeforeSeq} {
		if present {
			modes++
		}
	}
	if modes > 1 {
		return req, nil, fmt.Errorf("use only one of after_seq, before_seq, around_seq or cursor")
	}

	var startAfter *uint64

	switch {
	case hasAfterSeq:
		seq, err := strconv.ParseUint(get("after_seq"), 10, 64)
		if err != nil {
			return req, nil, fmt.Errorf("invalid after_seq %q", get("after_seq"))
		}
		req.After = &seq
		startAfter = &seq

	case hasBeforeSeq:
		seq, err := strconv.ParseUint(get("before_seq"), 10, 64)
		if err != nil {
			return req, nil, fmt.Errorf("invalid before_seq %q", get("before_seq"))
		}
		req.BeforeSeq = &seq

	case hasAround:
		seq, err := strconv.ParseUint(get("around_seq"), 10, 64)
		if err != nil {
			return req, nil, fmt.Errorf("invalid around_seq %q", get("around_seq"))
		}
		req.Around = &seq
		req.Before = DEFAULT_AROUND_COUNT
		req.AfterCount = DEFAULT_AROUND_COUNT

		if raw := get("before"); raw != "" {
			before, err := strconv.Atoi(raw)
			if err != nil || before < 0 {
				return req, nil, fmt.Errorf("invalid before %q", raw)
			}
			if before > MAX_RECORDS_LIMIT {
				before = MAX_RECORDS_LIMIT
			}
			req.Before = before
		}
		if raw := get("after"); raw != "" {
			after, err := strconv.Atoi(raw)
			if err != nil || after < 0 {
				return req, nil, fmt.Errorf("invalid after %q", raw)
			}
			if after > MAX_RECORDS_LIMIT {
				after = MAX_RECORDS_LIMIT
			}
			req.AfterCount = after
		}

	default:
		req.Tail = req.Limit
	}

	return req, startAfter, nil
}

// buildQueryFilter parses a breser query once and returns a per-record
// predicate over the same object shape the browser evaluates.
func buildQueryFilter(query string) (func(models.Message) (bool, error), error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}

	parser := breser.NewParser(query, breser.WithFunctionRegistry(breser.NewBuiltinRegistry()))
	expr, err := parser.Parse()
	if err != nil {
		return nil, fmt.Errorf("query error: %w", err)
	}

	return func(msg models.Message) (bool, error) {
		object, err := queryObject(msg)
		if err != nil {
			return false, err
		}

		return expr.Evaluate(object)
	}, nil
}

// queryObject is the record as breser sees it: the same envelope the Web UI
// evaluates, so a query behaves identically in both places.
//
// The JSON document is exposed both under "data" (the documented root) and at the
// top level, so `level == "error"` works like `data.level == "error"`. A field
// named raw, ts, origin or data in the log line loses to the envelope: those
// names have to mean the same thing in every query.
func queryObject(msg models.Message) (map[string]any, error) {
	object := map[string]any{}

	if msg.IsJson || len(msg.JsonContent) > 0 {
		var parsed any
		if err := msg.DecodeJSON(&parsed); err != nil {
			return nil, fmt.Errorf("record %d has invalid json: %w", msg.Seq, err)
		}

		if record, ok := parsed.(map[string]any); ok {
			for key, value := range record {
				object[key] = value
			}
		}

		object["data"] = parsed
	}

	object["raw"] = msg.Content
	object["ts"] = msg.Ts

	if msg.Origin != nil {
		// The container fields are here so a query can tell two followed
		// containers apart: `origin.container == "api"` — and the source
		// labels so `origin.source == "nginx"` works the same way.
		object["origin"] = map[string]any{
			"file":         msg.Origin.File,
			"port":         msg.Origin.Port,
			"api_source":   msg.Origin.ApiSource,
			"container":    msg.Origin.Container,
			"container_id": msg.Origin.ContainerId,
			"source":       msg.Origin.Source,
			"service":      msg.Origin.Service,
			"unit":         msg.Origin.Unit,
			"level":        msg.Origin.Level,
		}
	}

	return object, nil
}

// readApiMiddleware protects the read API. Three ways in:
//
//   - the UI password (?password= or Bearer, like the docker and sources
//     endpoints) — the web UI reads its rows through this API since records
//     stopped travelling over the websocket, so the password that unlocks the
//     UI has to unlock its own data path;
//   - the api key (--api-key, Bearer) for machine clients;
//   - no credentials at all, but only when Logdy is bound to loopback, so the
//     default `node app.js | logdy` stays usable without handing the buffer to
//     the network.
//
// Anything else is refused: an unauthenticated remote reader gets 403.
func readApiMiddleware(config *Config, f http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// A Breser expression is parsed and evaluated per record: an unbounded
		// query is a CPU sink, so cap it before it reaches the parser.
		if len(r.URL.Query().Get("q")) > maxQueryLength {
			httpError("the q query is too long (max 4 KiB)", w, http.StatusBadRequest)
			return
		}
		bearer, _ := strings.CutPrefix(r.Header.Get(API_KEY_HEADER_NAME), "Bearer ")

		// The UI password unlocks the read API: the query parameter is what
		// the UI sends, the bearer form what a script can use without putting
		// the password in its URLs.
		if config.UiPass != "" && (secretEqual(r.URL.Query().Get("password"), config.UiPass) || secretEqual(bearer, config.UiPass)) {
			f(w, r)
			return
		}

		if config.ApiKey != "" {
			if bearer == "" {
				httpError("Missing '"+API_KEY_HEADER_NAME+"' header with the api key", w, http.StatusUnauthorized)
				return
			}
			if !secretEqual(bearer, config.ApiKey) {
				httpError("Invalid api key", w, http.StatusUnauthorized)
				return
			}

			f(w, r)
			return
		}

		// A UI password is configured, so the loopback exception does not
		// apply: a reverse proxy on the same host reaches Logdy over loopback,
		// and the read API is the data (the records, the facets, the meta).
		// Without any configured secret, loopback is the whole trust boundary.
		if config.UiPass != "" {
			httpError("The read API requires the UI password (or --api-key) when --ui-pass is set", w, http.StatusForbidden)
			return
		}

		if !isLoopbackBind(config.ServerIp) {
			httpError("The read API requires --api-key unless Logdy is bound to loopback (--ui-ip 127.0.0.1)", w, http.StatusForbidden)
			return
		}

		f(w, r)
	}
}

// maxQueryLength bounds the Breser expression the read API accepts.
const maxQueryLength = 4096

func isLoopbackBind(ip string) bool {
	switch ip {
	case "127.0.0.1", "::1", "localhost":
		return true
	}

	parsed := net.ParseIP(ip)

	return parsed != nil && parsed.IsLoopback()
}

var (
	engineVersionMu   sync.Mutex
	engineVersionText string
	engineVersionSet  bool
	// readBuildInfo is a seam: tests simulate binaries without module info.
	readBuildInfo = debug.ReadBuildInfo
)

// engineVersion reports which breser build answers queries, so a client can spot
// a server that is running a different engine than the UI it is used with.
func engineVersion() string {
	engineVersionMu.Lock()
	defer engineVersionMu.Unlock()

	if engineVersionSet {
		return engineVersionText
	}

	func() {
		engineVersionText = "breser"

		info, ok := readBuildInfo()
		if !ok {
			return
		}

		for _, dep := range info.Deps {
			if dep.Path == "github.com/logdyhq/breser" {
				engineVersionText = dep.Path + " " + dep.Version
				return
			}
		}
	}()

	engineVersionSet = true

	return engineVersionText
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
