package http

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"

	"github.com/logdyhq/logdy-core/columns"
	. "github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type readApiFixture struct {
	clients *ClientsStruct
	config  *Config
	cols    *columns.Loader
	ch      chan Message
}

func newReadApiFixture(t testing.TB, maxCount int64, maxBytes int64) *readApiFixture {
	t.Helper()

	t.Setenv("LOGDY_BUFFER_SIZE", "")

	ch := make(chan Message, 4096)
	clients := NewClientsWithBuffer(ch, maxCount, maxBytes)

	return &readApiFixture{
		clients: clients,
		cols:    columns.NewLoader(""),
		ch:      ch,
		config: &Config{
			ServerIp:        "127.0.0.1",
			MaxMessageCount: maxCount,
			BufferBytes:     maxBytes,
		},
	}
}

// ingestJSON buffers n JSON records with alternating levels.
func (f *readApiFixture) ingestJSON(t *testing.T, n int) {
	t.Helper()

	for i := 0; i < n; i++ {
		level := "info"
		if i%2 == 0 {
			level = "error"
		}
		line := fmt.Sprintf(`{"level":%q,"n":%d}`, level, i)
		f.ch <- Message{
			Id:          strconv.Itoa(i),
			Content:     line,
			JsonContent: []byte(line),
			IsJson:      true,
			Mtype:       MessageTypeStdout,
			Ts:          1700000000000 + int64(i),
		}
	}

	waitForTotal(t, f.clients, uint64(n))
}

func (f *readApiFixture) ingestText(t *testing.T, n int) {
	t.Helper()

	for i := 0; i < n; i++ {
		f.ch <- Message{Id: strconv.Itoa(i), Content: fmt.Sprintf("plain line %d", i)}
	}

	waitForTotal(t, f.clients, uint64(n))
}

func (f *readApiFixture) records(t testing.TB, query string) (*httptest.ResponseRecorder, recordsResponse) {
	t.Helper()

	// Parse and re-encode so tests can write readable queries (with quotes and
	// spaces) instead of hand-escaped ones.
	values, err := url.ParseQuery(query)
	require.NoError(t, err)

	handler := readApiMiddleware(f.config, handleV1Records(f.config, f.clients, f.cols))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/records?"+values.Encode(), nil)
	recorder := httptest.NewRecorder()
	handler(recorder, req)

	var body recordsResponse
	if recorder.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	}

	return recorder, body
}

func (f *readApiFixture) meta(t *testing.T) (*httptest.ResponseRecorder, metaResponse) {
	t.Helper()

	handler := readApiMiddleware(f.config, handleV1Meta(f.config, f.clients, f.cols))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil)
	recorder := httptest.NewRecorder()
	handler(recorder, req)

	var body metaResponse
	if recorder.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	}

	return recorder, body
}

func seqs(items []recordItem) []uint64 {
	out := make([]uint64, len(items))
	for i, item := range items {
		out[i] = item.Seq
	}

	return out
}

func TestV1MetaReportsWindowAndLimits(t *testing.T) {
	f := newReadApiFixture(t, 1000, 1<<20)
	f.ingestJSON(t, 3)

	recorder, body := f.meta(t)
	require.Equal(t, http.StatusOK, recorder.Code)

	assert.NotEmpty(t, body.Generation)
	assert.Equal(t, uint64(1), body.FirstSeq)
	assert.Equal(t, uint64(3), body.LastSeq)
	assert.Equal(t, uint64(4), body.NextSeq)
	assert.Equal(t, 3, body.Records)
	assert.Greater(t, body.Bytes, int64(0))
	assert.Equal(t, int64(1000), body.RecordsLimit)
	assert.Equal(t, int64(1<<20), body.BytesLimit)
	assert.Equal(t, uint64(0), body.DroppedTotal)
	assert.Contains(t, body.Engine, "breser")
}

