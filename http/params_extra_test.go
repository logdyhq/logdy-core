package http

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var registerOnce sync.Once

func parseQueryValues(query string) (map[string][]string, error) {
	values, err := url.ParseQuery(query)
	if err != nil {
		return nil, err
	}

	return values, nil
}

func TestParseReadWindowRequestBranches(t *testing.T) {
	invalid := []string{
		"limit=abc", "limit=-1", "limit=0",
		"bytes=abc", "bytes=0",
		"scan=abc", "scan=-1",
		"after_seq=abc",
		"around_seq=abc",
		"around_seq=1&before=abc",
		"around_seq=1&before=-1",
		"around_seq=1&after=abc",
		"around_seq=1&after=-1",
		"after_seq=1&cursor=gen:1",
		"around_seq=1&cursor=gen:1",
	}

	for _, query := range invalid {
		t.Run(query, func(t *testing.T) {
			values, err := parseQueryValues(query)
			require.NoError(t, err)

			_, _, parseErr := parseReadWindowRequest(values)
			assert.Error(t, parseErr, "query %q should be rejected", query)
		})
	}
}

func TestParseReadWindowRequestClampsAndDefaults(t *testing.T) {
	values, err := parseQueryValues("limit=99999&bytes=99999999&scan=999999&context=1")
	require.NoError(t, err)

	req, _, err := parseReadWindowRequest(values)
	require.NoError(t, err)

	assert.Equal(t, MAX_RECORDS_LIMIT, req.Limit)
	assert.Equal(t, MAX_RECORDS_BYTES, req.Bytes)
	assert.Equal(t, MAX_SCAN_LIMIT, req.Scan)

	defaults, err := parseQueryValues("")
	require.NoError(t, err)

	req, _, err = parseReadWindowRequest(defaults)
	require.NoError(t, err)

	assert.Equal(t, DEFAULT_RECORDS_LIMIT, req.Limit)
	assert.Equal(t, DEFAULT_RECORDS_BYTES, req.Bytes)
	assert.Equal(t, DEFAULT_SCAN_LIMIT, req.Scan)
	assert.Equal(t, DEFAULT_RECORDS_LIMIT, req.Tail)
}

func TestBuildQueryFilter(t *testing.T) {
	filter, err := buildQueryFilter("   ")
	require.NoError(t, err)
	assert.Nil(t, filter, "an empty query is no filter at all")

	filter, err = buildQueryFilter(`data.level == "error"`)
	require.NoError(t, err)
	require.NotNil(t, filter)

	matched, err := filter(Message{Content: `{"level":"error"}`, JsonContent: []byte(`{"level":"error"}`)})
	require.NoError(t, err)
	assert.True(t, matched)

	_, err = buildQueryFilter("data.level ==")
	assert.Error(t, err)
}

func TestQueryObjectRejectsBrokenJSON(t *testing.T) {
	_, err := queryObject(Message{Seq: 7, JsonContent: []byte(`{broken`)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "record 7")
}

func TestRecordsHandlerReportsBrokenRecordJSON(t *testing.T) {
	f := newReadApiFixture(t, 10, 0)

	f.ch <- Message{Id: "bad", Content: "{broken", JsonContent: []byte("{broken"), IsJson: true}
	waitForTotal(t, f.clients, 1)

	recorder, _ := f.records(t, `q=data.anything == 1`)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "invalid json")
}

func TestSignaturesHandlerValidation(t *testing.T) {
	f := newReadApiFixture(t, 10, 0)
	f.ingestJSON(t, 2)

	handler := readApiMiddleware(f.config, handleV1Signatures(f.config, f.clients))

	recorder := httptest.NewRecorder()
	handler(recorder, httptest.NewRequest(http.MethodPost, "/api/v1/signatures", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)

	for _, query := range []string{"limit=0", "scan=0", "context=-1", "after_seq=abc"} {
		recorder, _ := f.signatures(t, query)
		assert.Equal(t, http.StatusBadRequest, recorder.Code, query)
	}

	// a huge context is clamped rather than rejected
	recorder, body := f.signatures(t, "context=999")
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.NotEmpty(t, body.Signatures)
}

func TestSignaturesOnAnEmptyBuffer(t *testing.T) {
	f := newReadApiFixture(t, 10, 0)

	recorder, body := f.signatures(t, "")

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Empty(t, body.Signatures)
	assert.Equal(t, 0, body.Window.Scanned)
	assert.Equal(t, uint64(0), body.Window.FromSeq)
}

func TestHandleHttpRegistersOnTheDefaultMux(t *testing.T) {
	// only once per process: registering the same pattern twice panics
	registerOnce.Do(func() {
		config := &Config{ServerIp: "127.0.0.1", HttpPathPrefix: "/"}
		HandleHttp(config, NewClientsWithBuffer(make(chan Message, 1), 10, 0), nil)
	})

	recorder := httptest.NewRecorder()
	http.DefaultServeMux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/status", nil))

	assert.Equal(t, http.StatusOK, recorder.Code)
}

func TestDecodeCursorRejectsEmptyGeneration(t *testing.T) {
	_, _, err := decodeCursor(":5")
	assert.Error(t, err)

	_, _, err = decodeCursor("gen:not-a-number")
	assert.Error(t, err)

	generation, seq, err := decodeCursor("gen:5")
	require.NoError(t, err)
	assert.Equal(t, "gen", generation)
	assert.Equal(t, uint64(5), seq)
}

func TestApplyReadFilterClampsScannedToTheScanCap(t *testing.T) {
	result := ReadWindowResult{}
	candidates := []Message{{Seq: 1}, {Seq: 2}, {Seq: 3}}

	out, err := (&ClientsStruct{}).applyReadFilter(result, candidates, ReadWindowRequest{Scan: 2})
	require.NoError(t, err)

	assert.Equal(t, 2, out.Scanned)
	assert.True(t, out.Truncated)
}
