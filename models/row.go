package models

import (
	"encoding/json"
	"strconv"
	"unsafe"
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
	Ref      ContentRef
	// OriginID indexes the owner's interned origin table: a pointer here
	// would make the row GC-visible and impossible to keep in a byte arena.
	OriginID   uint32
	FacetBase  uint32
	FacetCount uint16
	Mtype      uint8
	IsJson     bool
	// InlineLen carries the length of a body kept in memory (no content
	// store); zero on the normal path. The body itself lives in the owner's
	// side table keyed by Seq.
	InlineLen uint32
}

// Row is the buffered form of m. A producer's message carries MessageType
// "log" and, on the content-store path, no body — those are exactly the
// fields the row drops.
func (m Message) Row() Row {
	r := Row{
		Seq: m.Seq, Ts: m.Ts, Mtype: logTypeCode(m.Mtype), IsJson: m.IsJson,
		Ref: m.ContentRef,
	}
	// the row records how much body it carries in memory; the owner keeps
	// the bytes themselves (a pointer here would defeat the POD layout)
	r.InlineLen = uint32(len(m.Content) + len(m.JsonContent))
	if m.Id != "" {
		if idMicros, err := strconv.ParseInt(m.Id, 10, 64); err == nil {
			r.IdMicros = idMicros
		}
	} else if m.IdMicros != 0 {
		r.IdMicros = m.IdMicros
	}
	return r
}

// SizeofRow is the row's storage footprint (it is pointer-free by design:
// the buffer keeps it in a byte arena).
var SizeofRow = int(unsafe.Sizeof(Row{}))

// HasRef reports whether the row's body lives in the content store.
func (r Row) HasRef() bool { return r.Ref.Len > 0 }

// Message materialises the wire form of a row. The body is not fetched here:
// readers pull it from the content store with Ref exactly where they need it.
func (r Row) Message() Message {
	return Message{
		BaseMessage: BaseMessage{MessageType: "log"},
		Id:          strconv.FormatInt(r.IdMicros, 10),
		Seq:         r.Seq,
		Ts:          r.Ts,
		Mtype:       logTypeFromCode(r.Mtype),
		IsJson:      r.IsJson,
		ContentRef:  r.Ref,
	}
}