func TestV1RecordsTailByDefault(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.ingestJSON(t, 120)

	recorder, body := f.records(t, "")
	require.Equal(t, http.StatusOK, recorder.Code)

	require.Len(t, body.Items, DEFAULT_RECORDS_LIMIT)
	assert.Equal(t, uint64(71), body.Items[0].Seq)
	assert.Equal(t, uint64(120), body.Items[len(body.Items)-1].Seq)
	assert.Equal(t, 50, body.Returned)
	assert.Equal(t, 50, body.Scanned)
	assert.False(t, body.Truncated)
	assert.Equal(t, uint64(120), body.NextAfterSeq)
	assert.NotEmpty(t, body.NextCursor)
}

func TestV1RecordsPagesForward(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.ingestJSON(t, 120)

	recorder, body := f.records(t, "after_seq=100&limit=10")
	require.Equal(t, http.StatusOK, recorder.Code)

	assert.Equal(t, []uint64{101, 102, 103, 104, 105, 106, 107, 108, 109, 110}, seqs(body.Items))
	assert.Equal(t, uint64(0), body.Dropped)
	assert.Equal(t, uint64(110), body.NextAfterSeq)

	generation, seq, err := decodeCursor(body.NextCursor)
	require.NoError(t, err)
	assert.Equal(t, f.clients.Generation(), generation)
	assert.Equal(t, uint64(110), seq)

	// continuing with the returned cursor yields the next page
	_, next := f.records(t, "cursor="+body.NextCursor+"&limit=10")
	assert.Equal(t, []uint64{111, 112, 113, 114, 115, 116, 117, 118, 119, 120}, seqs(next.Items))
}

func TestV1RecordsReportsGap(t *testing.T) {
	f := newReadApiFixture(t, 50, 0)
	f.ingestJSON(t, 200)

	recorder, body := f.records(t, "after_seq=10&limit=5")
	require.Equal(t, http.StatusOK, recorder.Code)

	// 150 messages were evicted; the oldest retained one is seq 151.
	assert.Equal(t, uint64(151), body.FirstSeq)
	assert.Equal(t, uint64(200), body.LastSeq)
	assert.Equal(t, uint64(140), body.Dropped)
	assert.Equal(t, []uint64{151, 152, 153, 154, 155}, seqs(body.Items))
}

func TestV1RecordsRejectsStaleGeneration(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.ingestJSON(t, 5)

	recorder, _ := f.records(t, "cursor=oldprocessrun:3")

	require.Equal(t, http.StatusConflict, recorder.Code)

	var body map[string]string
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	assert.Equal(t, "process restarted", body["error"])
	assert.Equal(t, f.clients.Generation(), body["generation"])
}

func TestV1RecordsRejectsBadPagingParameters(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.ingestJSON(t, 5)

	for _, query := range []string{
		"cursor=notacursor",
		"after_seq=abc",
		"around_seq=abc",
		"limit=0",
		"bytes=-1",
		"scan=0",
		"after_seq=1&around_seq=2",
		"cursor=abc:1&after_seq=2",
	} {
		recorder, _ := f.records(t, query)
		assert.Equal(t, http.StatusBadRequest, recorder.Code, "query %q should be rejected", query)
	}
}

func TestV1RecordsAroundWindow(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.ingestJSON(t, 100)

	recorder, body := f.records(t, "around_seq=50&before=2&after=2")
	require.Equal(t, http.StatusOK, recorder.Code)

	assert.Equal(t, []uint64{48, 49, 50, 51, 52}, seqs(body.Items))
}

func TestV1RecordsQueryFiltersJSON(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.ingestJSON(t, 20)

	recorder, body := f.records(t, `q=data.level == "error"&limit=100`)
	require.Equal(t, http.StatusOK, recorder.Code)

	require.Len(t, body.Items, 10)
	for _, item := range body.Items {
		assert.Contains(t, item.Content, `"level":"error"`)
	}
	// every record was examined, because the limit was not reached
	assert.Equal(t, 20, body.Scanned)
	assert.False(t, body.Truncated)
}

