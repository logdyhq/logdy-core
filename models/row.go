package models

import "encoding/json"

// Row is the buffered form of a Message: only what the buffer must keep per
// record. The wire-only fields (message_type, content, json_content,
// columns) are materialised at the read boundary — where bodies already
// come from the content store — instead of riding along in every row.
//
// Inline exists for streams that keep their body in memory (no content
// store); on the normal path it is nil and the row is metadata only.
type InlineBody struct {
	MessageType string
	Content     string
	JsonContent json.RawMessage
	Columns     map[string]Cell
}

type Row struct {
	Id         string
	Seq        uint64
	Ts         int64
	Mtype      LogType
	IsJson     bool
	Ref        ContentRef
	Origin     *MessageOrigin
	Facets     []Facet
	FacetEpoch uint64
	Inline     *InlineBody
}

// Row is the buffered form of m. A producer's message carries MessageType
// "log" and, on the content-store path, no body — those are exactly the
// fields the row drops.
func (m Message) Row() Row {
	r := Row{
		Id: m.Id, Seq: m.Seq, Ts: m.Ts, Mtype: m.Mtype, IsJson: m.IsJson,
		Ref: m.ContentRef, Origin: m.Origin, Facets: m.Facets, FacetEpoch: m.FacetEpoch,
	}
	// only real inline data earns a pointer: an empty wire envelope (""
	// or the default "log") with no body is exactly what the row drops.
	if m.Content != "" || len(m.JsonContent) > 0 || m.Columns != nil ||
		(m.MessageType != "" && m.MessageType != "log") {
		r.Inline = &InlineBody{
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
		Id:          r.Id,
		Seq:         r.Seq,
		Ts:          r.Ts,
		Mtype:       r.Mtype,
		IsJson:      r.IsJson,
		ContentRef:  r.Ref,
		Origin:      r.Origin,
		Facets:      r.Facets,
		FacetEpoch:  r.FacetEpoch,
	}
	if r.Inline != nil {
		if r.Inline.MessageType != "" {
			m.MessageType = r.Inline.MessageType
		}
		m.Content = r.Inline.Content
		m.JsonContent = r.Inline.JsonContent
		m.Columns = r.Inline.Columns
	}
	return m
}
