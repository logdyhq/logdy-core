package sources

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/logdyhq/logdy-core/utils"
	"github.com/sirupsen/logrus"
)

// startOTLPListener serves an OTLP/HTTP logs receiver (the /v1/logs endpoint)
// until ctx is done. OTLP/HTTP JSON encoding is accepted; protobuf gets a 415
// with an explanation (the OTel Collector's otlphttp exporter speaks JSON with
// `encoding: json`, and an OTLP collector in front fans everything else in).
// Every log record is emitted as one compact JSON line for the source's parser.
func startOTLPListener(ctx context.Context, addr string, emit pushEmitter) (string, error) {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return "", fmt.Errorf("otlp listen on %s: %w", addr, err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/logs", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			pushJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		ct := r.Header.Get("Content-Type")
		if strings.Contains(ct, "protobuf") {
			pushJSONError(w, http.StatusUnsupportedMediaType,
				"OTLP protobuf encoding is not supported yet; send OTLP/HTTP JSON (Content-Type: application/json), for example via the OpenTelemetry Collector's otlphttp exporter with encoding: json")
			return
		}
		if !strings.Contains(ct, "json") && ct != "" {
			pushJSONError(w, http.StatusUnsupportedMediaType, "expected OTLP/HTTP JSON (Content-Type: application/json)")
			return
		}

		var req otlpExportRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(&req); err != nil {
			pushJSONError(w, http.StatusBadRequest, "invalid OTLP JSON: "+err.Error())
			return
		}
		count := 0
		for _, line := range otlpRecordsToLines(req) {
			emit(line)
			count++
		}
		pushJSONOK(w, count)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	server := &http.Server{Handler: mux}
	bound := listener.Addr().String()
	utils.Logger.WithFields(logrus.Fields{"addr": bound}).Info("Listening for OTLP/HTTP logs (JSON)")

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	go func() {
		if err := server.Serve(listener); err != nil && ctx.Err() == nil {
			utils.Logger.WithFields(logrus.Fields{"error": err.Error()}).Warn("OTLP listener stopped")
		}
	}()

	return bound, nil
}

// otlpExportRequest mirrors the parts of the OTLP JSON logs export request
// Logdy needs: resource attributes, scope log records and their fields.
type otlpExportRequest struct {
	ResourceLogs []struct {
		Resource struct {
			Attributes []otlpKeyValue `json:"attributes"`
		} `json:"resource"`
		ScopeLogs []struct {
			LogRecords []otlpLogRecord `json:"logRecords"`
		} `json:"scopeLogs"`
	} `json:"resourceLogs"`
}

type otlpLogRecord struct {
	TimeUnixNano string         `json:"timeUnixNano"`
	SeverityText string         `json:"severityText"`
	SeverityNum  int            `json:"severityNumber"`
	Body         otlpAnyValue   `json:"body"`
	Attributes   []otlpKeyValue `json:"attributes"`
}

type otlpKeyValue struct {
	Key   string       `json:"key"`
	Value otlpAnyValue `json:"value"`
}

// otlpAnyValue covers the OTLP AnyValue union (scalar, array or kvlist).
type otlpAnyValue struct {
	StringValue *string          `json:"stringValue"`
	IntValue    *string          `json:"intValue"`
	DoubleValue *float64         `json:"doubleValue"`
	BoolValue   *bool            `json:"boolValue"`
	KVList      *[]otlpKeyValue  `json:"kvlistValue"`
	Array       *json.RawMessage `json:"arrayValue"`
}

// scalar renders the value as a plain Go value, flattening kvlists.
func (v otlpAnyValue) scalar() any {
	switch {
	case v.StringValue != nil:
		return *v.StringValue
	case v.IntValue != nil:
		return *v.IntValue
	case v.DoubleValue != nil:
		return *v.DoubleValue
	case v.BoolValue != nil:
		return *v.BoolValue
	case v.KVList != nil:
		out := map[string]any{}
		for _, kv := range *v.KVList {
			out[kv.Key] = kv.Value.scalar()
		}
		return out
	case v.Array != nil:
		return json.RawMessage(*v.Array)
	default:
		return nil
	}
}

// otlpRecordsToLines flattens an export request into one JSON line per record:
// timestamp, severity and body plus every resource and record attribute.
func otlpRecordsToLines(req otlpExportRequest) []string {
	var lines []string
	for _, rl := range req.ResourceLogs {
		res := map[string]any{}
		for _, kv := range rl.Resource.Attributes {
			res[kv.Key] = kv.Value.scalar()
		}
		for _, sl := range rl.ScopeLogs {
			for _, rec := range sl.LogRecords {
				line := map[string]any{}
				for k, v := range res {
					line["resource."+k] = v
				}
				if rec.TimeUnixNano != "" {
					if ns, err := strconv.ParseInt(rec.TimeUnixNano, 10, 64); err == nil && ns > 0 {
						line["time"] = time.Unix(0, ns).UTC().Format(time.RFC3339Nano)
					}
				}
				severity := rec.SeverityText
				if severity == "" && rec.SeverityNum > 0 {
					severity = otlpSeverityName(rec.SeverityNum)
				}
				if severity != "" {
					line["severity"] = severity
				}
				if body := rec.Body.scalar(); body != nil {
					line["body"] = body
				}
				for _, kv := range rec.Attributes {
					line[kv.Key] = kv.Value.scalar()
				}
				b, err := json.Marshal(line)
				if err != nil {
					continue
				}
				lines = append(lines, string(b))
			}
		}
	}
	return lines
}

// pushJSONError writes a JSON error response for a push endpoint.
func pushJSONError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	b, _ := json.Marshal(map[string]string{"error": message})
	_, _ = w.Write(b)
}

// pushJSONOK writes the partial-success response OTLP exporters expect.
func pushJSONOK(w http.ResponseWriter, count int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	b, _ := json.Marshal(map[string]any{"partialSuccess": map[string]int{"rejectedLogRecords": 0}, "accepted": count})
	_, _ = w.Write(b)
}

// otlpSeverityName maps OTLP severity numbers (1-24) to text names.
func otlpSeverityName(n int) string {
	switch {
	case n >= 21:
		return "fatal"
	case n >= 17:
		return "error"
	case n >= 13:
		return "warn"
	case n >= 9:
		return "info"
	case n >= 5:
		return "debug"
	default:
		return "trace"
	}
}