func TestV1RecordsQueryFiltersTextWithRaw(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.ingestText(t, 6)
	f.ch <- Message{Content: "segfault while parsing payload"}
	waitForTotal(t, f.clients, 7)

	recorder, body := f.records(t, `q=raw includes "segfault"`)
	require.Equal(t, http.StatusOK, recorder.Code)

	require.Len(t, body.Items, 1)
	assert.Contains(t, body.Items[0].Content, "segfault")
}

func TestV1RecordsQueryErrorsAreClientErrors(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.ingestJSON(t, 5)

	// syntax error
	recorder, _ := f.records(t, `q=level ==`)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)

	// runtime error: @length on a missing field
	recorder, _ = f.records(t, `q=@length(data.nope) > 0`)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "error")
}

func TestV1RecordsByteCapBoundsThePage(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	line := strings.Repeat("a", 200)
	for i := 0; i < 50; i++ {
		f.ch <- Message{Id: strconv.Itoa(i), Content: line, JsonContent: []byte(`"` + line + `"`), IsJson: true}
	}
	waitForTotal(t, f.clients, 50)

	recorder, body := f.records(t, "bytes=1024&limit=500")
	require.Equal(t, http.StatusOK, recorder.Code)

	assert.Less(t, body.Returned, 50)
	assert.True(t, body.Truncated)
	for _, item := range body.Items {
		assert.LessOrEqual(t, len(item.Content), 200)
	}
}

func TestV1RecordsLimitIsClamped(t *testing.T) {
	f := newReadApiFixture(t, 2000, 0)
	f.ingestJSON(t, 1000)

	recorder, body := f.records(t, "limit=99999")
	require.Equal(t, http.StatusOK, recorder.Code)

	assert.Equal(t, MAX_RECORDS_LIMIT, body.Returned)
}

func TestV1RecordsScanCapAdvancesTheCursor(t *testing.T) {
	f := newReadApiFixture(t, 2000, 0)
	f.ingestJSON(t, 1000)

	// nothing matches, so only the scan cap can stop the read
	recorder, body := f.records(t, `after_seq=0&scan=100&q=data.level == "critical"`)
	require.Equal(t, http.StatusOK, recorder.Code)

	assert.Empty(t, body.Items)
	assert.Equal(t, 100, body.Scanned)
	assert.True(t, body.Truncated)
	assert.Equal(t, uint64(100), body.NextAfterSeq)
}

func TestV1RecordsEmptyBuffer(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	recorder, body := f.records(t, "")
	require.Equal(t, http.StatusOK, recorder.Code)

	assert.Empty(t, body.Items)
	assert.Equal(t, 0, body.Returned)
	assert.Empty(t, body.NextCursor)
	assert.NotEmpty(t, body.Generation)
}

func TestV1RecordsRejectsNonGet(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	handler := readApiMiddleware(f.config, handleV1Records(f.config, f.clients, f.cols))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/records", nil)
	recorder := httptest.NewRecorder()
	handler(recorder, req)

	assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
}

func TestV1RecordsIncludesJSONAndTimestamp(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.ingestJSON(t, 1)

	_, body := f.records(t, "")
	require.Len(t, body.Items, 1)

	item := body.Items[0]
	assert.Equal(t, int64(1700000000000), item.Ts)
	assert.Equal(t, "2023-11-14T22:13:20Z", item.TsISO)
	assert.JSONEq(t, `{"level":"error","n":0}`, string(item.JSON))
	assert.Equal(t, 1, item.Mtype)
}

// writeLayout points the fixture at a temporary layout file with one column.
func (f *readApiFixture) writeLayout(t *testing.T, tsHandler string) {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, columns.DEFAULT_CONFIG_FILE)

	body, err := json.Marshal(map[string]any{
		"name": "test layout",
		"columns": []map[string]any{
			{"id": "level", "name": "Level", "handlerTsCode": tsHandler},
		},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, body, 0o644))

	f.cols = columns.NewLoader(path)
}

