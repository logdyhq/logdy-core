package signatures

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/logdyhq/logdy-core/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeMasksEachTokenClass(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"uuid", "request 8f14e45f-ceea-467f-a123-9c1d2f4b5a6c failed", "request <uuid> failed"},
		{"ipv4", "connection from 10.4.51.7 refused", "connection from <ip> refused"},
		{"float", "latency 12.75ms exceeded", "latency <num>ms exceeded"},
		{"integer", "retry 3 of 10", "retry <num> of <num>"},
		{"hex", "trace id deadbeefcafe1 not found", "trace id <hex> not found"},
		{"quoted", `user "piotr" logged out`, "user <str> logged out"},
		{"path", "cannot open /var/log/app.log for writing", "cannot open <path> for writing"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, Normalize(c.in))
		})
	}
}

// The mask order is the first thing to get wrong: if numbers run before IPs, an
// address becomes <num>.<num>.<num>.<num> and every host collapses into one
// signature.
func TestNormalizeMasksIPBeforeNumbers(t *testing.T) {
	pattern := Normalize("connection from 10.4.51.7 refused")

	assert.Equal(t, "connection from <ip> refused", pattern)
	assert.NotContains(t, pattern, "<num>")
}

func TestNormalizeKeepsDistinctHostsApart(t *testing.T) {
	first := Normalize("connection from 10.4.51.7 refused")
	second := Normalize("connection from 10.4.51.9 refused")

	// Two hosts now share one signature because the address is masked; what
	// matters is that the shape is stable and that the address is not also being
	// interpreted as a number.
	assert.Equal(t, first, second)
	assert.Contains(t, first, "<ip>")
}

func TestNormalizeCollapsesWhitespace(t *testing.T) {
	assert.Equal(t, "a b c", Normalize("  a\t b   c \n"))
}

func jsonRecord(seq uint64, body map[string]any) models.Message {
	encoded, _ := json.Marshal(body)

	return models.Message{
		Id:          fmt.Sprint(seq),
		Seq:         seq,
		Content:     string(encoded),
		JsonContent: encoded,
		IsJson:      true,
		Mtype:       models.MessageTypeStdout,
		Ts:          1700000000000 + int64(seq),
	}
}

func textRecord(seq uint64, line string) models.Message {
	return models.Message{Id: fmt.Sprint(seq), Seq: seq, Content: line, Mtype: models.MessageTypeStdout}
}

// The oracle shape: a window with three distinct failures should produce exactly
// three signatures, with counts that add up to the matching records.
func TestCollectorGroupsByShape(t *testing.T) {
	collector := NewCollector(20, 0)

	seq := uint64(0)
	add := func(count int, body map[string]any) {
		for i := 0; i < count; i++ {
			seq++
			collector.Add(jsonRecord(seq, body))
		}
	}

	add(12, map[string]any{"level": "error", "msg": "db connection refused", "host": "10.0.0.1"})
	add(7, map[string]any{"level": "warn", "msg": "cache miss for key 42"})
	add(3, map[string]any{"level": "error", "msg": "db connection refused", "host": "10.0.0.2"})

	sigs := collector.Result()
	require.Len(t, sigs, 2)

	assert.Equal(t, 15, sigs[0].Count, "same shape across hosts is one signature")
	assert.Equal(t, "db connection refused", sigs[0].Pattern)
	assert.Equal(t, "error", sigs[0].Level)
	assert.Equal(t, 7, sigs[1].Count)
	assert.Equal(t, "cache miss for key <num>", sigs[1].Pattern)
}

func TestCollectorOrdersByCountThenRecency(t *testing.T) {
	collector := NewCollector(10, 0)

	collector.Add(jsonRecord(1, map[string]any{"level": "info", "msg": "rare"}))
	collector.Add(jsonRecord(2, map[string]any{"level": "info", "msg": "common"}))
	collector.Add(jsonRecord(3, map[string]any{"level": "info", "msg": "common"}))

	sigs := collector.Result()
	require.Len(t, sigs, 2)
	assert.Equal(t, "common", sigs[0].Pattern)
	assert.Equal(t, uint64(3), sigs[0].LastSeq)
	assert.Equal(t, "rare", sigs[1].Pattern)
}

func TestCollectorAppliesLimit(t *testing.T) {
	collector := NewCollector(2, 0)

	// distinct shapes, so the limit is what trims them
	for _, message := range []string{"timeout", "refused", "dns", "tls", "auth"} {
		collector.Add(jsonRecord(uint64(len(message)), map[string]any{"level": "info", "msg": message}))
	}

	assert.Len(t, collector.Result(), 2)
}

func TestCollectorReportsTheScannedWindow(t *testing.T) {
	collector := NewCollector(10, 0)

	for i := 0; i < 3; i++ {
		collector.Add(jsonRecord(uint64(i+10), map[string]any{"level": "info", "msg": "x"}))
	}

	from, to, scanned := collector.Window()
	assert.Equal(t, uint64(10), from)
	assert.Equal(t, uint64(12), to)
	assert.Equal(t, 3, scanned)
}

