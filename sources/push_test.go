package sources

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	logsv1 "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	logsproto "go.opentelemetry.io/proto/otlp/logs/v1"
	resourcev1 "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/protobuf/proto"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// collectLines gathers n emitted lines within a timeout.
func collectLines(t *testing.T, lines chan string, n int) []string {
	t.Helper()
	out := make([]string, 0, n)
	deadline := time.After(5 * time.Second)
	for len(out) < n {
		select {
		case l := <-lines:
			out = append(out, l)
		case <-deadline:
			t.Fatalf("timed out waiting for %d lines, got %d: %v", n, len(out), out)
		}
	}
	return out
}

func TestOTLPJSONInput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	lines := make(chan string, 8)
	addr, err := startPushListener(ctx, "otlp", "127.0.0.1:0", func(l string) { lines <- l })
	require.NoError(t, err)

	body := `{"resourceLogs":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"api"}}]},"scopeLogs":[{"logRecords":[
		{"timeUnixNano":"1700000000000000000","severityText":"ERROR","body":{"stringValue":"boom"},"attributes":[{"key":"http.status","value":{"intValue":"500"}}]},
		{"timeUnixNano":"1700000001000000000","severityNumber":9,"body":{"stringValue":"ok"}}
	]}]}]}`
	resp, err := http.Post("http://"+addr+"/v1/logs", "application/json", bytes.NewReader([]byte(body)))
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	got := collectLines(t, lines, 2)

	var first map[string]any
	require.NoError(t, json.Unmarshal([]byte(got[0]), &first))
	assert.Equal(t, "boom", first["body"])
	assert.Equal(t, "ERROR", first["severity"])
	assert.Equal(t, "api", first["resource.service.name"])
	assert.Equal(t, "500", first["http.status"])
	assert.Equal(t, "2023-11-14T22:13:20Z", first["time"])

	var second map[string]any
	require.NoError(t, json.Unmarshal([]byte(got[1]), &second))
	assert.Equal(t, "info", second["severity"], "severityNumber 9 maps to info when severityText is empty")
}

func TestOTLPProtobufInput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	lines := make(chan string, 8)
	addr, err := startPushListener(ctx, "otlp", "127.0.0.1:0", func(l string) { lines <- l })
	require.NoError(t, err)

	req := &logsv1.ExportLogsServiceRequest{
		ResourceLogs: []*logsproto.ResourceLogs{{
			Resource: &resourcev1.Resource{Attributes: []*commonv1.KeyValue{{
				Key:   "service.name",
				Value: &commonv1.AnyValue{Value: &commonv1.AnyValue_StringValue{StringValue: "worker"}},
			}}},
			ScopeLogs: []*logsproto.ScopeLogs{{
				LogRecords: []*logsproto.LogRecord{
					{
						TimeUnixNano:   1700000000000000000,
						SeverityNumber: logsproto.SeverityNumber_SEVERITY_NUMBER_ERROR,
						Body:           &commonv1.AnyValue{Value: &commonv1.AnyValue_StringValue{StringValue: "kaboom"}},
						Attributes: []*commonv1.KeyValue{{
							Key:   "retry",
							Value: &commonv1.AnyValue{Value: &commonv1.AnyValue_IntValue{IntValue: 3}},
						}},
					},
					{
						TimeUnixNano: 1700000001000000000,
						Body:         &commonv1.AnyValue{Value: &commonv1.AnyValue_StringValue{StringValue: "plain"}},
					},
				},
			}},
		}},
	}
	payload, err := proto.Marshal(req)
	require.NoError(t, err)

	resp, err := http.Post("http://"+addr+"/v1/logs", "application/x-protobuf", bytes.NewReader(payload))
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	got := collectLines(t, lines, 2)

	var first map[string]any
	require.NoError(t, json.Unmarshal([]byte(got[0]), &first))
	assert.Equal(t, "kaboom", first["body"])
	assert.Equal(t, "error", first["severity"], "severity number maps to the same names the JSON path uses")
	assert.Equal(t, "worker", first["resource.service.name"])
	assert.Equal(t, "3", first["retry"], "ints render as decimal strings, like the JSON path")

	var second map[string]any
	require.NoError(t, json.Unmarshal([]byte(got[1]), &second))
	assert.Equal(t, "plain", second["body"])
	assert.NotContains(t, second, "severity", "an absent severity renders as absent")
}

func TestOTLPInputRejects(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	addr, err := startPushListener(ctx, "otlp", "127.0.0.1:0", func(string) {})
	require.NoError(t, err)

	// Malformed protobuf.
	resp, err := http.Post("http://"+addr+"/v1/logs", "application/x-protobuf", bytes.NewReader([]byte("garbage")))
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Contains(t, string(body), "protobuf")

	// GET is not an export.
	resp, err = http.Get("http://" + addr + "/v1/logs")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode)
}

func TestSyslogInputUDPAndTCP(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	lines := make(chan string, 8)
	addr, err := startPushListener(ctx, "syslog", "127.0.0.1:0", func(l string) { lines <- l })
	require.NoError(t, err)

	// UDP: one datagram per record, two newline-separated records tolerated.
	udpAddr, err := net.ResolveUDPAddr("udp", addr)
	require.NoError(t, err)
	conn, err := net.DialUDP("udp", nil, udpAddr)
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.Write([]byte("<134>Oct 11 22:14:15 host1 tag1[1]: first\n<134>Oct 11 22:14:16 host1 tag2[2]: second\n"))
	require.NoError(t, err)

	got := collectLines(t, lines, 2)
	assert.Equal(t, "<134>Oct 11 22:14:15 host1 tag1[1]: first", got[0])
	assert.Equal(t, "<134>Oct 11 22:14:16 host1 tag2[2]: second", got[1])

	// TCP: newline-framed.
	tcp, err := net.Dial("tcp", addr)
	require.NoError(t, err)
	defer tcp.Close()
	_, err = tcp.Write([]byte("<13>Nov  1 10:00:00 host2 tag3[3]: third\n"))
	require.NoError(t, err)

	got = collectLines(t, lines, 1)
	assert.Equal(t, "<13>Nov  1 10:00:00 host2 tag3[3]: third", got[0])
}

func TestStartPushListenerUnknown(t *testing.T) {
	_, err := startPushListener(context.Background(), "nope", "127.0.0.1:0", func(string) {})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown push protocol")
}