func TestV1RecordsRenderLayoutColumns(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.writeLayout(t, `(line: Message): CellHandler => ({ text: line.json_content.level.toUpperCase() })`)
	f.ingestJSON(t, 4)

	recorder, body := f.records(t, "")
	require.Equal(t, http.StatusOK, recorder.Code)

	require.Len(t, body.Items, 4)
	require.NotNil(t, body.Items[3].Columns)
	// ingestJSON alternates: even indexes are errors, odd ones info
	assert.Equal(t, "INFO", body.Items[3].Columns["level"].Text)
	assert.Equal(t, "ERROR", body.Items[2].Columns["level"].Text)
}

func TestV1RecordsColumnsCanBeDisabled(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.writeLayout(t, `(line: Message): CellHandler => ({ text: "x" })`)
	f.ingestJSON(t, 2)

	_, body := f.records(t, "columns=0")
	require.Len(t, body.Items, 2)
	assert.Nil(t, body.Items[0].Columns)
}

func TestV1MetaListsLayoutColumns(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.writeLayout(t, `(line: Message): CellHandler => ({ text: "x" })`)

	_, body := f.meta(t)

	require.Len(t, body.Columns, 1)
	assert.Equal(t, columns.Column{ID: "level", Name: "Level"}, body.Columns[0])
	assert.Empty(t, body.ColumnsError)
}

func TestV1MetaReportsBrokenLayout(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)

	dir := t.TempDir()
	path := filepath.Join(dir, columns.DEFAULT_CONFIG_FILE)
	require.NoError(t, os.WriteFile(path, []byte(`{"columns": [`), 0o644))
	f.cols = columns.NewLoader(path)

	_, body := f.meta(t)

	assert.Empty(t, body.Columns)
	assert.NotEmpty(t, body.ColumnsError)
}

func TestReadApiAuth(t *testing.T) {
	t.Run("loopback without a key", func(t *testing.T) {
		f := newReadApiFixture(t, 100, 0)
		f.ingestJSON(t, 1)

		recorder, _ := f.records(t, "")
		assert.Equal(t, http.StatusOK, recorder.Code)
	})

	t.Run("non loopback without a key is refused", func(t *testing.T) {
		f := newReadApiFixture(t, 100, 0)
		f.config.ServerIp = "0.0.0.0"

		handler := readApiMiddleware(f.config, handleV1Records(f.config, f.clients, f.cols))
		req := httptest.NewRequest(http.MethodGet, "/api/v1/records", nil)
		recorder := httptest.NewRecorder()
		handler(recorder, req)

		assert.Equal(t, http.StatusForbidden, recorder.Code)
		assert.Contains(t, recorder.Body.String(), "--api-key")
	})

	t.Run("key configured", func(t *testing.T) {
		f := newReadApiFixture(t, 100, 0)
		f.ingestJSON(t, 1)
		f.config.ApiKey = "s3cret"

		handler := readApiMiddleware(f.config, handleV1Records(f.config, f.clients, f.cols))

		call := func(header string) int {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/records", nil)
			if header != "" {
				req.Header.Set(API_KEY_HEADER_NAME, header)
			}
			recorder := httptest.NewRecorder()
			handler(recorder, req)
			return recorder.Code
		}

		assert.Equal(t, http.StatusUnauthorized, call(""))
		assert.Equal(t, http.StatusUnauthorized, call("Bearer wrong"))
		assert.Equal(t, http.StatusOK, call("Bearer s3cret"))
	})
}

func TestReadApiIsRegisteredUnderTheUiPath(t *testing.T) {
	config := &Config{HttpPathPrefix: "/logdy/", ServerIp: "127.0.0.1"}
	normalizeHttpPathPrefix(config)

	mux := http.NewServeMux()
	HandleHttp(config, NewClientsWithBuffer(make(chan Message, 1), 10, 0), mux)

	for _, path := range []string{"/logdy/api/v1/meta", "/logdy/api/v1/records", "/logdy/api/v1/signatures"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, req)
		assert.Equal(t, http.StatusOK, recorder.Code, "path %s should be served", path)
	}
}

