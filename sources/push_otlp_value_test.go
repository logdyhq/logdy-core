package sources

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
)

// The JSON encoding's AnyValue union: every variant and the empty one.
func TestOTLPAnyValueScalar(t *testing.T) {
	str := "x"
	num := "42"
	dbl := 1.5
	yes := true
	kv := []otlpKeyValue{
		{Key: "k", Value: otlpAnyValue{StringValue: &str}},
		{Key: "n", Value: otlpAnyValue{IntValue: &num}},
	}
	arr := json.RawMessage(`[1,"a"]`)

	assert.Equal(t, "x", (otlpAnyValue{StringValue: &str}).scalar())
	assert.Equal(t, "42", (otlpAnyValue{IntValue: &num}).scalar())
	assert.Equal(t, 1.5, (otlpAnyValue{DoubleValue: &dbl}).scalar())
	assert.Equal(t, true, (otlpAnyValue{BoolValue: &yes}).scalar())
	assert.Equal(t, map[string]any{"k": "x", "n": "42"}, (otlpAnyValue{KVList: &kv}).scalar())
	assert.Equal(t, json.RawMessage(`[1,"a"]`), (otlpAnyValue{Array: &arr}).scalar())
	assert.Nil(t, (otlpAnyValue{}).scalar())
}

// Severity numbers map to text when severityText is empty.
func TestOTLPSeverityNames(t *testing.T) {
	for n, want := range map[int]string{
		0: "trace", 1: "trace", 5: "debug", 9: "info", 13: "warn", 17: "error", 21: "fatal", 24: "fatal",
	} {
		assert.Equal(t, want, otlpSeverityName(n), n)
	}
}

// The protobuf encoding's AnyValue: the same plain values the JSON one makes.
func TestOTLPProtoAnyValue(t *testing.T) {
	anyValue := func(v *commonv1.AnyValue) *commonv1.AnyValue { return v }
	assert.Nil(t, protoAnyValue(nil))
	assert.Nil(t, protoAnyValue(&commonv1.AnyValue{}))

	assert.Equal(t, "x", protoAnyValue(anyValue(&commonv1.AnyValue{Value: &commonv1.AnyValue_StringValue{StringValue: "x"}})))
	assert.Equal(t, "42", protoAnyValue(anyValue(&commonv1.AnyValue{Value: &commonv1.AnyValue_IntValue{IntValue: 42}})))
	assert.Equal(t, 1.5, protoAnyValue(anyValue(&commonv1.AnyValue{Value: &commonv1.AnyValue_DoubleValue{DoubleValue: 1.5}})))
	assert.Equal(t, true, protoAnyValue(anyValue(&commonv1.AnyValue{Value: &commonv1.AnyValue_BoolValue{BoolValue: true}})))
	assert.Equal(t, "raw", protoAnyValue(anyValue(&commonv1.AnyValue{Value: &commonv1.AnyValue_BytesValue{BytesValue: []byte("raw")}})))

	assert.Equal(t, []any{"x", "1"}, protoAnyValue(anyValue(&commonv1.AnyValue{Value: &commonv1.AnyValue_ArrayValue{ArrayValue: &commonv1.ArrayValue{
		Values: []*commonv1.AnyValue{
			{Value: &commonv1.AnyValue_StringValue{StringValue: "x"}},
			{Value: &commonv1.AnyValue_IntValue{IntValue: 1}},
		},
	}}})))
	assert.Equal(t, map[string]any{"k": "v"}, protoAnyValue(anyValue(&commonv1.AnyValue{Value: &commonv1.AnyValue_KvlistValue{KvlistValue: &commonv1.KeyValueList{
		Values: []*commonv1.KeyValue{{Key: "k", Value: &commonv1.AnyValue{Value: &commonv1.AnyValue_StringValue{StringValue: "v"}}}},
	}}})))
}
