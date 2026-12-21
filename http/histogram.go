package http

import (
	"fmt"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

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
	// FacetMatch is the facet selection (compiled against the arena's name
	// ids), checked against the indexed facets — no body.
	FacetMatch *facetSelector
	// Buckets is how many bars the range is divided into.
	Buckets int
	// CacheKey names the question for incremental evaluation: the same key
	// on later ticks evaluates only records that arrived since. The caller
	// composes it from the query, the group, the window, the scan budget and
	// the layout epoch — not the facet selection, which is a view of the
	// question's matches (FacetKey) rather than a different question.
	CacheKey string
	// FacetKey names the selection within the question's views: the same key
	// reuses the remembered index view, a new one builds it from the matches
	// instead of walking the buffer.
	FacetKey string

	// Scan caps how many buffered records are examined (<=0: all of them).
	Scan int
	// FromTs and ToTs bound the charted window (milliseconds, 0 = open). Selecting
	// a range on the chart zooms into it, which is how a user drills down.
	FromTs int64
	ToTs   int64
	// Group splits every bucket by the values of one facet, which is what lets the
	// chart stack its bars instead of drawing one colour.
	Group string
}

// MaxHistogramGroups caps how many facet values a grouped histogram carries. A
// facet of identifiers would otherwise turn one chart into hundreds of series.
const (
	MAX_HISTOGRAM_GROUPS = 12
	MAX_GROUP_VALUES     = 200
	OTHER_GROUP_VALUE    = "(other)"
	NONE_GROUP_VALUE     = "(none)"
	// ORIGIN_GROUP is the reserved histogram group that splits bars by the
	// record's origin label instead of a facet — the same labels the UI's
	// Origins sidebar filters on.
	ORIGIN_GROUP = "origins"
)

// originLabelOf is the one origin label a record counts under, mirroring the
// UI's ui/src/origins.ts: a native log source first (nginx, pm2, …), then the
// legacy axes (container, file, port), then N/A.
func originLabelOf(o *models.MessageOrigin) string {
	if o == nil {
		return "origin_na"
	}
	if o.Source != "" {
		label := "origin_source_" + o.Source
		// the file's name when the source reads files: one origin per file,
		// matching the UI's originLabel
		if o.File != "" {
			label += "|" + filepath.Base(o.File)
		}
		return label
	}
	if o.Container != "" {
		return "origin_container_" + o.Container
	}
	if o.File != "" {
		return "origin_file_" + o.File
	}
	if o.Port != "" {
		return "origin_port_" + o.Port
	}
	return "origin_na"
}

// originLabel is originLabelOf for a message (the chart's grouping).
func originLabel(msg models.Message) string {
	return originLabelOf(msg.Origin)
}

// HistogramGroup is one facet value's share of the chart: a count per bucket.
type HistogramGroup struct {
	Value  string `json:"value"`
	Total  int    `json:"total"`
	Counts []int  `json:"counts"`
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
	// Group is the facet the buckets are split by (empty when it is one series).
	Group string `json:"group,omitempty"`
	// Groups holds one entry per value, ordered by total, biggest first.
	Groups []HistogramGroup `json:"groups,omitempty"`
}

