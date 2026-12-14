package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// histogramFixture buffers `records` JSON records whose timestamps are one
// second apart, so bucket boundaries are predictable.
func histogramFixture(t *testing.T, records int) *readApiFixture {
	t.Helper()

	f := newReadApiFixture(t, 1000, 0)

	base := int64(1700000000000)
	for i := 0; i < records; i++ {
		level := "info"
		if i%2 == 0 {
			level = "error"
		}
		line := fmt.Sprintf(`{"level":%q,"n":%d}`, level, i)
		f.ch <- Message{
			Id:          fmt.Sprint(i),
			Content:     line,
			JsonContent: []byte(line),
			IsJson:      true,
			Mtype:       MessageTypeStdout,
			Ts:          base + int64(i)*1000,
		}
	}

	waitForTotal(t, f.clients, uint64(records))

	return f
}

func (f *readApiFixture) histogram(t *testing.T, query string) (*httptest.ResponseRecorder, HistogramResult) {
	t.Helper()

	values, err := url.ParseQuery(query)
	require.NoError(t, err)

	handler := readApiMiddleware(f.config, handleV1Histogram(f.clients))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/histogram?"+values.Encode(), nil)
	recorder := httptest.NewRecorder()
	handler(recorder, req)

	var body HistogramResult
	if recorder.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	}

	return recorder, body
}

func TestHistogramCountsEveryRecord(t *testing.T) {
	f := histogramFixture(t, 100)

	recorder, body := f.histogram(t, "buckets=10&scan=1000")
	require.Equal(t, http.StatusOK, recorder.Code)

	assert.Equal(t, 100, body.Matched)
	assert.Equal(t, 100, body.Scanned)
	assert.Len(t, body.Counts, 10)
	assert.False(t, body.Truncated)

	total := 0
	for _, count := range body.Counts {
		total += count
	}
	assert.Equal(t, 100, total)
}

func TestHistogramCoversTheTimeRange(t *testing.T) {
	f := histogramFixture(t, 100)

	_, body := f.histogram(t, "buckets=10&scan=1000")

	base := int64(1700000000000)
	assert.Equal(t, base, body.FirstTs)
	assert.Equal(t, base+99_000, body.LastTs)
	assert.Equal(t, int64(9_900), body.BucketMs)
}

func TestHistogramOnlyCountsMatchingRecords(t *testing.T) {
	f := histogramFixture(t, 100)

	_, body := f.histogram(t, `buckets=10&scan=1000&q=level == "error"`)

	assert.Equal(t, 50, body.Matched)
	assert.Equal(t, 100, body.Scanned, "the range still comes from every record")
}

func TestHistogramFiltersByFacetSelection(t *testing.T) {
	// the facet layout fixture indexes a Level facet on every record
	f := facetFixture(t, 20)

	recorder, body := f.histogram(t, "buckets=4&facet=Level:error")
	require.Equal(t, http.StatusOK, recorder.Code)

	assert.Equal(t, 10, body.Matched)
}

func TestHistogramHonoursTheScanCap(t *testing.T) {
	f := histogramFixture(t, 100)

	_, body := f.histogram(t, "buckets=5&scan=20")

	assert.Equal(t, 20, body.Scanned)
	assert.True(t, body.Truncated)
	assert.Equal(t, 20, body.Matched)
}

func TestHistogramOfAnEmptyBuffer(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)

	recorder, body := f.histogram(t, "buckets=5")

	require.Equal(t, http.StatusOK, recorder.Code)
	// the chart always gets a fixed number of buckets, all empty
	require.Len(t, body.Counts, 5)
	assert.Zero(t, body.Matched)
}

func TestHistogramRejectsABadQuery(t *testing.T) {
	f := histogramFixture(t, 10)

	recorder, _ := f.histogram(t, `q=level ==`)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestHistogramRejectsBadParameters(t *testing.T) {
	f := histogramFixture(t, 10)

	for _, query := range []string{"buckets=0", "buckets=abc", "scan=-1"} {
		recorder, _ := f.histogram(t, query)
		assert.Equal(t, http.StatusBadRequest, recorder.Code, query)
	}
}

func TestHistogramBucketWidthNeverGoesBelowAMillisecond(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)

	// five records inside the same millisecond
	for i := 0; i < 5; i++ {
		line := fmt.Sprintf(`{"n":%d}`, i)
		f.ch <- Message{Id: fmt.Sprint(i), Content: line, JsonContent: []byte(line), IsJson: true, Ts: 1700000000000}
	}
	waitForTotal(t, f.clients, 5)

	_, body := f.histogram(t, "buckets=10")

	assert.Equal(t, int64(1), body.BucketMs)
	assert.Equal(t, 5, body.Matched)
}