func TestEngineVersionReportsBreser(t *testing.T) {
	assert.Contains(t, engineVersion(), "breser")
}

// A bare field path has to work, not just the documented data. prefix: users
// (and the docs demo) write `level == "error"`, and silently matching nothing is
// the worst possible answer.
func TestV1RecordsQueryAcceptsBareFieldNames(t *testing.T) {
	f := newReadApiFixture(t, 1000, 0)
	f.ingestJSON(t, 20)

	for _, query := range []string{
		`q=level == "error"`,
		`q=data.level == "error"`,
	} {
		recorder, body := f.records(t, query+"&limit=100")
		require.Equal(t, http.StatusOK, recorder.Code, query)

		require.Len(t, body.Items, 10, "query %q should match the 10 error records", query)
	}
}

func TestQueryObjectExposesBothRoots(t *testing.T) {
	message := Message{Content: `{"level":"warn"}`, JsonContent: []byte(`{"level":"warn"}`), Ts: 5}

	object, err := queryObject(message)
	require.NoError(t, err)

	assert.Equal(t, "warn", object["level"])
	assert.Equal(t, map[string]any{"level": "warn"}, object["data"])
	assert.Equal(t, int64(5), object["ts"])
	assert.Equal(t, message.Content, object["raw"])
}

func TestQueryObjectReservedNamesWinOverLogFields(t *testing.T) {
	message := Message{
		Content:     "line",
		JsonContent: []byte(`{"raw":"log raw","ts":1,"data":"nested data"}`),
		Ts:          99,
	}

	object, err := queryObject(message)
	require.NoError(t, err)

	assert.Equal(t, "line", object["raw"], "the envelope raw wins over a log field named raw")
	assert.Equal(t, int64(99), object["ts"])
	assert.Equal(t, map[string]any{"raw": "log raw", "ts": float64(1), "data": "nested data"}, object["data"])
}

func TestQueryObjectWithANonObjectDocument(t *testing.T) {
	message := Message{Content: "[1,2]", JsonContent: []byte(`[1,2]`), Ts: 1}

	object, err := queryObject(message)
	require.NoError(t, err)

	assert.NotContains(t, object, "0", "array elements are not spread onto the object")
	assert.Equal(t, []any{float64(1), float64(2)}, object["data"])
}

func TestRecordsReportScanTime(t *testing.T) {
	f := newReadApiFixture(t, 0, 0)
	f.ingestJSON(t, 50)

	_, body := f.records(t, "")

	assert.Equal(t, 50, body.Scanned)
	assert.GreaterOrEqual(t, body.ElapsedMs, 0.0)
	// a 50 record read is not going to take a second
	assert.Less(t, body.ElapsedMs, 1000.0)
}

func TestRecordsPageForwardWithAfterSeq(t *testing.T) {
	f := newReadApiFixture(t, 0, 0)
	f.ingestJSON(t, 20)

	// the first page is the newest ten; the next ten are "newer" than seq 0
	_, first := f.records(t, "limit=10&after_seq=0")

	require.Len(t, first.Items, 10)
	assert.Equal(t, uint64(1), first.Items[0].Seq, "forward pages start right after the cursor")
	assert.True(t, first.HasMoreAfter, "there are more records towards now")

	_, rest := f.records(t, "limit=10&after_seq=10")

	require.Len(t, rest.Items, 10)
	assert.Equal(t, uint64(11), rest.Items[0].Seq)
	assert.False(t, rest.HasMoreAfter)
}

