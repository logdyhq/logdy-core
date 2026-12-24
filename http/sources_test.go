package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/sources"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeSources is a SourcesLogs test double.
type fakeSources struct {
	tailLineCalls []int64
	detections    []sources.Detection
	attached      map[string]*sources.AttachmentInfo
	attachErr     map[string]string
	attachCalls   []string
	followCalls   []bool
	detachCalls   []string
	loadProgress  sources.LoadProgress
}

func newFakeSources() *fakeSources {
	return &fakeSources{
		detections: []sources.Detection{
			{Source: "nginx", Matched: true, Readable: true, Candidates: []string{"/var/log/nginx/access.log"}},
			{Source: "pm2", Matched: true, Readable: false, Hint: "found but not readable"},
		},
		attached:  map[string]*sources.AttachmentInfo{},
		attachErr: map[string]string{},
	}
}

func (f *fakeSources) Detect() []sources.Detection { return f.detections }

func (f *fakeSources) LoadProgress() sources.LoadProgress {
	return f.loadProgress
}

func (f *fakeSources) FieldStats(source, item string) sources.FieldStats {
	return sources.FieldStats{
		Records: 2,
		Fields: []sources.FieldStat{
			{Path: "timestamp", Count: 2, Kind: "text", Samples: []string{"2026-12-11T20:42:05.311Z"}, Distinct: 2},
			{Path: "context.operationName", Count: 1, Kind: "text", Samples: []string{"updateOne"}, Distinct: 1},
		},
	}
}

func (f *fakeSources) AttachWithOptions(source string, ids []string, opts sources.AttachOptions) (*sources.AttachmentInfo, error) {
	f.attachCalls = append(f.attachCalls, source+":"+strings.Join(ids, ","))
	f.tailLineCalls = append(f.tailLineCalls, opts.TailLines)
	f.followCalls = append(f.followCalls, opts.Follow)
	if msg, ok := f.attachErr[source]; ok {
		return nil, errorsNew(msg)
	}
	info := &sources.AttachmentInfo{Source: source, Items: ids}
	f.attached[source] = info
	return info, nil
}

func (f *fakeSources) AttachItems(source string, ids []string, follow bool) (*sources.AttachmentInfo, error) {
	f.attachCalls = append(f.attachCalls, source+":"+strings.Join(ids, ","))
	f.followCalls = append(f.followCalls, follow)
	if msg, ok := f.attachErr[source]; ok {
		return nil, errorsNew(msg)
	}
	info := &sources.AttachmentInfo{Source: source, Items: ids}
	f.attached[source] = info
	return info, nil
}

func (f *fakeSources) Attach(source string) (*sources.AttachmentInfo, error) {
	f.attachCalls = append(f.attachCalls, source)
	if msg, ok := f.attachErr[source]; ok {
		return nil, errorsNew(msg)
	}
	if _, exists := f.attached[source]; exists {
		return nil, errorsNew("already attached")
	}
	info := &sources.AttachmentInfo{Source: source}
	f.attached[source] = info
	return info, nil
}

func (f *fakeSources) Detach(source string) bool {
	f.detachCalls = append(f.detachCalls, source)
	_, ok := f.attached[source]
	delete(f.attached, source)
	return ok
}

func (f *fakeSources) DetachAll() {
	for source := range f.attached {
		f.Detach(source)
	}
}

func (f *fakeSources) Attachments() []sources.AttachmentInfo {
	out := []sources.AttachmentInfo{}
	for _, a := range f.attached {
		out = append(out, *a)
	}
	return out
}

func errorsNew(msg string) error { return &strErr{msg} }

type strErr struct{ msg string }

func (e *strErr) Error() string { return e.msg }