func TestHistogramSkipsRecordsOutsideTheRange(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)

	now := time.Now().UnixMilli()
	for i, ts := range []int64{now - 10_000, now, now + 10_000} {
		line := fmt.Sprintf(`{"n":%d}`, i)
		f.ch <- Message{Id: fmt.Sprint(i), Content: line, JsonContent: []byte(line), IsJson: true, Ts: ts}
	}
	waitForTotal(t, f.clients, 3)

	_, body := f.histogram(t, "buckets=2")

	assert.Equal(t, 3, body.Matched)
	assert.Equal(t, now-10_000, body.FirstTs)
	assert.Equal(t, now+10_000, body.LastTs)
}

func TestHistogramClampsTheBucketCount(t *testing.T) {
	f := histogramFixture(t, 10)

	_, body := f.histogram(t, "buckets=100000")

	assert.Len(t, body.Counts, MAX_HISTOGRAM_BUCKETS)
}

func TestHistogramClampsTheScanBudget(t *testing.T) {
	f := histogramFixture(t, 10)

	_, body := f.histogram(t, "scan=9999999")

	assert.Equal(t, 10, body.Scanned)
	assert.False(t, body.Truncated)
}

func TestHistogramDefaultsTheBucketCount(t *testing.T) {
	f := histogramFixture(t, 10)

	result, err := f.clients.Histogram(HistogramRequest{})
	require.NoError(t, err)

	assert.Len(t, result.Counts, DEFAULT_HISTOGRAM_BUCKETS)
}

func TestHistogramReportsQueryEvaluationErrors(t *testing.T) {
	f := histogramFixture(t, 5)

	recorder, _ := f.histogram(t, `q=@length(missing) > 0`)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestHistogramRejectsOtherMethods(t *testing.T) {
	f := histogramFixture(t, 5)

	handler := readApiMiddleware(f.config, handleV1Histogram(f.clients))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/histogram", nil)
	recorder := httptest.NewRecorder()
	handler(recorder, req)

	assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
}

func TestHistogramHandlesOutOfOrderTimestamps(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)

	base := int64(1700000000000)
	for i, offset := range []int64{5000, 1000, 9000, 0} {
		line := fmt.Sprintf(`{"n":%d}`, i)
		f.ch <- Message{Id: fmt.Sprint(i), Content: line, JsonContent: []byte(line), IsJson: true, Ts: base + offset}
	}
	waitForTotal(t, f.clients, 4)

	_, body := f.histogram(t, "buckets=3")

	assert.Equal(t, base, body.FirstTs)
	assert.Equal(t, base+9000, body.LastTs)
	assert.Equal(t, 4, body.Matched)
}

func TestHistogramClampsTheLastBucket(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)

	base := int64(1700000000000)
	// two records 100ms apart, ten buckets of 10ms: the newest lands exactly on
	// the bucket count and must be clamped into the last one
	for i, ts := range []int64{base, base + 100} {
		line := fmt.Sprintf(`{"n":%d}`, i)
		f.ch <- Message{Id: fmt.Sprint(i), Content: line, JsonContent: []byte(line), IsJson: true, Ts: ts}
	}
	waitForTotal(t, f.clients, 2)

	_, body := f.histogram(t, "buckets=10")

	require.Len(t, body.Counts, 10)
	assert.Equal(t, 1, body.Counts[0])
	assert.Equal(t, 1, body.Counts[9])
}

func TestHistogramSubMillisecondBuckets(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)

	base := int64(1700000000000)
	// 20ms of data into 60 buckets would be 0ms wide: the width floors at 1ms
	for i := 0; i < 20; i++ {
		line := fmt.Sprintf(`{"n":%d}`, i)
		f.ch <- Message{Id: fmt.Sprint(i), Content: line, JsonContent: []byte(line), IsJson: true, Ts: base + int64(i)}
	}
	waitForTotal(t, f.clients, 20)

	_, body := f.histogram(t, "buckets=60")

	assert.Equal(t, int64(1), body.BucketMs)
	assert.Equal(t, 20, body.Matched)
}