// Histogram scans the buffer once and buckets the matching timestamps.
func (c *ClientsStruct) Histogram(req HistogramRequest) (HistogramResult, error) {
	buckets := req.Buckets
	if buckets <= 0 {
		buckets = DEFAULT_HISTOGRAM_BUCKETS
	}

	epoch := uint64(0)
	if set := c.currentSet(); set != nil {
		epoch = set.Epoch()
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

	c.ringMu.RUnlock()

	result := HistogramResult{
		Generation: window.Generation,
		Counts:     make([]int, buckets),
		Scanned:    examined,
		Truncated:  examined < hi-lo,
	}

	if from >= hi {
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
	c.eachRowChunk(from, hi, func(rows []models.Row) bool {
		for _, msg := range rows {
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
		return true
	})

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

	// groupOf maps a facet value to its series; nil unless the caller asked for one.
	var series map[string]*HistogramGroup

	if req.Group != "" {
		result.Group = req.Group
		series = map[string]*HistogramGroup{}
	}

	if req.CacheKey != "" {
		// Incremental: the question was answered before, so only records
		// that arrived since are evaluated. The remembered matches are then
		// bucketed — no message touched, no filter run.
		c.histMu.Lock()
		state := c.histStateFor(req.CacheKey, int(window.Count))
		c.histMu.Unlock()

		state.mu.Lock()

		// A question with no filter matches every examined row: preallocate the
		// exact fit instead of growing into it (a full-buffer question's match
		// array is the state's whole memory, and the doubling kept ~2x of it in
		// flight). A filtered question grows as it matches.
		if len(state.matched) == 0 && state.scannedUpTo == 0 && req.Filter == nil && examined > 0 {
			state.matched = make([]histMatch, 0, examined)
		}

		c.beginScan("histogram", int64(examined))
		defer c.endScan("histogram")

		var filterErr error
		// only the rows after the watermark are walked: the counted ones are
		// skipped by their sequence, not visited
		startIdx, ringLen := c.ringIndexAfterSeq(state.scannedUpTo)
		if startIdx < from {
			startIdx = from
		}
		endIdx := hi
		if endIdx > ringLen {
			endIdx = ringLen
		}
		c.eachRowChunk(startIdx, endIdx, func(rows []models.Row) bool {
			for _, msg := range rows {
				c.tickScan("histogram", true)
				if msg.Seq <= state.scannedUpTo {
					continue
				}
				state.scannedUpTo = msg.Seq
				if !inWindow(msg.Ts) {
					continue
				}
				state.evaluated++

				// The facet selection is not applied here: the state holds the
				// question's matches (the query, the window, the layout epoch)
				// and a selection narrows them at read time, so clicking a
				// facet does not start a new question and a full walk.
				ok := true
				if req.Filter != nil {
					c.ringMu.RLock()
					message := c.rowMessage(msg)
					c.ringMu.RUnlock()
					var err error
					ok, err = req.Filter(c.materialize(message))
					if err != nil {
						filterErr = err
						return false
					}
				}
				if !ok {
					continue
				}

				// groups are only computed when the chart splits by a
				// facet: ungrouped charts paid two facet-slice copies and a
				// materialisation per row for nothing
				var groupFirst string
				var groupExtra *[]string
				if req.Group != "" {
					if first, extra, ok := c.groupValueOfRow(msg, req.Group, epoch); ok {
						groupFirst, groupExtra = first, extra
					} else {
						groupFirst, groupExtra = c.groupValuesOfMessage(msg, req.Group)
					}
				}
				if len(state.matched) == 0 || msg.Ts < state.minTs {
					state.minTs = msg.Ts
				}
				if len(state.matched) == 0 || msg.Ts > state.maxTs {
					state.maxTs = msg.Ts
				}
				state.matched = append(state.matched, histMatch{
					seq:   msg.Seq,
					ts:    msg.Ts,
					group: groupFirst,
					extra: groupExtra,
					base:  msg.FacetBase,
					pack:  msg.OriginID<<12 | uint32(msg.FacetCount),
				})
			}
			return true
		})
		if filterErr != nil {
			state.mu.Unlock()
			return result, filterErr
		}

		// records the ring dropped take their matches with them (the slice
		// is sorted, so the front goes in one reslice); the views' indexes
		// stop being valid with it
		if window.FirstSeq > 0 && len(state.matched) > 0 {
			keep := sort.Search(len(state.matched), func(i int) bool {
				return state.matched[i].seq >= window.FirstSeq
			})
			if keep > 0 {
				n := copy(state.matched, state.matched[keep:])
				state.matched = state.matched[:n]
				state.pruned++
				// the dropped front may have held the range's ends
				state.minTs, state.maxTs = 0, 0
				for i, m := range state.matched {
					if i == 0 || m.ts < state.minTs {
						state.minTs = m.ts
					}
					if i == 0 || m.ts > state.maxTs {
						state.maxTs = m.ts
					}
				}
				for _, v := range state.views {
					v.counted = 0
					v.indexes = v.indexes[:0]
				}
			}
		}

		// the selection's view: the indexes of the matches that carry it,
		// absorbed incrementally as the state's matches grow
		var view *histView
		if req.FacetMatch != nil {
			view = state.views[req.FacetKey]
			if view == nil || view.pruned != state.pruned || view.counted > len(state.matched) {
				view = &histView{pruned: state.pruned}
				if state.views == nil {
					state.views = map[string]*histView{}
				}
				if len(state.views) >= histViewsCap {
					for k := range state.views {
						delete(state.views, k)
						break
					}
				}
				state.views[req.FacetKey] = view
			}
			for i := view.counted; i < len(state.matched); i++ {
				m := &state.matched[i]
				if !c.histMatchMatches(m, req.FacetMatch, epoch) {
					continue
				}
				view.indexes = append(view.indexes, uint32(i))
				if len(view.indexes) == 1 || m.ts < view.minTs {
					view.minTs = m.ts
				}
				if len(view.indexes) == 1 || m.ts > view.maxTs {
					view.maxTs = m.ts
				}
			}
			view.counted = len(state.matched)
		}

		// The axis is the bucketed matches' own range: the state's range for
		// the whole question, the view's for a selection.
		first, last = 0, 0
		found = false
		matched := 0
		if view != nil {
			found = len(view.indexes) > 0
			if found {
				first, last = view.minTs, view.maxTs
			}
			matched = len(view.indexes)
		} else if len(state.matched) > 0 {
			found = true
			first, last = state.minTs, state.maxTs
			matched = len(state.matched)
		}
		if !found {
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
		bucketMs = int64(1)
		if last > first {
			bucketMs = (last - first) / int64(buckets)
			if bucketMs < 1 {
				bucketMs = 1
			}
		}
		result.BucketMs = bucketMs

		bucketMatch := func(m *histMatch) {
			index := 0
			if last > first {
				index = int((m.ts - first) / bucketMs)
			}
			if index < 0 {
				index = 0
			}
			if index >= buckets {
				index = buckets - 1
			}
			result.Counts[index]++
			if series != nil {
				addGroupCounts(series, buckets, index, m.group)
				if m.extra != nil {
					for _, value := range *m.extra {
						addGroupCounts(series, buckets, index, value)
					}
				}
			}
		}
		if view != nil {
			for _, idx := range view.indexes {
				bucketMatch(&state.matched[idx])
			}
		} else {
			for i := range state.matched {
				bucketMatch(&state.matched[i])
			}
		}

		result.Matched = matched
		result.Scanned = int(state.evaluated)
		result.Truncated = false

		// the cache is bounded by the buffer itself: one entry per record is
		// the natural ceiling, so a full-buffer question stays warm instead
		// of being dropped on every tick (which made every chart read cold)
		over := window.Count > 0 && len(state.matched) > int(window.Count)
		state.matchedLen.Store(int64(len(state.matched)))
		state.mu.Unlock()
		if over {
			c.histMu.Lock()
			c.dropHistState(req.CacheKey)
			c.histMu.Unlock()
		}

		return finalizeHistogram(result, series, buckets), nil
	}

	c.beginScan("histogram", int64(examined))
	defer c.endScan("histogram")

	var filterErr error
	c.eachRowChunk(from, hi, func(rows []models.Row) bool {
		for _, msg := range rows {
			c.tickScan("histogram", true)
			if !inWindow(msg.Ts) {
				continue
			}

			if req.FacetMatch != nil {
				c.ringMu.RLock()
				matched := c.rowMatchesFacets(msg, req.FacetMatch, epoch)
				c.ringMu.RUnlock()
				if !matched {
					continue
				}
			}
			if req.Filter != nil {
				ok, err := req.Filter(c.materialize(c.rowMessage(msg)))
				if err != nil {
					filterErr = err
					return false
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

			if series == nil {
				continue
			}

			// A record can carry several values of the same facet (a tag list): each
			// one gets the record, so a stacked bar can total more than the plain one.
			if req.Group == "" {
				continue
			}
			var groupFirst string
			var groupExtra *[]string
			if first, extra, ok := c.groupValueOfRow(msg, req.Group, epoch); ok {
				groupFirst, groupExtra = first, extra
			} else {
				groupFirst, groupExtra = c.groupValuesOfMessage(msg, req.Group)
			}
			addGroupCounts(series, buckets, index, groupFirst)
			if groupExtra != nil {
				for _, value := range *groupExtra {
					addGroupCounts(series, buckets, index, value)
				}
			}
		}
		return true
	})
	if filterErr != nil {
		return result, filterErr
	}

	return finalizeHistogram(result, series, buckets), nil
}

// finalizeHistogram folds the series into the result; the incremental and
// the walking path share it.
func finalizeHistogram(result HistogramResult, series map[string]*HistogramGroup, buckets int) HistogramResult {
	result.Groups = topGroups(series, buckets)
	return result
}

// groupValues returns the values one record holds for a facet. A record without
// the facet still belongs somewhere: it is counted as (none), so the stacked bars
// add up to the chart's total.
func groupValues(facets []models.Facet, msg models.Message, name string) []string {
	// The reserved origins group is not a facet: it splits by where the record
	// came from, one label per record.
	if name == ORIGIN_GROUP {
		return []string{originLabel(msg)}
	}

	values := make([]string, 0, 2)

	for _, facet := range facets {
		if facet.Name == name {
			values = append(values, facet.Value)
		}
	}

	if len(values) == 0 {
		return []string{NONE_GROUP_VALUE}
	}

	return values
}

// topGroups orders the series by total and folds the tail into (other), so a
// high-cardinality facet cannot flood the chart.
func topGroups(series map[string]*HistogramGroup, buckets int) []HistogramGroup {
	if len(series) == 0 {
		return nil
	}

	groups := make([]HistogramGroup, 0, len(series))
	for _, group := range series {
		groups = append(groups, *group)
	}

	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Total != groups[j].Total {
			return groups[i].Total > groups[j].Total
		}

		return groups[i].Value < groups[j].Value
	})

	if len(groups) <= MAX_HISTOGRAM_GROUPS {
		return groups
	}

	other := HistogramGroup{Value: OTHER_GROUP_VALUE, Counts: make([]int, buckets)}
	for _, group := range groups[MAX_HISTOGRAM_GROUPS-1:] {
		other.Total += group.Total
		for index, count := range group.Counts {
			other.Counts[index] += count
		}
	}

	kept := append([]HistogramGroup{}, groups[:MAX_HISTOGRAM_GROUPS-1]...)

	return append(kept, other)
}

func handleV1Histogram(clients *ClientsStruct) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			httpError("This endpoint accepts only GET method", w, http.StatusMethodNotAllowed)
			return
		}
		clients.NoteQuery()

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
			// zero means "no cap": an unfiltered chart describes the whole
			// buffer instead of silently dropping the older half of it
			if err != nil || scan < 0 {
				httpError(fmt.Sprintf("invalid scan %q", raw), w, http.StatusBadRequest)
				return
			}
			if scan > MAX_SCAN_LIMIT {
				scan = MAX_SCAN_LIMIT
			}
			req.Scan = scan
		}

		// One facet only: a stack of stacks is not a chart anybody can read.
		if group := strings.TrimSpace(query.Get("group")); group != "" {
			req.Group = group
		}

		filter, err := clients.queryFilter(query.Get("q"))
		if err != nil {
			httpError(err.Error(), w, http.StatusBadRequest)
			return
		}
		filter = withRequestContext(r.Context(), filter)

		// Facet selections are checked against the indexed facets, not the
		// body: only the query filter materialises.
		req.FacetMatch = clients.compileFacetMatch(parseFacetSelection(query["facet"]))
		req.Filter = filter

		// The chart asks this question every tick; the key lets the engine
		// answer from what it already evaluated and only walk what is new.
		// An explicit scan cap is a budgeted peek, not a question to
		// remember — those keep the walking path.
		if req.Scan <= 0 || req.Scan >= MAX_SCAN_LIMIT {
			selection := parseFacetSelection(query["facet"])
			epoch := uint64(0)
			if set := clients.currentSet(); set != nil {
				epoch = set.Epoch()
			}
			// the question includes the window (a zoom is a different set of
			// matches) and the scan budget
			// The question is the query, the group and the window. The facet
			// selection is a view of its matches: clicking a facet filters them
			// rather than rebuilding the state (and walking the buffer).
			req.CacheKey = fmt.Sprintf("%s|%s|%d|%d|%d|%d", query.Get("q"), req.Group, epoch,
				req.FromTs, req.ToTs, req.Scan)
			req.FacetKey = fmt.Sprintf("%v", selection)
		}

		result, err := clients.Histogram(req)
		if err != nil {
			// the only error source is the query itself
			httpError(err.Error(), w, http.StatusBadRequest)
			return
		}

		writeJSON(w, http.StatusOK, result)
	}
}