// facetsOf reads the dedicated endpoint, which describes the buffer rather than
// the page a client happens to be paging through.
func (f *readApiFixture) facetsOf(t testing.TB, params url.Values) (*httptest.ResponseRecorder, facetsResponse) {
	t.Helper()

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/facets?"+params.Encode(), nil)

	handleV1Facets(f.config, f.clients).ServeHTTP(recorder, request)

	var body facetsResponse
	if recorder.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	}

	return recorder, body
}

// countsOf flattens one facet into value -> count.
func countsOf(body facetsResponse, name string) map[string]int {
	counts := map[string]int{}
	for _, value := range body.Facets[name] {
		counts[value.Value] = value.Count
	}

	return counts
}

func TestFacetCountsCoverTheWholeBuffer(t *testing.T) {
	f := facetFixture(t, 300)

	recorder, body := f.facetsOf(t, url.Values{})

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, 300, body.FacetRecords, "every record in the buffer is counted")
	assert.Equal(t, map[string]int{"error": 150, "info": 150}, countsOf(body, "Level"))
}

func TestFacetCountsDoNotDependOnWhichPageWasRead(t *testing.T) {
	f := facetFixture(t, 300)

	_, whole := f.facetsOf(t, url.Values{})

	// read two pages, one after the other, the way scrolling does
	f.records(t, "limit=50")
	f.records(t, "limit=50&before_seq=251")

	_, again := f.facetsOf(t, url.Values{})

	assert.Equal(t, countsOf(whole, "Level"), countsOf(again, "Level"),
		"paging through the buffer must not change the counts")
	assert.Equal(t, whole.FacetRecords, again.FacetRecords)
}

func TestFacetCountsRespectTheQuery(t *testing.T) {
	f := facetFixture(t, 300)

	_, body := f.facetsOf(t, url.Values{"q": {`level == "error"`}})

	assert.Equal(t, 150, body.FacetRecords)
	assert.Equal(t, map[string]int{"error": 150}, countsOf(body, "Level"))
	// an unfiltered facet still describes the same matching records
	assert.Equal(t, map[string]int{"api": 75, "web": 75}, countsOf(body, "Service"))
}

func TestFacetCountsKeepTheSelectedGroupsSiblings(t *testing.T) {
	f := facetFixture(t, 300)

	_, body := f.facetsOf(t, url.Values{"facet": {"Level:error"}})

	assert.Equal(t, 150, body.FacetRecords)
	// the selected group keeps its sibling values (so another value of the
	// same group can be picked) …
	assert.Equal(t, map[string]int{"error": 150, "info": 150}, countsOf(body, "Level"))
	// … while the other groups narrow with the selection
	assert.Equal(t, map[string]int{"api": 75, "web": 75}, countsOf(body, "Service"))

	// a second value of the same group widens the other group back
	_, both := f.facetsOf(t, url.Values{"facet": {"Level:error", "Level:info"}})
	assert.Equal(t, 300, both.FacetRecords)
	assert.Equal(t, map[string]int{"api": 150, "web": 150}, countsOf(both, "Service"))

	// a second group narrows the first one, and keeps its own values
	_, groups := f.facetsOf(t, url.Values{"facet": {"Level:error", "Service:web"}})
	assert.Equal(t, 75, groups.FacetRecords)
	assert.Equal(t, map[string]int{"error": 75, "info": 75}, countsOf(groups, "Level"))
	assert.Equal(t, map[string]int{"api": 75, "web": 75}, countsOf(groups, "Service"))
}