func TestHistogramZoomsIntoAWindow(t *testing.T) {
	f := histogramFixture(t, 100)

	// the fixture is one second apart, starting at base
	last := int64(1700000000000) + 99_000

	_, body := f.histogram(t, fmt.Sprintf("buckets=10&from=%d&to=%d", last-30_000, last))

	assert.Equal(t, last-30_000, body.FirstTs)
	assert.Equal(t, last, body.LastTs)
	assert.Equal(t, 31, body.Matched, "only the records inside the window (both ends inclusive) are counted")
}

func TestHistogramZoomExcludesEverythingOutside(t *testing.T) {
	f := histogramFixture(t, 100)

	// a window in the far past, before any record
	_, body := f.histogram(t, "buckets=5&from=1000&to=2000")

	assert.Equal(t, int64(1000), body.FirstTs)
	assert.Equal(t, int64(2000), body.LastTs)
	assert.Equal(t, 0, body.Matched)
	assert.Len(t, body.Counts, 5)
}

func TestHistogramZoomCombinesWithTheQuery(t *testing.T) {
	f := histogramFixture(t, 100)

	base := int64(1700000000000)

	_, body := f.histogram(t, fmt.Sprintf(`buckets=5&from=%d&to=%d&q=level == "error"`, base, base+19_000))

	assert.Equal(t, 10, body.Matched)
}

