package models

import "encoding/json"

// Facet is one filterable value a column contributes, mirroring the UI's facet
// shape so the same rendering code can be used for API and WebSocket rows.
type Facet struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Cell is one rendered column value. The JSON names match the UI's CellHandler:
// columns are a presentation concern and the Web UI already knows how to draw
// them.
type Cell struct {
	Text            string          `json:"text,omitempty"`
	IsJSON          bool            `json:"isJson,omitempty"`
	Style           json.RawMessage `json:"style,omitempty"`
	Facets          []Facet         `json:"facets,omitempty"`
	AllowHTMLInText bool            `json:"allowHtmlInText,omitempty"`
	Error           string          `json:"error,omitempty"`
}
