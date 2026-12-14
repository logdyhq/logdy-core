package models

import (
	"encoding/json"
	"strconv"
)

// logTypeCode packs the wire's log level into a byte; the row keeps codes,
// the wire keeps names.
func logTypeCode(t LogType) uint8 {
	switch t {
	case MessageTypeStdout:
		return 1
	case MessageTypeStderr:
		return 2
	default:
		return uint8(t)
	}
}

func logTypeFromCode(c uint8) LogType {
	switch c {
	case 1:
		return MessageTypeStdout
	case 2:
		return MessageTypeStderr
	default:
		return LogType(c)
	}
}

// Row is the buffered form of a Message: only what the buffer must keep per
// record. The wire-only fields (message_type, content, json_content,
// columns) are materialised at the read boundary — where bodies already
// come from the content store — instead of riding along in every row.
//
// Inline exists for streams that keep their body in memory (no content
// store); on the normal path it is nil and the row is metadata only.
type InlineBody struct {
	MessageType string
	// IdOverride carries an id that is not a microsecond timestamp (a
	// middleware rewrite, a hand-built message); normal rows keep the id as
	// the int64 it always was.
	IdOverride  string
	Content     string
	JsonContent json.RawMessage
	Columns     map[string]Cell
}

type Row struct {
	// IdMicros is the wire id — a microsecond timestamp — as the int64 it
	// always was; only the wire turns it back into a string.
	IdMicros int64
	Seq      uint64
	Ts       int64
	Mtype    uint8
	IsJson   bool
	Ref      ContentRef
	Origin   *MessageOrigin
	// Facets live in the owner's arena (one contiguous slab) — the row
	// keeps only its range, and the wire gets a copy at materialisation so
	// a reused slot can never rewrite a delivered message.
	FacetBase  uint32
	FacetCount uint16
	// The facet epoch (the layout generation that produced Facets) is a
	// per-ring property: it changes only when a layout reloads, so the
	// owner keeps a boundary list instead of paying 8 bytes per row.
	Inline *InlineBody
}

// Row is the buffered form of m. A producer's message carries MessageType
// "log" and, on the content-store path, no body — those are exactly the
// fields the row drops.
func (m Message) Row() Row {
	r := Row{
		Seq: m.Seq, Ts: m.Ts, Mtype: logTypeCode(m.Mtype), IsJson: m.IsJson,
		Ref: m.ContentRef, Origin: m.Origin,
	}
	if idMicros, err := strconv.ParseInt(m.Id, 10, 64); err == nil {
		r.IdMicros = idMicros
	}
	// only real inline data earns a pointer: an empty wire envelope (""
	// or the default "log") with no body is exactly what the row drops.
	idParsed := true
	if _, err := strconv.ParseInt(m.Id, 10, 64); err != nil {
		idParsed = false
	}
	if !idParsed || m.Content != "" || len(m.JsonContent) > 0 || m.Columns != nil ||
		(m.MessageType != "" && m.MessageType != "log") {
		r.Inline = &InlineBody{
			IdOverride:  map[bool]string{true: "", false: m.Id}[idParsed],
			MessageType: m.MessageType,
			Content:     m.Content,
			JsonContent: m.JsonContent,
			Columns:     m.Columns,
		}
	}
	return r
}

// HasRef reports whether the row's body lives in the content store.
func (r Row) HasRef() bool { return r.Ref.Len > 0 }

// Message materialises the wire form of a row. The body is not fetched here:
// readers pull it from the content store with Ref exactly where they need it.
func (r Row) Message() Message {
	m := Message{
		BaseMessage: BaseMessage{MessageType: "log"},
		Id:          strconv.FormatInt(r.IdMicros, 10),
		Seq:         r.Seq,
		Ts:          r.Ts,
		Mtype:       logTypeFromCode(r.Mtype),
		IsJson:      r.IsJson,
		ContentRef:  r.Ref,
		Origin:      r.Origin,
	}
	if r.Inline != nil {
		if r.Inline.IdOverride != "" {
			m.Id = r.Inline.IdOverride
		}
		if r.Inline.MessageType != "" {
			m.MessageType = r.Inline.MessageType
		}
		m.Content = r.Inline.Content
		m.JsonContent = r.Inline.JsonContent
		m.Columns = r.Inline.Columns
	}
	return m
}