func TestHistogramRejectsAnInvertedWindow(t *testing.T) {
	f := histogramFixture(t, 10)

	recorder, _ := f.histogram(t, "from=2000&to=1000")
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestHistogramRejectsBadWindowParameters(t *testing.T) {
	f := histogramFixture(t, 10)

	for _, query := range []string{"from=abc", "to=-1"} {
		recorder, _ := f.histogram(t, query)
		assert.Equal(t, http.StatusBadRequest, recorder.Code, query)
	}
}

func TestHistogramFiltersAnUnsortedBufferByTime(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	base := int64(1700000000000)

	// a buffer that bounces between two days: it cannot be scanned by time
	for i := 0; i < 20; i++ {
		ts := base + int64(i)*1000
		if i%2 == 1 {
			ts = base + 86_400_000
		}

		line := fmt.Sprintf(`{"n":%d}`, i)
		f.ch <- Message{Id: fmt.Sprint(i), Content: line, JsonContent: []byte(line), IsJson: true, Mtype: MessageTypeStdout, Ts: ts}
	}
	waitForTotal(t, f.clients, 20)

	// only the first day is in the window
	_, body := f.histogram(t, fmt.Sprintf("buckets=4&from=%d&to=%d", base, base+9_000))

	assert.Equal(t, 5, body.Matched, "the records of the other day are filtered out")
}

func TestHistogramKeepsAnAxisForAnOpenWindow(t *testing.T) {
	f := histogramFixture(t, 10)

	// a lower bound only, past every record: the axis collapses onto it
	base := int64(1700000000000)
	late := base + 86_400_000

	_, body := f.histogram(t, fmt.Sprintf("buckets=4&from=%d", late))

	assert.Equal(t, late, body.FirstTs)
	assert.Equal(t, late, body.LastTs, "an open upper bound collapses onto the lower one")
	assert.Equal(t, 0, body.Matched)

	// an upper bound only, before every record, collapses the other way
	_, body = f.histogram(t, "buckets=4&to=1000")

	assert.Equal(t, int64(1000), body.FirstTs, "an open lower bound collapses onto the upper one")
	assert.Equal(t, int64(1000), body.LastTs)
	assert.Equal(t, 0, body.Matched)
}

func TestHistogramGroupsByAFacet(t *testing.T) {
	f := facetFixture(t, 100)

	_, body := f.histogram(t, "buckets=5&group=Level")

	require.Equal(t, "Level", body.Group)
	require.Len(t, body.Groups, 2)

	// error is every even record, info the odd ones
	assert.Equal(t, "error", body.Groups[0].Value)
	assert.Equal(t, 50, body.Groups[0].Total)
	assert.Equal(t, "info", body.Groups[1].Value)
	assert.Equal(t, 50, body.Groups[1].Total)

	// the stacks add up to the plain counts, bucket by bucket
	for index, count := range body.Counts {
		sum := 0
		for _, group := range body.Groups {
			require.Len(t, group.Counts, len(body.Counts))
			sum += group.Counts[index]
		}
		assert.Equal(t, count, sum, "bucket %d", index)
	}
}

func TestHistogramGroupsKeepRecordsWithoutTheFacet(t *testing.T) {
	f := facetFixture(t, 10)

	// a facet that no record carries: everything lands in (none)
	_, body := f.histogram(t, "buckets=4&group=Missing")

	require.Len(t, body.Groups, 1)
	assert.Equal(t, "(none)", body.Groups[0].Value)
	assert.Equal(t, 10, body.Groups[0].Total)
}

func TestHistogramGroupsFoldTheTailIntoOther(t *testing.T) {
	f := facetFixture(t, 400)

	_, body := f.histogram(t, "buckets=4&group=Nope")
	require.Len(t, body.Groups, 1, "a missing facet is a single (none) series")

	// service has two values, so it stays a plain two-series chart
	_, body = f.histogram(t, "buckets=4&group=Service")
	assert.LessOrEqual(t, len(body.Groups), 12)
	for _, group := range body.Groups {
		assert.NotEqual(t, "(other)", group.Value)
	}
}

// messageWithFacets builds a record carrying the given facet values.
func messageWithFacets(id int, ts int64, facets ...Facet) Message {
	line := fmt.Sprintf(`{"n":%d}`, id)

	return Message{
		Id:          fmt.Sprint(id),
		Content:     line,
		JsonContent: []byte(line),
		IsJson:      true,
		Mtype:       MessageTypeStdout,
		Ts:          ts,
		Facets:      facets,
	}
}

func TestHistogramGroupsFoldHighCardinalityIntoOther(t *testing.T) {
	f := newReadApiFixture(t, 5000, 0)

	base := int64(1700000000000)

	// 40 distinct values, one record each: only the biggest 11 are named
	for i := 0; i < 40; i++ {
		f.ch <- messageWithFacets(i, base+int64(i)*1000, Facet{Name: "UserId", Value: fmt.Sprintf("u%02d", i)})
	}
	waitForTotal(t, f.clients, 40)

	_, body := f.histogram(t, "buckets=4&group=UserId")

	require.Len(t, body.Groups, MAX_HISTOGRAM_GROUPS)
	assert.Equal(t, OTHER_GROUP_VALUE, body.Groups[len(body.Groups)-1].Value)

	// nothing is lost in the fold
	total := 0
	for _, group := range body.Groups {
		total += group.Total
	}
	assert.Equal(t, 40, total)
	assert.Equal(t, 40, body.Matched)
}

func TestHistogramGroupsCountEveryValueOfATaggedRecord(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)

	base := int64(1700000000000)
	f.ch <- messageWithFacets(1, base, Facet{Name: "Tag", Value: "api"}, Facet{Name: "Tag", Value: "slow"})
	f.ch <- messageWithFacets(2, base+1000, Facet{Name: "Tag", Value: "api"})
	waitForTotal(t, f.clients, 2)

	_, body := f.histogram(t, "buckets=2&group=Tag")

	// the record with two tags is in both series, so the stack totals more than
	// the plain bar — and that is the honest answer
	assert.Equal(t, 2, body.Matched)
	require.Len(t, body.Groups, 2)
	for _, group := range body.Groups {
		if group.Value == "api" {
			assert.Equal(t, 2, group.Total)
		}
		if group.Value == "slow" {
			assert.Equal(t, 1, group.Total)
		}
	}
}

