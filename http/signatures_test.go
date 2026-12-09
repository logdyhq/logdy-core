package http

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	. "github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/signatures"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (f *readApiFixture) signatures(t *testing.T, query string) (*httptest.ResponseRecorder, signaturesResponse) {
	t.Helper()

	values, err := url.ParseQuery(query)
	require.NoError(t, err)

	handler := readApiMiddleware(f.config, handleV1Signatures(f.config, f.clients))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/signatures?"+values.Encode(), nil)
	recorder := httptest.NewRecorder()
	handler(recorder, req)

	var body signaturesResponse
	if recorder.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	}

	return recorder, body
}

// ingestFailureModes writes records that differ only in their variable parts.
func (f *readApiFixture) ingestFailureModes(t *testing.T, refused int, cacheMiss int, diskFull int) {
	t.Helper()

	seq := uint64(0)
	write := func(line string) {
		seq++
		f.ch <- Message{
			Id:          fmt.Sprint(seq),
			Content:     line,
			JsonContent: []byte(line),
			IsJson:      true,
			Mtype:       MessageTypeStdout,
			Ts:          1700000000000 + int64(seq),
		}
	}

	for i := 0; i < refused; i++ {
		write(fmt.Sprintf(`{"level":"error","msg":"db connection refused","host":"10.0.0.%d"}`, i%250))
	}
	for i := 0; i < cacheMiss; i++ {
		write(fmt.Sprintf(`{"level":"warn","msg":"cache miss for key %d"}`, i))
	}
	for i := 0; i < diskFull; i++ {
		write(fmt.Sprintf(`{"level":"error","msg":"disk full on /dev/sda%d"}`, i))
	}

	waitForTotal(t, f.clients, seq)
}

func TestV1SignaturesGroupsByShape(t *testing.T) {
	f := newReadApiFixture(t, 10_000, 0)
	f.ingestFailureModes(t, 40, 15, 5)

	recorder, body := f.signatures(t, "")
	require.Equal(t, http.StatusOK, recorder.Code)

	require.Len(t, body.Signatures, 3)
	assert.Equal(t, 40, body.Signatures[0].Count)
	assert.Equal(t, "db connection refused", body.Signatures[0].Pattern)
	assert.Equal(t, "error", body.Signatures[0].Level)
	assert.Equal(t, 15, body.Signatures[1].Count)
	assert.Equal(t, "cache miss for key <num>", body.Signatures[1].Pattern)
	assert.Equal(t, 5, body.Signatures[2].Count)

	for _, sig := range body.Signatures {
		assert.Len(t, sig.Hash, 16)
		assert.NotZero(t, sig.SampleSeq)
		assert.GreaterOrEqual(t, sig.LastSeq, sig.FirstSeq)
		assert.LessOrEqual(t, sig.LastSeq, uint64(60))
	}

	assert.Equal(t, 60, body.Window.Scanned)
	assert.Equal(t, uint64(1), body.Window.FromSeq)
	assert.Equal(t, uint64(60), body.Window.ToSeq)
}

func TestV1SignaturesHonoursTheQuery(t *testing.T) {
	f := newReadApiFixture(t, 10_000, 0)
	f.ingestFailureModes(t, 10, 10, 10)

	_, body := f.signatures(t, `q=data.level == "error"`)

	require.Len(t, body.Signatures, 2)
	assert.Equal(t, 20, body.Window.Scanned, "only the matching records are grouped")
	for _, sig := range body.Signatures {
		assert.Equal(t, "error", sig.Level)
	}
}

func TestV1SignaturesLimit(t *testing.T) {
	f := newReadApiFixture(t, 10_000, 0)
	f.ingestFailureModes(t, 3, 3, 3)

	_, body := f.signatures(t, "limit=2")

	assert.Equal(t, 2, body.Returned)
	assert.Len(t, body.Signatures, 2)
}

func TestV1SignaturesContext(t *testing.T) {
	f := newReadApiFixture(t, 10_000, 0)
	f.ingestFailureModes(t, 2, 2, 2)

	_, body := f.signatures(t, "context=1")

	require.Len(t, body.Signatures, 3)
	for _, sig := range body.Signatures {
		assert.NotEmpty(t, sig.Context, "every sample has a neighbour in this window")
		assert.LessOrEqual(t, len(sig.Context), 2, "one neighbour on each side at most")
	}

	// the middle signature has a record on both sides
	for _, sig := range body.Signatures {
		if sig.SampleSeq == 3 {
			assert.Len(t, sig.Context, 2)
			assert.Equal(t, uint64(2), sig.Context[0].Seq)
			assert.Equal(t, uint64(4), sig.Context[1].Seq)
		}
	}
}

func TestV1SignaturesHashesAreStableAcrossCalls(t *testing.T) {
	f := newReadApiFixture(t, 10_000, 0)
	f.ingestFailureModes(t, 5, 5, 5)

	_, first := f.signatures(t, "")
	_, second := f.signatures(t, "")

	require.Equal(t, len(first.Signatures), len(second.Signatures))
	for i := range first.Signatures {
		assert.Equal(t, first.Signatures[i].Hash, second.Signatures[i].Hash)
	}
}

func TestV1SignaturesRejectsBadParameters(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)
	f.ingestFailureModes(t, 1, 1, 1)

	for _, query := range []string{"limit=0", "scan=0", "context=-1"} {
		recorder, _ := f.signatures(t, query)
		assert.Equal(t, http.StatusBadRequest, recorder.Code, "query %q", query)
	}
}

func TestV1SignaturesRejectsStaleGeneration(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)
	f.ingestFailureModes(t, 1, 1, 1)

	recorder, _ := f.signatures(t, "cursor=oldprocess:1")

	assert.Equal(t, http.StatusConflict, recorder.Code)
}

func TestV1SignaturesSampleShape(t *testing.T) {
	f := newReadApiFixture(t, 100, 0)
	f.ingestFailureModes(t, 2, 0, 0)

	_, body := f.signatures(t, "")

	require.Len(t, body.Signatures, 1)
	sample := body.Signatures[0].SampleItem
	assert.NotZero(t, sample.Seq)
	assert.NotEmpty(t, sample.Content)
	assert.NotZero(t, sample.Ts)
}

func TestSignatureNormalisationIsOrderSensitive(t *testing.T) {
	// Guard the mask order: an address must not become <num>.<num>.<num>.<num>.
	assert.Equal(t, "from <ip>", signatures.Normalize("from 192.168.1.20"))
	assert.Equal(t, "took <num>ms", signatures.Normalize("took 250ms"))
	assert.Equal(t, "for <num>s", signatures.Normalize("for 1.5s"))
}
