package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/logdyhq/logdy-core/sources"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeSources is a SourcesLogs test double.
type fakeSources struct {
	detections   []sources.Detection
	attached     map[string]*sources.AttachmentInfo
	attachErr    map[string]string
	attachCalls  []string
	detachCalls  []string
	loadProgress sources.LoadProgress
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

func (f *fakeSources) AttachItems(source string, ids []string, follow bool) (*sources.AttachmentInfo, error) {
	f.attachCalls = append(f.attachCalls, source+":"+strings.Join(ids, ","))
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

// The sample endpoint reads the first lines of every picked file in one
// call — the wizard merges the fields and shows their file presence — but
// only for items the detection offers: it is not a file reader.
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