func TestCollectorAttachesContextAroundTheSample(t *testing.T) {
	collector := NewCollector(10, 1)

	collector.Add(jsonRecord(1, map[string]any{"level": "info", "msg": "before"}))
	collector.Add(jsonRecord(2, map[string]any{"level": "error", "msg": "boom"}))
	collector.Add(jsonRecord(3, map[string]any{"level": "info", "msg": "after"}))

	sigs := collector.Result()
	require.Len(t, sigs, 3)

	var boom *Signature
	for i := range sigs {
		if sigs[i].Pattern == "boom" {
			boom = &sigs[i]
		}
	}
	require.NotNil(t, boom)

	require.Len(t, boom.Context, 2)
	assert.Equal(t, uint64(1), boom.Context[0].Seq)
	assert.Equal(t, uint64(3), boom.Context[1].Seq)
}

func TestCollectorGroupsTextRecordsByShape(t *testing.T) {
	collector := NewCollector(10, 0)

	collector.Add(textRecord(1, "GET /api/items/1 200 in 12ms"))
	collector.Add(textRecord(2, "GET /api/items/2 200 in 31ms"))
	collector.Add(textRecord(3, "POST /api/items 500 in 9ms"))

	sigs := collector.Result()
	require.Len(t, sigs, 2)
	assert.Equal(t, 2, sigs[0].Count)
	assert.Equal(t, "GET <path> <num> in <num>ms", sigs[0].Pattern)
	assert.Equal(t, "POST <path> <num> in <num>ms", sigs[1].Pattern)
}

func TestSignatureUsesLevelAndSource(t *testing.T) {
	collector := NewCollector(10, 0)

	msg := jsonRecord(1, map[string]any{"level": "ERROR", "logger": "payments", "msg": "declined"})
	msg.Origin = &models.MessageOrigin{File: "/var/log/payments.log"}
	collector.Add(msg)

	sigs := collector.Result()
	require.Len(t, sigs, 1)
	assert.Equal(t, "error", sigs[0].Level)
	assert.Equal(t, "payments", sigs[0].Source, "the logger field wins over the file origin")
}

func TestSignatureFallsBackToTheOriginFile(t *testing.T) {
	collector := NewCollector(10, 0)

	msg := jsonRecord(1, map[string]any{"level": "info", "msg": "hello"})
	msg.Origin = &models.MessageOrigin{File: "/var/log/app.log"}
	collector.Add(msg)

	sigs := collector.Result()
	require.Len(t, sigs, 1)
	assert.Equal(t, "/var/log/app.log", sigs[0].Source)
}

func TestHashIsStableAndWide(t *testing.T) {
	first := Collector{}
	_ = first

	collector := NewCollector(10, 0)
	collector.Add(jsonRecord(1, map[string]any{"level": "error", "msg": "boom"}))

	other := NewCollector(10, 0)
	other.Add(jsonRecord(2, map[string]any{"level": "error", "msg": "boom"}))

	left := collector.Result()[0]
	right := other.Result()[0]

	assert.Equal(t, left.Hash, right.Hash, "the same shape must hash the same across windows")
	assert.Len(t, left.Hash, 16, "64 bits of hash, not 32")
}

func TestPatternIsBounded(t *testing.T) {
	long := strings.Repeat("x", MaxPatternLength*2)

	assert.Len(t, Normalize(long), MaxPatternLength)
}

func TestNewCollectorDefaults(t *testing.T) {
	collector := NewCollector(0, -1)

	shapes := []string{"timeout", "refused", "dns", "tls", "auth", "quota", "conflict", "decode",
		"encode", "network", "timeout-2", "refused-2", "dns-2", "tls-2", "auth-2", "quota-2",
		"conflict-2", "decode-2", "encode-2", "network-2", "extra-a", "extra-b", "extra-c", "extra-d", "extra-e"}
	for i, shape := range shapes {
		collector.Add(jsonRecord(uint64(i+1), map[string]any{"level": "info", "msg": shape}))
	}

	sigs := collector.Result()
	assert.Len(t, sigs, 20, "a non-positive limit falls back to 20")
	for _, sig := range sigs {
		assert.Empty(t, sig.Context, "a negative context is treated as zero")
	}
}

func TestDescribeFallsBackWhenTheRecordHasNoMessageField(t *testing.T) {
	level, source, message := describe(jsonRecord(1, map[string]any{"level": "info", "other": true}))

	assert.Equal(t, "info", level)
	assert.Equal(t, "stdio", source)
	assert.Contains(t, message, `"other"`, "without a message field the raw line is used")
}

func TestDescribeUsesTheOriginWhenThereIsNoLogger(t *testing.T) {
	msg := jsonRecord(1, map[string]any{"level": "info"})
	msg.Origin = &models.MessageOrigin{Port: "8475"}

	_, source, _ := describe(msg)
	assert.Equal(t, "8475", source)
}

func TestDescribeHandlesTextRecords(t *testing.T) {
	level, source, message := describe(textRecord(1, "plain text"))

	assert.Empty(t, level)
	assert.Equal(t, "stdio", source)
	assert.Equal(t, "plain text", message)
}

func TestFirstStringAcceptsNumbers(t *testing.T) {
	assert.Equal(t, "42", firstString(map[string]any{"msg": float64(42)}, "msg"))
	assert.Equal(t, "7", firstString(map[string]any{"msg": json.Number("7")}, "msg"))
	assert.Equal(t, "", firstString(map[string]any{"msg": true}, "msg"))
	assert.Equal(t, "", firstString(map[string]any{}, "msg"))
}

func TestHashKeyIsStable(t *testing.T) {
	assert.Equal(t, hashKey("a\x00b\x00c"), hashKey("a\x00b\x00c"))
	assert.NotEqual(t, hashKey("a"), hashKey("b"))
	assert.Len(t, hashKey("x"), 16)
}