func TestSourcesList(t *testing.T) {
	fake := newFakeSources()

	rec := httptest.NewRecorder()
	handleSourcesList(fake, "")(rec, httptest.NewRequest(http.MethodGet, "/api/sources", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	var resp sourcesResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.Len(t, resp.Detections, 2)
	assert.Equal(t, "found but not readable", resp.Detections[1].Hint)
}

func TestSourcesListDisabled(t *testing.T) {
	rec := httptest.NewRecorder()
	handleSourcesList(nil, "")(rec, httptest.NewRequest(http.MethodGet, "/api/sources", nil))
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, rec.Body.String(), "logdy service")
}

func TestSourcesAttach(t *testing.T) {
	fake := newFakeSources()
	fake.attachErr["broken"] = "resolved no log paths"

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"sources":["nginx","broken","nginx"]}`)
	handleSourcesAttach(fake, "")(rec, httptest.NewRequest(http.MethodPost, "/api/sources/attach", body))
	require.Equal(t, http.StatusOK, rec.Code)

	// One bad name must not fail the request: the outcome is per source.
	assert.Equal(t, []string{"nginx", "broken", "nginx"}, fake.attachCalls)
	assert.Contains(t, rec.Body.String(), "resolved no log paths")
	assert.Contains(t, rec.Body.String(), `"attached"`)
}

func TestSourcesAttachValidation(t *testing.T) {
	fake := newFakeSources()

	rec := httptest.NewRecorder()
	handleSourcesAttach(fake, "")(rec, httptest.NewRequest(http.MethodPost, "/api/sources/attach", strings.NewReader(`{}`)))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "nothing to attach")

	rec = httptest.NewRecorder()
	handleSourcesAttach(fake, "")(rec, httptest.NewRequest(http.MethodPost, "/api/sources/attach", strings.NewReader(`not-json`)))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestSourcesDetach(t *testing.T) {
	fake := newFakeSources()
	_, err := fake.Attach("nginx")
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	handleSourcesDetach(fake, "")(rec, httptest.NewRequest(http.MethodPost, "/api/sources/detach", strings.NewReader(`{"source":"nginx"}`)))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"nginx"}, fake.detachCalls)
	assert.Contains(t, rec.Body.String(), `"detached":true`)

	rec = httptest.NewRecorder()
	handleSourcesDetach(fake, "")(rec, httptest.NewRequest(http.MethodPost, "/api/sources/detach", strings.NewReader(`{}`)))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestSourcesRequirePassword(t *testing.T) {
	fake := newFakeSources()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/sources?password=wrong", nil)
	handleSourcesList(fake, "secret")(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/sources?password=secret", nil)
	handleSourcesList(fake, "secret")(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
}

// A source with picked items attaches restricted to them; a source without
// picks attaches whole (unchanged behaviour).
func TestSourcesAttachPickedItems(t *testing.T) {
	fake := newFakeSources()

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"sources":["nginx","pm2"],"items":{"nginx":["/var/log/nginx/access.log"]}}`)
	handleSourcesAttach(fake, "")(rec, httptest.NewRequest(http.MethodPost, "/api/sources/attach", body))
	require.Equal(t, http.StatusOK, rec.Code)

	assert.Equal(t, []string{"nginx:/var/log/nginx/access.log", "pm2"}, fake.attachCalls,
		"the picked source is item-restricted, the unpicked one loads whole")
	assert.Contains(t, rec.Body.String(), "/var/log/nginx/access.log")
}

// The field inventory endpoint reports the map of parsed fields with stats.
func TestSourcesFields(t *testing.T) {
	fake := newFakeSources()

	rec := httptest.NewRecorder()
	handleSourcesFields(fake, "")(rec, httptest.NewRequest(http.MethodGet, "/api/sources/fields?source=pm2&item=/x/a.log", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	var stats sources.FieldStats
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &stats))
	require.Len(t, stats.Fields, 2)
	assert.Equal(t, "timestamp", stats.Fields[0].Path)

	rec = httptest.NewRecorder()
	handleSourcesFields(fake, "")(rec, httptest.NewRequest(http.MethodGet, "/api/sources/fields", nil))
	assert.Equal(t, http.StatusBadRequest, rec.Code, "source is required")
}

