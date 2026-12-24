package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The link an agent sends: the query, a window around the record and the
// record's seq, on this server's own origin — the parameters the UI reads on
// load (q, from, to, record).
func TestUILinkBuildsTheViewURL(t *testing.T) {
	config := &Config{HttpPathPrefix: "/", ServerIp: "127.0.0.1"}
	f := newReadApiFixture(t, 100, 0)
	f.ingestJSON(t, 10)

	_, page := f.records(t, "limit=1")
	require.NotEmpty(t, page.Items)
	seq := page.Items[0].Seq
	recordTs := page.Items[0].Ts

	link := func(t *testing.T, target string) uiLinkResponse {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Host = "localhost:8080"
		recorder := httptest.NewRecorder()
		readApiMiddleware(config, handleV1UILink(config, f.clients))(recorder, req)
		require.Equal(t, http.StatusOK, recorder.Code)

		var out uiLinkResponse
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &out))

		return out
	}

	query := fmt.Sprintf(`/api/v1/ui-link?q=%s&record=%d`, url.QueryEscape(`level == "error"`), seq)
	out := link(t, query)

	parsed, err := url.Parse(out.URL)
	require.NoError(t, err)
	assert.Equal(t, "http", parsed.Scheme)
	assert.Equal(t, "localhost:8080", parsed.Host)
	assert.Equal(t, "/", parsed.Path, "the UI root")
	assert.Equal(t, `level == "error"`, parsed.Query().Get("q"))
	assert.Equal(t, strconv.FormatUint(seq, 10), parsed.Query().Get("record"))

	from, _ := strconv.ParseInt(parsed.Query().Get("from"), 10, 64)
	to, _ := strconv.ParseInt(parsed.Query().Get("to"), 10, 64)
	assert.Equal(t, int64(uiRecordWindowMs*2), to-from, "a window around the record")
	assert.Equal(t, recordTs, from+uiRecordWindowMs, "centred on the record's own timestamp")

	// an explicit window wins over the record's own time
	out = link(t, fmt.Sprintf("/api/v1/ui-link?from=1000&to=2000&record=%d", seq))
	parsed, _ = url.Parse(out.URL)
	assert.Equal(t, "1000", parsed.Query().Get("from"))
	assert.Equal(t, "2000", parsed.Query().Get("to"))

	// the UI path prefix is part of the link
	prefixed := &Config{HttpPathPrefix: "/logdy/", ServerIp: "127.0.0.1"}
	req := httptest.NewRequest(http.MethodGet, "/logdy/api/v1/ui-link?q=x", nil)
	req.Host = "localhost:8080"
	recorder := httptest.NewRecorder()
	handleV1UILink(prefixed, f.clients)(recorder, req)
	var linked uiLinkResponse
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &linked))
	assert.Contains(t, linked.URL, "http://localhost:8080/logdy/?q=x")

	// a record that is not a number is a bad request, not a link to nowhere
	req = httptest.NewRequest(http.MethodGet, "/api/v1/ui-link?record=nope", nil)
	req.Host = "localhost:8080"
	recorder = httptest.NewRecorder()
	handleV1UILink(config, f.clients)(recorder, req)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}