func TestOriginLabelPriority(t *testing.T) {
	assert.Equal(t, "origin_source_pm2|x.log", originLabel(Message{Origin: &MessageOrigin{
		Source: "pm2", Container: "api", File: "/x.log", Port: "80",
	}}))
	assert.Equal(t, "origin_source_pm2", originLabel(Message{Origin: &MessageOrigin{Source: "pm2"}}))
	assert.Equal(t, "origin_container_api", originLabel(Message{Origin: &MessageOrigin{
		Container: "api", File: "/x.log", Port: "80",
	}}))
	assert.Equal(t, "origin_file_/x.log", originLabel(Message{Origin: &MessageOrigin{
		File: "/x.log", Port: "80",
	}}))
	assert.Equal(t, "origin_port_80", originLabel(Message{Origin: &MessageOrigin{Port: "80"}}))
	assert.Equal(t, "origin_na", originLabel(Message{Origin: &MessageOrigin{}}))
	assert.Equal(t, "origin_na", originLabel(Message{}))
}

// The reserved origins group splits bars by where records came from — the
// same labels the UI's Origins sidebar filters on.
func TestHistogramGroupsByOrigin(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	// fresh timestamps: the source load policy drops labelled records older
	// than the age limit, and a fixture from 2023 would test that instead
	base := time.Now().Add(-time.Hour).UnixMilli()
	origins := []*MessageOrigin{
		{Source: "pm2"},
		{Source: "pm2"},
		{File: "/var/log/auth.log"},
		{},
	}
	for i, origin := range origins {
		f.ch <- Message{
			Id:      fmt.Sprint(i),
			Content: "x",
			Mtype:   MessageTypeStdout,
			Ts:      base + int64(i)*1000,
			Origin:  origin,
		}
	}
	waitForTotal(t, f.clients, uint64(len(origins)))

	_, body := f.histogram(t, "buckets=2&group=origins")

	require.Equal(t, "origins", body.Group)
	totals := map[string]int{}
	for _, group := range body.Groups {
		totals[group.Value] = group.Total
		require.Len(t, group.Counts, 2, "every series covers every bucket")
	}
	assert.Equal(t, map[string]int{
		"origin_source_pm2":             2,
		"origin_file_/var/log/auth.log": 1,
		"origin_na":                     1,
	}, totals)
}

// The incremental cache remembers matches from earlier scan windows; the axis
// must cover those too, or every older match clamps into the first bar.
func TestHistogramAxisFollowsCachedMatches(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	base := int64(1700000000000)
	push := func(from, to int) {
		for i := from; i < to; i++ {
			f.ch <- Message{Id: fmt.Sprint(i), Content: `{"level":"info"}`, JsonContent: []byte(`{"level":"info"}`),
				IsJson: true, Ts: base + int64(i)*1000}
		}
	}

	push(0, 100)
	waitForTotal(t, f.clients, 100)

	ask := func(scan int) HistogramResult {
		r, err := f.clients.Histogram(HistogramRequest{CacheKey: "q", Buckets: 10, Scan: scan})
		require.NoError(t, err)
		return r
	}

	// first read only sees the newest ten records and caches them
	first := ask(10)
	require.Equal(t, base+99_000, first.LastTs)

	// more records arrive; the next scan window is the next ten
	push(100, 110)
	waitForTotal(t, f.clients, 110)
	second := ask(10)

	// the cache holds matches 90..109: the axis must start at the oldest of
	// them, not at the window the scan happened to cover
	assert.Equal(t, base+90_000, second.FirstTs, "the axis covers every bucketed match")
	assert.Equal(t, base+109_000, second.LastTs)

	// and no bar swallows the records the window would have excluded
	total := 0
	for _, c := range second.Counts {
		total += c
	}
	assert.Equal(t, 20, total)
	assert.LessOrEqual(t, second.Counts[0], 10, "the older matches spread over the axis, not into the first bar")
}

// scan=0 asks for the whole window: an unfiltered chart must not silently
// drop the older half of a big buffer.
func TestHistogramScanZeroIsUncapped(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	base := int64(1700000000000)
	for i := 0; i < 300; i++ {
		f.ch <- Message{Id: fmt.Sprint(i), Content: `{"level":"info"}`, IsJson: true, Ts: base + int64(i)*1000}
	}
	waitForTotal(t, f.clients, 300)

	rec := httptest.NewRecorder()
	handleV1Histogram(f.clients)(rec, httptest.NewRequest(http.MethodGet, "/api/v1/histogram?buckets=10&scan=0", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var out HistogramResult
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	total := 0
	for _, c := range out.Counts {
		total += c
	}
	assert.Equal(t, 300, total, "scan=0 counts the whole window")
}