// Source loading is one of the heavy operations: the scan-status map carries
// its aggregate progress alongside the reads.
func TestScanStatusReportsSourceLoading(t *testing.T) {
	fake := newFakeSources()
	fake.loadProgress = sources.LoadProgress{Lines: 15_000, Total: 23_000, Loading: true}

	rec := httptest.NewRecorder()
	handleV1ScanStatus(&ClientsStruct{}, fake)(rec, httptest.NewRequest(http.MethodGet, "/api/v1/scan-status", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	var ops map[string]ScanStatus
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &ops))
	load := ops["sources"]
	assert.True(t, load.Running)
	assert.Equal(t, int64(15_000), load.Scanned)
	assert.Equal(t, int64(23_000), load.Total)
}

// The sample endpoint reads lines from every picked file in one call — the
// wizard merges the fields and shows their file presence — but only for items
// the detection offers: it is not a file reader.
func TestSourcesSample(t *testing.T) {
	fake := newFakeSources()
	dir := t.TempDir()
	file := filepath.Join(dir, "app.log")
	other := filepath.Join(dir, "other.log")
	require.NoError(t, os.WriteFile(file, []byte(`{"message":"hello","context":{"duration":3}}`+"\n"), 0644))
	require.NoError(t, os.WriteFile(other, []byte("plain text, no json\n"), 0644))
	fake.detections = []sources.Detection{{
		Source:  "pm2",
		Matched: true,
		Items: []sources.Item{
			{ID: file, Kind: "file", Label: "app.log"},
			{ID: other, Kind: "file", Label: "other.log"},
		},
	}}

	rec := httptest.NewRecorder()
	handleSourcesSample(fake, "")(rec, httptest.NewRequest(http.MethodGet,
		"/api/sources/sample?source=pm2&item="+url.QueryEscape(file)+
			"&item="+url.QueryEscape(other)+"&item="+url.QueryEscape("/etc/passwd")+"&lines=5", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var out struct {
		Samples []struct {
			Item   string                `json:"item"`
			Lines  []string              `json:"lines"`
			Fields []sources.FieldSample `json:"fields"`
			Error  string                `json:"error"`
		} `json:"samples"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Len(t, out.Samples, 3)

	assert.Equal(t, file, out.Samples[0].Item)
	assert.NotEmpty(t, out.Samples[0].Lines)
	byPath := map[string]sources.FieldSample{}
	for _, f := range out.Samples[0].Fields {
		byPath[f.Path] = f
	}
	assert.Equal(t, "number", byPath["context.duration"].Kind)

	// a plain-text file samples fine and simply has no fields
	assert.Empty(t, out.Samples[1].Fields)
	assert.Empty(t, out.Samples[1].Error)

	// an item the detection does not know is refused, per item
	assert.Contains(t, out.Samples[2].Error, "not part of the detected")
}

// Every sources handler answers the same way to a wrong method, a missing
// registry and a missing or wrong UI password.
func TestSourcesHandlersMethodRegistryAndPassword(t *testing.T) {
	type handlerFunc func(SourcesLogs, string) func(http.ResponseWriter, *http.Request)
	cases := []struct {
		name    string
		handler handlerFunc
		method  string
		path    string
		body    string
	}{
		{"list", handleSourcesList, http.MethodGet, "/api/sources", ""},
		{"attach", handleSourcesAttach, http.MethodPost, "/api/sources/attach", `{"sources":["nginx"]}`},
		{"detach", handleSourcesDetach, http.MethodPost, "/api/sources/detach", `{"source":"nginx"}`},
		{"fields", handleSourcesFields, http.MethodGet, "/api/sources/fields?source=pm2", ""},
		{"sample", handleSourcesSample, http.MethodGet, "/api/sources/sample?source=pm2&item=/tmp/x.log", ""},
	}
	wrongMethod := map[string]string{
		"list": http.MethodPost, "attach": http.MethodGet, "detach": http.MethodGet,
		"fields": http.MethodPost, "sample": http.MethodPost,
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeSources()

			// a wrong method is refused once the password is fine
			recorder := httptest.NewRecorder()
			tc.handler(fake, "")(recorder, httptest.NewRequest(wrongMethod[tc.name], tc.path, strings.NewReader(tc.body)))
			assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)

			// no native sources: the registry is nil
			recorder = httptest.NewRecorder()
			tc.handler(nil, "")(recorder, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
			assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
			assert.Contains(t, recorder.Body.String(), "logdy service")

			// no password and a wrong password are both refused
			recorder = httptest.NewRecorder()
			tc.handler(fake, "secret")(recorder, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
			assert.Equal(t, http.StatusForbidden, recorder.Code)

			recorder = httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			query := req.URL.Query()
			query.Set("password", "wrong")
			req.URL.RawQuery = query.Encode()
			tc.handler(fake, "secret")(recorder, req)
			assert.Equal(t, http.StatusForbidden, recorder.Code)

			// the right password reaches the handler
			recorder = httptest.NewRecorder()
			req = httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			query = req.URL.Query()
			query.Set("password", "secret")
			req.URL.RawQuery = query.Encode()
			tc.handler(fake, "secret")(recorder, req)
			assert.Equal(t, http.StatusOK, recorder.Code)
		})
	}
}

// reset:true starts from scratch — everything attached is detached and the
// buffer cleared — and follow:false loads a snapshot that stops.
func TestSourcesAttachResetClearsTheBuffer(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)
	f.ingestText(t, 1)

	previous := Clients
	Clients = f.clients
	t.Cleanup(func() { Clients = previous })

	fake := newFakeSources()
	_, err := fake.Attach("old")
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	body := strings.NewReader(`{"sources":["nginx"],"reset":true,"follow":false}`)
	handleSourcesAttach(fake, "")(recorder, httptest.NewRequest(http.MethodPost, "/api/sources/attach", body))
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	assert.Contains(t, fake.detachCalls, "old", "reset detaches what was attached")
	assert.Equal(t, 0, f.clients.Window().Count, "reset clears the buffer")
	assert.Equal(t, []bool{false}, fake.followCalls, "a snapshot attaches with follow=false")
	assert.Contains(t, fake.attachCalls, "nginx:")
	_, oldStillThere := fake.attached["old"]
	assert.False(t, oldStillThere)
	_, attached := fake.attached["nginx"]
	assert.True(t, attached)
}

// An item id the source's detection does not list is a per-source error; the
// other sources in the same request still attach.
func TestSourcesAttachReportsPerItemErrors(t *testing.T) {
	fake := newFakeSources()
	fake.attachErr["nginx"] = `unknown item "/etc/passwd" for source "nginx"`

	recorder := httptest.NewRecorder()
	body := strings.NewReader(`{"sources":["nginx","pm2"],"items":{"nginx":["/etc/passwd"]}}`)
	handleSourcesAttach(fake, "")(recorder, httptest.NewRequest(http.MethodPost, "/api/sources/attach", body))
	require.Equal(t, http.StatusOK, recorder.Code)

	var out struct {
		Results []struct {
			Source   string                  `json:"source"`
			Attached *sources.AttachmentInfo `json:"attached"`
			Error    string                  `json:"error"`
		} `json:"results"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &out))
	require.Len(t, out.Results, 2)
	assert.Equal(t, "nginx", out.Results[0].Source)
	assert.Contains(t, out.Results[0].Error, "unknown item")
	assert.Nil(t, out.Results[0].Attached)
	assert.Equal(t, "pm2", out.Results[1].Source)
	assert.Empty(t, out.Results[1].Error)
	assert.NotNil(t, out.Results[1].Attached)
}

// A file the detection lists but that cannot be read is reported for that
// item only: the readable files still describe their schema. Items of another
// source, or of a non-file kind, are ignored.
func TestSourcesSampleReportsUnreadableItems(t *testing.T) {
	fake := newFakeSources()
	dir := t.TempDir()
	readable := filepath.Join(dir, "ok.log")
	missing := filepath.Join(dir, "missing.log")
	require.NoError(t, os.WriteFile(readable, []byte(`{"message":"hello"}`+"\n"), 0o644))

	fake.detections = []sources.Detection{
		{
			Source: "pm2",
			Items: []sources.Item{
				{ID: readable, Kind: "file", Label: "ok.log"},
				{ID: missing, Kind: "file", Label: "missing.log"},
				{ID: "pm2.service", Kind: "unit", Label: "pm2.service"},
			},
		},
		{
			Source: "nginx",
			Items:  []sources.Item{{ID: readable, Kind: "file", Label: "ok.log"}},
		},
	}

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet,
		"/api/sources/sample?source=pm2&item="+url.QueryEscape(readable)+
			"&item="+url.QueryEscape(missing), nil)
	handleSourcesSample(fake, "")(recorder, request)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())

	var out struct {
		Samples []struct {
			Item   string                `json:"item"`
			Lines  []string              `json:"lines"`
			Fields []sources.FieldSample `json:"fields"`
			Error  string                `json:"error"`
		} `json:"samples"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &out))
	require.Len(t, out.Samples, 2)

	assert.Equal(t, readable, out.Samples[0].Item)
	assert.NotEmpty(t, out.Samples[0].Lines)
	assert.Empty(t, out.Samples[0].Error)

	assert.Equal(t, missing, out.Samples[1].Item)
	assert.NotEmpty(t, out.Samples[1].Error, "an unreadable item is reported, not fatal")
	assert.Empty(t, out.Samples[1].Lines)
}

func TestSourcesSampleRequiresSourceAndItem(t *testing.T) {
	fake := newFakeSources()
	for _, path := range []string{
		"/api/sources/sample",
		"/api/sources/sample?source=pm2",
		"/api/sources/sample?item=/tmp/x.log",
	} {
		recorder := httptest.NewRecorder()
		handleSourcesSample(fake, "")(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusBadRequest, recorder.Code, path)
	}
}

func TestSourcesDetachRejectsABrokenBody(t *testing.T) {
	fake := newFakeSources()

	recorder := httptest.NewRecorder()
	handleSourcesDetach(fake, "")(recorder, httptest.NewRequest(http.MethodPost, "/api/sources/detach", strings.NewReader("not-json")))
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Empty(t, fake.detachCalls)
}

// Detaching removes the source's records from the buffer; the response says
// how many rows that was.
func TestSourcesDetachPurgesTheSourcesRows(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)
	base := int64(1700000000000)
	for i := 0; i < 6; i++ {
		origin := &MessageOrigin{Source: "pm2"}
		if i%2 == 0 {
			origin = &MessageOrigin{Source: "nginx"}
		}
		f.ch <- Message{
			Id:      fmt.Sprint(i),
			Content: "line",
			Mtype:   MessageTypeStdout,
			Ts:      base + int64(i)*1000,
			Origin:  origin,
		}
	}
	waitForTotal(t, f.clients, 6)

	previous := Clients
	Clients = f.clients
	t.Cleanup(func() { Clients = previous })

	fake := newFakeSources()
	_, err := fake.Attach("nginx")
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	handleSourcesDetach(fake, "")(recorder, httptest.NewRequest(http.MethodPost, "/api/sources/detach", strings.NewReader(`{"source":"nginx"}`)))
	require.Equal(t, http.StatusOK, recorder.Code)

	var out struct {
		Detached bool `json:"detached"`
		Removed  int  `json:"removed"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &out))
	assert.True(t, out.Detached)
	assert.Equal(t, 3, out.Removed)
	assert.Equal(t, 3, f.clients.Window().Count, "the source's lines left the buffer")
}

// tail_lines rides the attach body to the source manager: the load starts at
// the last N lines of each existing file (issue #93).
func TestSourcesAttachTailLines(t *testing.T) {
	fake := newFakeSources()

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"sources":["nginx"],"tail_lines":3}`)
	handleSourcesAttach(fake, "")(rec, httptest.NewRequest(http.MethodPost, "/api/sources/attach", body))
	require.Equal(t, http.StatusOK, rec.Code)

	require.Len(t, fake.tailLineCalls, 1)
	assert.Equal(t, int64(3), fake.tailLineCalls[0])

	// a plain attach keeps meaning "the whole file"
	fake = newFakeSources()
	rec = httptest.NewRecorder()
	handleSourcesAttach(fake, "")(rec, httptest.NewRequest(http.MethodPost, "/api/sources/attach", strings.NewReader(`{"sources":["nginx"]}`)))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, fake.tailLineCalls, "no tail_lines: the whole-source attach path")
}
