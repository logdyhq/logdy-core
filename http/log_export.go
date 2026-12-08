package http

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/utils"
)

// Formats supported by the log download endpoint.
const (
	ExportFormatJSONL = "jsonl"
	ExportFormatCSV   = "csv"
)

// Query parameters accepted by the log download endpoint.
const (
	ExportParamFormat = "format"
	ExportParamLimit  = "limit"
	ExportParamPass   = "password"
)

var exportCSVHeader = []string{"id", "ts", "ts_iso", "log_type", "origin_file", "origin_port", "origin_api_source", "content"}

// ExportRequest is the parsed form of the download endpoint query string.
type ExportRequest struct {
	Format string
	// Limit is the maximum number of messages to export, counting from the most
	// recent one. Zero means "no limit".
	Limit int
}

func parseExportRequest(r *http.Request) (ExportRequest, error) {
	q := r.URL.Query()
	req := ExportRequest{Format: ExportFormatJSONL}

	if raw := strings.ToLower(strings.TrimSpace(q.Get(ExportParamFormat))); raw != "" {
		switch raw {
		case ExportFormatJSONL, ExportFormatCSV:
			req.Format = raw
		default:
			return req, fmt.Errorf("unsupported format %q, expected %q or %q", raw, ExportFormatJSONL, ExportFormatCSV)
		}
	}

	if raw := q.Get(ExportParamLimit); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil {
			return req, fmt.Errorf("invalid limit %q", raw)
		}
		if limit < 0 {
			return req, fmt.Errorf("limit must not be negative")
		}
		req.Limit = limit
	}

	return req, nil
}

// exporterPassword extracts the UI password from the query string, falling
// back to a bearer token so the endpoint can also be queried from scripts.
func exporterPassword(r *http.Request) string {
	if pass := r.URL.Query().Get(ExportParamPass); pass != "" {
		return pass
	}

	if token, ok := strings.CutPrefix(r.Header.Get(API_KEY_HEADER_NAME), "Bearer "); ok {
		return token
	}

	return ""
}

func exportFileName(format string, now time.Time) string {
	return fmt.Sprintf("logdy-%s.%s", now.Format("20060102-150405"), format)
}

func exportContentType(format string) string {
	switch format {
	case ExportFormatCSV:
		return "text/csv; charset=utf-8"
	default:
		return "application/x-ndjson; charset=utf-8"
	}
}

// limitMessages returns at most `limit` of the most recent messages.
func limitMessages(msgs []models.Message, limit int) []models.Message {
	if limit <= 0 || len(msgs) <= limit {
		return msgs
	}

	return msgs[len(msgs)-limit:]
}

// writeMessagesJSONL writes one JSON encoded message per line, mirroring the
// messages exactly as they are delivered to the Web UI.
func writeMessagesJSONL(w io.Writer, msgs []models.Message) error {
	enc := json.NewEncoder(w)
	for _, msg := range msgs {
		if err := enc.Encode(msg); err != nil {
			return err
		}
	}

	return nil
}

// writeMessagesCSV writes the buffered messages as a CSV table. Content is
// escaped by encoding/csv, so multi-line log lines stay in a single cell.
func writeMessagesCSV(w io.Writer, msgs []models.Message) error {
	cw := csv.NewWriter(w)

	if err := cw.Write(exportCSVHeader); err != nil {
		return err
	}

	for _, msg := range msgs {
		originFile, originPort, originSource := "", "", ""
		if msg.Origin != nil {
			originFile = msg.Origin.File
			originPort = msg.Origin.Port
			originSource = msg.Origin.ApiSource
		}

		record := []string{
			msg.Id,
			strconv.FormatInt(msg.Ts, 10),
			time.UnixMilli(msg.Ts).UTC().Format(time.RFC3339Nano),
			strconv.Itoa(int(msg.Mtype)),
			originFile,
			originPort,
			originSource,
			msg.Content,
		}

		if err := cw.Write(record); err != nil {
			return err
		}
	}

	cw.Flush()
	return cw.Error()
}

// handleLogDownload serves the buffered messages as a downloadable file.
//
//	GET /api/log/download?format=jsonl|csv&limit=N&password=<ui password>
func handleLogDownload(clients *ClientsStruct, uiPass string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			httpError("This endpoint accepts only GET method", w, http.StatusMethodNotAllowed)
			return
		}

		if uiPass != "" && exporterPassword(r) != uiPass {
			utils.Logger.WithFields(map[string]any{
				"ip": r.RemoteAddr,
				"ua": r.Header.Get("user-agent"),
			}).Info("Client denied")
			httpError("invalid password", w, http.StatusForbidden)
			return
		}

		req, err := parseExportRequest(r)
		if err != nil {
			httpError(err.Error(), w, http.StatusBadRequest)
			return
		}

		msgs := limitMessages(clients.Messages(), req.Limit)

		w.Header().Set("Content-Type", exportContentType(req.Format))
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", exportFileName(req.Format, time.Now())))
		w.WriteHeader(http.StatusOK)

		switch req.Format {
		case ExportFormatCSV:
			err = writeMessagesCSV(w, msgs)
		default:
			err = writeMessagesJSONL(w, msgs)
		}

		if err != nil {
			utils.Logger.WithField("error", err).Error("Error while streaming log export")
		}
	}
}
