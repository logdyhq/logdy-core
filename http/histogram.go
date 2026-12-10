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
	size := window.Count

	examined := size
	if req.Scan > 0 && examined > req.Scan {
		examined = req.Scan
	}

	from := size - examined
	if from < 0 {
		from = 0
	}

	candidates := c.ring.Slice(from, size)
	c.ringMu.RUnlock()

	result := HistogramResult{
		Generation: window.Generation,
		Counts:     make([]int, buckets),
		Scanned:    len(candidates),
		Truncated:  examined < size,
	}

	if len(candidates) == 0 {
		return result, nil
	}

	// First pass: the range comes from every record so the axis is stable while
	// the query narrows the bars.
	first, last := candidates[0].Ts, candidates[0].Ts
	for _, msg := range candidates {
		if msg.Ts < first {
			first = msg.Ts
		}
		if msg.Ts > last {
			last = msg.Ts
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
