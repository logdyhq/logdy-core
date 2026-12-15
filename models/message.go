package models

import (
	"encoding/json"
	"errors"
)

type LogType int

const MessageTypeStdout LogType = 1
const MessageTypeStderr LogType = 2

const MessageTypeInit string = "init"
const MessageTypeLogBulk string = "log_bulk"
const MessageTypeLogSingle string = "log_single"
const MessageTypeClientJoined string = "client_joined"
const MessageTypeClientMsgStatus string = "client_msg_status"
const MessageTypeNewData string = "new_data"

type MessageOrigin struct {
	Port      string `json:"port"`
	File      string `json:"file"`
	ApiSource string `json:"api_source"`
	// Container and ContainerId identify the Docker container a line was read
	// from, when Logdy follows containers natively (`logdy docker`).
	Container   string `json:"container,omitempty"`
	ContainerId string `json:"container_id,omitempty"`
	// Source, Service, Unit and Level are the labels a native log source
	// stamps on every record (`logdy service` + the source registry): which
	// kind of source produced the line (nginx, pm2, journald…), which service
	// within it (vhost, pm2 app, container…), which systemd unit, and the
	// severity the source's parser derived. They are what facets and
	// per-source ring limits key on.
	Source  string `json:"source,omitempty"`
	Service string `json:"service,omitempty"`
	Unit    string `json:"unit,omitempty"`
	Level   string `json:"level,omitempty"`
}

type Message struct {
	BaseMessage
	Id string `json:"id"`
	// IdMicros carries the same id as the int64 it always was, for the paths
	// that only ever parse Id back: the ingest sets it instead of formatting
	// the string, the wire renders it. Id wins when both are set.
	IdMicros int64 `json:"-"`
	// Seq is a monotonic sequence number assigned when the message enters the
	// buffer. Unlike Id, which is a timestamp and can repeat, it never goes
	// backwards and never repeats, so it is safe to use as a cursor. It survives
	// eviction: a reader can tell exactly how many messages it missed.
	Seq     uint64  `json:"seq"`
	Mtype   LogType `json:"log_type"`
	Content string  `json:"content"`
	// JsonContent is the parsed payload when it differs from the content
	// (a middleware rewrite, a wrapper). A JSON line that is its own payload
	// carries no copy here — Dedup reclaims it and DecodeJSON derives it.
	JsonContent json.RawMessage `json:"json_content"`
	// ContentRef names the body when it lives in the content store instead
	// of beside the record: the buffer keeps lean rows, and readers
	// materialise bodies on demand.
	ContentRef ContentRef     `json:"-"`
	IsJson     bool           `json:"is_json"`
	Ts         int64          `json:"ts"`
	Origin     *MessageOrigin `json:"origin"`
	// Columns are the layout columns rendered for this message, keyed by column
	// id. They are computed when the message is delivered to a client; the buffer
	// keeps the raw message only, so rendering never inflates the memory budget.
	Columns map[string]Cell `json:"columns,omitempty"`
	// Facets are the facet values the layout columns produced for this message.
	// They are computed once, when the message enters the buffer, so a filtered
	// read can aggregate facet counts over the whole buffer instead of
	// re-running the user's handlers for every query. Internal: facets travel as
	// aggregates in the read API, never per record on the wire.
	Facets []Facet `json:"-"`
	// FacetEpoch is the generation of the compiled layout that produced Facets.
	// A layout reload bumps the generation, and readers recompute the facets of
	// older records instead of trusting a stale index.
	FacetEpoch uint64 `json:"-"`
}

type MessageBulk struct {
	BaseMessage
	Messages []Message `json:"messages"`
	Status   Stats     `json:"status"`
}

type ClientJoined struct {
	BaseMessage
	ClientId string `json:"client_id"`
}

type BaseMessage struct {
	MessageType string `json:"message_type"`
}

type ClientMsgStatus struct {
	BaseMessage
	Client ClientStats `json:"client"`
	Stats  Stats       `json:"stats"`
}

// NewDataMessage is the signal client's frame: records arrived, the newest seq
// and how many the frame stands for. The rows themselves are read over HTTP
// (the records API), so the socket carries a few bytes instead of the records.
type NewDataMessage struct {
	BaseMessage
	Seq   uint64 `json:"seq"`
	Count int64  `json:"count"`
}

type LogdyVersionUpdateResponse struct {
	Checked                   bool   `json:"checked"` // whether the new version was checked
	LocalVersion              string `json:"local_version"`
	CurrentVersion            string `json:"current_version"`
	CurrentVersionPublishedAt string `json:"current_version_published"`
	DownloadLink              string `json:"download_link"`
	BlogLink                  string `json:"blog_link"`
	Excerpt                   string `json:"excerpt"`
}

type InitMessage struct {
	BaseMessage
	AnalyticsEnabled bool   `json:"analyticsEnabled"`
	AuthRequired     bool   `json:"authRequired"`
	ConfigStr        string `json:"configStr"`
	ApiPrefix        string `json:"apiPrefix"`
	// MiddlewaresApplied tells the UI that the process already ran the layout's
	// middlewares, so the browser must not run them a second time.
	MiddlewaresApplied bool                       `json:"middlewaresApplied"`
	UiTitle            string                     `json:"uiTitle"`
	UpdateVersion      LogdyVersionUpdateResponse `json:"updateVersion"`
	// DockerEnabled tells the UI that this process can read container logs, so
	// it shows the container picker. Older backends do not send it.
	DockerEnabled bool `json:"dockerEnabled"`
}

// Dedup reclaims the payload copy when the JSON payload is the content
// itself. The buffer stores one copy of such a line; the body is derived on
// demand. Records where the two differ (middlewares rewriting json_content,
// wrapped payloads) keep both.
func (m *Message) Dedup() {
	if m.IsJson && len(m.JsonContent) > 0 && string(m.JsonContent) == m.Content {
		m.JsonContent = nil
	}
}

// DecodeJSON decodes the record's JSON payload, whether it is stored beside
// the content or derived from it.
func (m *Message) DecodeJSON(v any) error {
	if len(m.JsonContent) > 0 {
		return json.Unmarshal(m.JsonContent, v)
	}
	if m.IsJson {
		return json.Unmarshal([]byte(m.Content), v)
	}
	return errors.New("record is not json")
}

// JSONBody returns the raw JSON payload bytes when a caller needs the body
// itself (serialisation). Deriving from the content copies, so callers that
// only parse should use DecodeJSON.
func (m *Message) JSONBody() []byte {
	if len(m.JsonContent) > 0 {
		return m.JsonContent
	}
	if m.IsJson {
		return []byte(m.Content)
	}
	return nil
}

// ContentRef names one body in the content store: either the store's own
// spill segments or the original file (a loaded log file needs no copy).
// ContentRef names a body inside a content-store segment. The field order
// packs to 16 bytes: every buffered row carries one, so the padding of a
// naive layout cost megabytes at a million records.
type ContentRef struct {
	Off int64
	Seg int32
	Len int32
}

// HasRef reports whether the body lives in the content store.
func (m *Message) HasRef() bool { return m.ContentRef.Len > 0 }
