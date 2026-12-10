package http

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/logdyhq/logdy-core/models"
)

const (
	READ_API_HISTOGRAM = "api/v1/histogram"

	DEFAULT_HISTOGRAM_BUCKETS = 60
	MAX_HISTOGRAM_BUCKETS     = 500
)

// HistogramRequest describes the distribution of matching records over time.
//
// The chart that draws it also selects a timeframe, so the range has to be the
// whole scanned window (every record, matching or not) and the counts only the
// records the filter matched.
type HistogramRequest struct {
	// Filter decides whether a record is counted. Nil counts every record.
	Filter func(models.Message) (bool, error)
	// Buckets is how many bars the range is divided into.
	Buckets int
	// Scan caps how many buffered records are examined (<=0: all of them).
	Scan int
	// FromTs and ToTs bound the charted window (milliseconds, 0 = open). Selecting
	// a range on the chart zooms into it, which is how a user drills down.
	FromTs int64
	ToTs   int64
}

// HistogramResult is the chart data: a time range, a bucket width and one count
// per bucket.
type HistogramResult struct {
	Generation string `json:"generation"`
	FirstTs    int64  `json:"first_ts"`
	LastTs     int64  `json:"last_ts"`
	BucketMs   int64  `json:"bucket_ms"`
	Counts     []int  `json:"counts"`
	Matched    int    `json:"matched"`
	Scanned    int    `json:"scanned"`
	Truncated  bool   `json:"truncated"`
}

// Histogram scans the buffer once and buckets the matching timestamps.
func (c *ClientsStruct) Histogram(req HistogramRequest) (HistogramResult, error) {
	buckets := req.Buckets
	if buckets <= 0 {
		buckets = DEFAULT_HISTOGRAM_BUCKETS
	}
	if buckets > MAX_HISTOGRAM_BUCKETS {
		buckets = MAX_HISTOGRAM_BUCKETS
	}

	c.ringMu.RLock()
	window := c.windowLocked()

	// The charted window bounds the scan too: drawing one hour of a day of logs
	// should not walk the day.
	lo, hi := c.tsBoundsLocked(ReadWindowRequest{FromTs: req.FromTs, ToTs: req.ToTs})

	examined := hi - lo
	if req.Scan > 0 && examined > req.Scan {
		examined = req.Scan
	}

	from := hi - examined
	if from < lo {
		from = lo
	}

	candidates := c.ring.Slice(from, hi)
	c.ringMu.RUnlock()

	result := HistogramResult{
		Generation: window.Generation,
		Counts:     make([]int, buckets),
		Scanned:    len(candidates),
		Truncated:  examined < hi-lo,
	}

	if len(candidates) == 0 {
		// An empty window still has an axis: the one that was asked for.
		if req.FromTs > 0 || req.ToTs > 0 {
			result.FirstTs, result.LastTs = req.FromTs, req.ToTs
			if result.FirstTs == 0 {
				result.FirstTs = result.LastTs
			}
			if result.LastTs == 0 {
				result.LastTs = result.FirstTs
			}
		}

		return result, nil
	}

	// The range comes from every record in the window so the axis is stable while
	// the query narrows the bars. A zoom window narrows that further: the chart
	// shows only the selected stretch of time.
	inWindow := func(ts int64) bool {
		if req.FromTs > 0 && ts < req.FromTs {
			return false
		}
		if req.ToTs > 0 && ts > req.ToTs {
			return false
		}

		return true
	}

	first, last := int64(0), int64(0)
	found := false
	for _, msg := range candidates {
		if !inWindow(msg.Ts) {
			continue
		}

		if !found {
			first, last = msg.Ts, msg.Ts
			found = true
			continue
		}

		if msg.Ts < first {
			first = msg.Ts
		}
		if msg.Ts > last {
			last = msg.Ts
		}
	}

	if !found {
		// an empty zoom window still has an axis: the one that was asked for
		first, last = req.FromTs, req.ToTs
		if first == 0 {
			first = last
		}
		if last == 0 {
			last = first
		}
	}

	result.FirstTs = first
	result.LastTs = last

	bucketMs := int64(1)
	if last > first {
		bucketMs = (last - first) / int64(buckets)
		if bucketMs < 1 {
			bucketMs = 1
		}
	}
	result.BucketMs = bucketMs

	for _, msg := range candidates {
		if !inWindow(msg.Ts) {
			continue
		}

		if req.Filter != nil {
			ok, err := req.Filter(msg)
			if err != nil {
				return result, err
			}
			if !ok {
				continue
			}
		}

		index := 0
		if last > first {
			index = int((msg.Ts - first) / bucketMs)
		}
		if index < 0 {
			index = 0
		}
		if index >= buckets {
			index = buckets - 1
		}

		result.Counts[index]++
		result.Matched++
	}

	return result, nil
}

func handleV1Histogram(clients *ClientsStruct) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			httpError("This endpoint accepts only GET method", w, http.StatusMethodNotAllowed)
			return
		}

		query := r.URL.Query()

		req := HistogramRequest{Buckets: DEFAULT_HISTOGRAM_BUCKETS}

		if raw := query.Get("buckets"); raw != "" {
			buckets, err := strconv.Atoi(raw)
			if err != nil || buckets <= 0 {
				httpError(fmt.Sprintf("invalid buckets %q", raw), w, http.StatusBadRequest)
				return
			}
			req.Buckets = buckets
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

		if req.FromTs > 0 && req.ToTs > 0 && req.ToTs < req.FromTs {
			httpError(fmt.Sprintf("from %d is after to %d", req.FromTs, req.ToTs), w, http.StatusBadRequest)
			return
		}

		if raw := query.Get("scan"); raw != "" {
			scan, err := strconv.Atoi(raw)
			if err != nil || scan <= 0 {
				httpError(fmt.Sprintf("invalid scan %q", raw), w, http.StatusBadRequest)
				return
			}
			if scan > MAX_SCAN_LIMIT {
				scan = MAX_SCAN_LIMIT
			}
			req.Scan = scan
		}

		filter, err := buildQueryFilter(query.Get("q"))
		if err != nil {
			httpError(err.Error(), w, http.StatusBadRequest)
			return
		}

		if selection := parseFacetSelection(query["facet"]); len(selection) > 0 {
			base := filter
			filter = func(msg models.Message) (bool, error) {
				if base != nil {
					ok, err := base(msg)
					if err != nil || !ok {
						return ok, err
					}
				}

				return messageMatchesFacets(clients.FacetsFor(msg), selection), nil
			}
		}

		req.Filter = filter

		result, err := clients.Histogram(req)
		if err != nil {
			// the only error source is the query itself
			httpError(err.Error(), w, http.StatusBadRequest)
			return
		}

		writeJSON(w, http.StatusOK, result)
	}
}