func TestFacetCountsRejectABrokenQuery(t *testing.T) {
	f := facetFixture(t, 10)

	recorder, _ := f.facetsOf(t, url.Values{"q": {"level =="}})

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestFacetCountsRejectNonGet(t *testing.T) {
	f := facetFixture(t, 10)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/facets", nil)

	handleV1Facets(f.config, f.clients).ServeHTTP(recorder, request)

	assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
}

func TestFacetCountsRespectTheScanCap(t *testing.T) {
	f := facetFixture(t, 300)

	_, body := f.facetsOf(t, url.Values{"scan": {"50"}})

	assert.Equal(t, 50, body.Scanned)
	assert.LessOrEqual(t, body.FacetRecords, 50)
}

func TestFacetCountsRejectAnInvalidScan(t *testing.T) {
	f := facetFixture(t, 10)

	recorder, _ := f.facetsOf(t, url.Values{"scan": {"abc"}})

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestFacetCountsReportAFailingQuery(t *testing.T) {
	f := facetFixture(t, 3)

	// a record whose JSON cannot be parsed fails the query while it evaluates
	f.ch <- Message{
		Id:          "broken",
		Content:     `{broken`,
		JsonContent: []byte(`{broken`),
		IsJson:      true,
		Mtype:       MessageTypeStdout,
		Ts:          1700000001000,
	}
	waitForTotal(t, f.clients, 4)

	recorder, _ := f.facetsOf(t, url.Values{"q": {"n == 1"}})

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestRecordsEndpointNarrowsTheScanByTime(t *testing.T) {
	f := facetFixture(t, 300)

	// facetFixture stamps records one millisecond apart
	from := int64(1700000000000) + 100
	to := from + 49

	// a query (not just a limit) is what makes the read scan its candidates
	recorder, body := f.records(t, fmt.Sprintf(`limit=10&scan=200000&from=%d&to=%d&q=level+%%3D%%3D+%%22error%%22`, from, to))

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, 50, body.Scanned, "only the records in the window are examined")
	assert.Len(t, body.Items, 10)

	for _, item := range body.Items {
		assert.GreaterOrEqual(t, item.Ts, from)
		assert.LessOrEqual(t, item.Ts, to)
	}
}

func TestFacetCountsNarrowTheScanByTime(t *testing.T) {
	f := facetFixture(t, 300)

	from := int64(1700000000000) + 100
	to := from + 49

	_, body := f.facetsOf(t, url.Values{
		"from": {fmt.Sprint(from)},
		"to":   {fmt.Sprint(to)},
	})

	assert.Equal(t, 50, body.Scanned)
	assert.Equal(t, 50, body.FacetRecords)
}

func TestRecordsEndpointRejectsABrokenTimeBound(t *testing.T) {
	f := facetFixture(t, 10)

	recorder, _ := f.records(t, "from=abc")

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestFacetCountsRejectBrokenTimeBounds(t *testing.T) {
	f := facetFixture(t, 10)

	for _, params := range []url.Values{{"from": {"abc"}}, {"to": {"-5"}}} {
		recorder, _ := f.facetsOf(t, params)

		assert.Equal(t, http.StatusBadRequest, recorder.Code, "params %v", params)
	}
}

func TestQuerySeesWhichContainerALineCameFrom(t *testing.T) {
	msg := Message{
		Content:     `{"n":1}`,
		JsonContent: []byte(`{"n":1}`),
		IsJson:      true,
		Ts:          1700000000000,
		Origin: &MessageOrigin{
			Container:   "api",
			ContainerId: "3f5c1a",
		},
	}

	matches := func(query string) bool {
		t.Helper()

		filter, err := buildQueryFilter(query)
		require.NoError(t, err)
		require.NotNil(t, filter)

		ok, err := filter(msg)
		require.NoError(t, err)

		return ok
	}

	assert.True(t, matches(`origin.container == "api"`), "the container name is queryable")
	assert.True(t, matches(`origin.container_id == "3f5c1a"`), "and so is its id")
	assert.False(t, matches(`origin.container == "db"`))
	assert.False(t, matches(`origin.container == ""`))
}

func TestV1MetaRejectsNonGet(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)

	recorder := httptest.NewRecorder()
	handleV1Meta(f.config, f.clients, f.cols)(recorder, httptest.NewRequest(http.MethodPost, "/api/v1/meta", nil))

	assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
}

func TestV1BufferHandlerAuthMethodAndBody(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)

	cases := []struct {
		name   string
		method string
		path   string
		body   string
		want   int
	}{
		{"no password", http.MethodPost, "/api/v1/buffer", `{"records":5}`, http.StatusForbidden},
		{"wrong password", http.MethodPost, "/api/v1/buffer?password=wrong", `{"records":5}`, http.StatusForbidden},
		{"wrong method", http.MethodGet, "/api/v1/buffer?password=secret", "", http.StatusMethodNotAllowed},
		{"invalid body", http.MethodPost, "/api/v1/buffer?password=secret", "not-json", http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			handleV1Buffer(f.clients, "secret")(recorder,
				httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
			assert.Equal(t, tc.want, recorder.Code)
		})
	}

	recorder := httptest.NewRecorder()
	handleV1Buffer(f.clients, "secret")(recorder, httptest.NewRequest(http.MethodPost,
		"/api/v1/buffer?password=secret", strings.NewReader(`{"records":5,"bytes":4096}`)))
	require.Equal(t, http.StatusOK, recorder.Code)

	var limits map[string]int64
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &limits))
	assert.Equal(t, int64(5), limits["records_limit"])
	assert.Equal(t, int64(4096), limits["bytes_limit"])
}

