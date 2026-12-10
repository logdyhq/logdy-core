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