func TestParseReadWindowRequestRejectsBadBoundsAndBeforeSeq(t *testing.T) {
	for _, query := range []string{"to=-1", "before_seq=abc", "before_seq=-2"} {
		values, err := url.ParseQuery(query)
		require.NoError(t, err)

		_, _, parseErr := parseReadWindowRequest(values)
		assert.Error(t, parseErr, "query %q should be rejected", query)
	}
}

func TestParseReadWindowRequestClampsAroundCounts(t *testing.T) {
	values, err := url.ParseQuery("around_seq=7&before=501&after=501")
	require.NoError(t, err)

	req, _, err := parseReadWindowRequest(values)
	require.NoError(t, err)
	require.NotNil(t, req.Around)
	assert.Equal(t, uint64(7), *req.Around)
	assert.Equal(t, MAX_RECORDS_LIMIT, req.Before)
	assert.Equal(t, MAX_RECORDS_LIMIT, req.AfterCount)
}

func TestSeqRangeFindsTheOldestAndNewest(t *testing.T) {
	oldest, newest := seqRange([]Message{{Seq: 5}, {Seq: 2}, {Seq: 9}, {Seq: 4}})
	assert.Equal(t, uint64(2), oldest)
	assert.Equal(t, uint64(9), newest)

	oldest, newest = seqRange(nil)
	assert.Equal(t, uint64(0), oldest)
	assert.Equal(t, uint64(0), newest)
}

func TestEngineVersionReportsTheBreserModuleVersion(t *testing.T) {
	previousRead := readBuildInfo
	previousSet := engineVersionSet
	previousText := engineVersionText
	t.Cleanup(func() {
		readBuildInfo = previousRead
		engineVersionSet = previousSet
		engineVersionText = previousText
	})

	engineVersionSet = false
	engineVersionText = ""
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Deps: []*debug.Module{
			{Path: "github.com/logdyhq/breser", Version: "v0.0.0-test"},
		}}, true
	}

	assert.Equal(t, "github.com/logdyhq/breser v0.0.0-test", engineVersion())
}

// A cancelled request stops a filtering scan: the filter is called per record,
// so an expensive query must not pin CPU until the scan budget is used up.
func TestWithRequestContextStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	filtered := withRequestContext(ctx, func(Message) (bool, error) {
		calls++
		return true, nil
	})

	ok, err := filtered(Message{})
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, 1, calls)

	cancel()
	ok, err = filtered(Message{})
	require.ErrorIs(t, err, context.Canceled)
	assert.False(t, ok)
	assert.Equal(t, 1, calls, "the cancelled context must short-circuit before the filter runs")

	assert.Nil(t, withRequestContext(ctx, nil), "a nil filter stays nil")
}
