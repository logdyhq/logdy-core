// Package columns compiles and runs the column handlers that the Web UI defines
// in its layout, in the Logdy process.
//
// The handlers are the small TypeScript functions a user writes to turn a log
// line into a table cell (see logdy-ui's config.ts). Historically they were
// transpiled and executed in the browser, which meant the server could not say
// what a row looked like: an agent reading the API got the raw line, while a
// human reading the UI got the columns. This package is the single
// implementation: the same source, the same wrapper, evaluated in Go, so the API
// and the UI can agree on what a cell is.
package columns

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/logdyhq/logdy-core/models"

	"github.com/dop251/goja"
	"github.com/evanw/esbuild/pkg/api"
)

// DefaultRecordTimeout bounds how long one record may spend in user code. A
// handler with an accidental infinite loop must not hang the request.
const DefaultRecordTimeout = 100 * time.Millisecond

// Facet mirrors the UI's facet shape.
type Facet struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Cell is one rendered column value. The field names match the UI's CellHandler
// so a client can use the same rendering code for API and WebSocket rows.
type Cell struct {
	Text            string          `json:"text,omitempty"`
	IsJSON          bool            `json:"isJson,omitempty"`
	Style           json.RawMessage `json:"style,omitempty"`
	Facets          []Facet         `json:"facets,omitempty"`
	AllowHTMLInText bool            `json:"allowHtmlInText,omitempty"`
	Error           string          `json:"error,omitempty"`
}

// Column describes one configured column.
type Column struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type handler struct {
	column  Column
	faceted bool
	fn      goja.Callable
}

// Set is a compiled, ready to run collection of column handlers.
//
// A goja runtime is not safe for concurrent use, so EvaluateMany serialises on a
// mutex. Pages are small (a few hundred records), so this is a cheap way to keep
// one runtime instead of one per request.
type Set struct {
	mu       sync.Mutex
	vm       *goja.Runtime
	columns  []Column
	handlers []handler
	timeout  time.Duration
}

// layout is the subset of the UI layout file this package needs.
type layout struct {
	Columns []struct {
		ID            string `json:"id"`
		Name          string `json:"name"`
		HandlerTsCode string `json:"handlerTsCode"`
		Faceted       bool   `json:"faceted"`
		Hidden        bool   `json:"hidden"`
	} `json:"columns"`
}

// Compile parses a UI layout document (logdy.config.json) and compiles every
// column handler. A layout without columns yields a nil Set: there is nothing to
// compute and no reason to pay for a JS runtime.
func Compile(layoutJSON []byte) (*Set, error) {
	if len(strings.TrimSpace(string(layoutJSON))) == 0 {
		return nil, nil
	}

	var parsed layout
	if err := json.Unmarshal(layoutJSON, &parsed); err != nil {
		return nil, fmt.Errorf("reading layout: %w", err)
	}

	set := &Set{
		vm:      goja.New(),
		timeout: DefaultRecordTimeout,
	}

	for _, col := range parsed.Columns {
		if strings.TrimSpace(col.HandlerTsCode) == "" {
			continue
		}

		id := col.ID
		if id == "" {
			id = col.Name
		}

		js, err := transpile(col.HandlerTsCode)
		if err != nil {
			return nil, fmt.Errorf("column %q: %w", col.Name, err)
		}

		fn, err := compileHandler(set.vm, js)
		if err != nil {
			return nil, fmt.Errorf("column %q: %w", col.Name, err)
		}

		set.columns = append(set.columns, Column{ID: id, Name: col.Name})
		set.handlers = append(set.handlers, handler{
			column:  Column{ID: id, Name: col.Name},
			faceted: col.Faceted,
			fn:      fn,
		})
	}

	if len(set.handlers) == 0 {
		return nil, nil
	}

	return set, nil
}

// transpile turns the user's TypeScript into JavaScript. esbuild is the same
// transformer class the UI uses (typescript's transpile), and it runs once per
// config load, not per record.
func transpile(tsCode string) (string, error) {
	result := api.Transform(tsCode, api.TransformOptions{
		Loader: api.LoaderTS,
		Target: api.ES2015,
	})
	if len(result.Errors) > 0 {
		return "", fmt.Errorf("transpile: %s", result.Errors[0].Text)
	}

	return string(result.Code), nil
}

// compileHandler builds the same wrapper the UI builds in config.ts, including
// its behaviour of stringifying a non-string `text` and turning a throw into an
// error cell, so a handler behaves identically in both places.
func compileHandler(vm *goja.Runtime, js string) (goja.Callable, error) {
	// `new Function(body)` in the UI compiles the body as a function body, so the
	// same text has to be wrapped in a function here rather than run as a program
	// (a bare `return` at program level is a syntax error).
	code := `(function(){return function(line){
		try{
			let fn = ` + js + `
			let out = fn(line)
			if(typeof out.text != 'string'){
				out.text = JSON.stringify(out.text)
			}
			return out
		}catch(e){
			return {error: "Error: "+e.message}
		}
	}})()`

	value, err := vm.RunString(code)
	if err != nil {
		return nil, fmt.Errorf("compile: %w", err)
	}

	fn, ok := goja.AssertFunction(value)
	if !ok {
		return nil, fmt.Errorf("handler is not a function")
	}

	return fn, nil
}

// Columns reports the compiled columns, in layout order.
func (s *Set) Columns() []Column {
	if s == nil {
		return nil
	}

	out := make([]Column, len(s.columns))
	copy(out, s.columns)

	return out
}

// SetTimeout overrides the per-record execution budget (tests use a shorter one).
func (s *Set) SetTimeout(timeout time.Duration) {
	if s == nil || timeout <= 0 {
		return
	}

	s.timeout = timeout
}

// EvaluateMany renders every record. The result index matches the input, and a
// record whose handler failed carries an error cell rather than aborting the
// page: one bad handler must not make the whole read fail.
func (s *Set) EvaluateMany(msgs []models.Message) ([]map[string]Cell, error) {
	if s == nil {
		return nil, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]map[string]Cell, len(msgs))
	for i, msg := range msgs {
		cells, err := s.evaluateLocked(msg)
		if err != nil {
			return nil, err
		}
		out[i] = cells
	}

	return out, nil
}

// Evaluate renders a single record.
func (s *Set) Evaluate(msg models.Message) (map[string]Cell, error) {
	if s == nil {
		return nil, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	return s.evaluateLocked(msg)
}

func (s *Set) evaluateLocked(msg models.Message) (map[string]Cell, error) {
	line, err := lineObject(s.vm, msg)
	if err != nil {
		return nil, err
	}

	cells := make(map[string]Cell, len(s.handlers))

	for _, h := range s.handlers {
		timeout := time.AfterFunc(s.timeout, func() {
			s.vm.Interrupt("handler timed out")
		})

		result, callErr := h.fn(goja.Undefined(), line)
		timeout.Stop()

		if callErr != nil {
			s.vm.ClearInterrupt()

			cells[h.column.ID] = Cell{Error: callErr.Error()}
			continue
		}

		cell := parseCell(result)
		if h.faceted && cell.Error == "" {
			if cell.Text != "" {
				cell.Facets = append(cell.Facets, Facet{Name: h.column.Name, Value: cell.Text})
			}
		}

		cells[h.column.ID] = cell
	}

	return cells, nil
}

// lineObject builds the object the UI hands to a handler: the message shape the
// UI's Message type describes, so an existing handler keeps working unchanged.
func lineObject(vm *goja.Runtime, msg models.Message) (*goja.Object, error) {
	line := map[string]any{
		"id":       msg.Id,
		"seq":      msg.Seq,
		"log_type": int(msg.Mtype),
		"content":  msg.Content,
		"is_json":  msg.IsJson,
		"ts":       msg.Ts,
	}

	if len(msg.JsonContent) > 0 {
		var parsed any
		if err := json.Unmarshal(msg.JsonContent, &parsed); err != nil {
			return nil, fmt.Errorf("record %d has invalid json: %w", msg.Seq, err)
		}
		line["json_content"] = parsed
	}

	if msg.Origin != nil {
		line["origin"] = map[string]any{
			"file":       msg.Origin.File,
			"port":       msg.Origin.Port,
			"api_source": msg.Origin.ApiSource,
		}
	}

	return vm.ToValue(line).(*goja.Object), nil
}

// parseCell converts the object the wrapper returned into a Cell.
//
// Export is used instead of JSON.stringify + json.Unmarshal: the round trip
// through a JSON string costs about two thirds of the per-record time and
// allocates a string per record, which matters when a page renders hundreds of
// them.
func parseCell(value goja.Value) Cell {
	var cell Cell

	if value == nil || goja.IsUndefined(value) || goja.IsNull(value) {
		return cell
	}

	object, ok := value.(*goja.Object)
	if !ok {
		return Cell{Text: value.String()}
	}

	exported, ok := object.Export().(map[string]any)
	if !ok {
		return Cell{Text: value.String()}
	}

	if text, ok := exported["text"].(string); ok {
		cell.Text = text
	} else if exported["text"] != nil {
		cell.Text = fmt.Sprint(exported["text"])
	}

	if isJSON, ok := exported["isJson"].(bool); ok {
		cell.IsJSON = isJSON
	}
	if allowHTML, ok := exported["allowHtmlInText"].(bool); ok {
		cell.AllowHTMLInText = allowHTML
	}
	if message, ok := exported["error"].(string); ok {
		cell.Error = message
	}

	if style, ok := exported["style"]; ok && style != nil {
		if encoded, err := json.Marshal(style); err == nil {
			cell.Style = encoded
		}
	}

	if facets, ok := exported["facets"]; ok && facets != nil {
		if encoded, err := json.Marshal(facets); err == nil {
			var parsed []Facet
			if err := json.Unmarshal(encoded, &parsed); err == nil {
				cell.Facets = parsed
			}
		}
	}

	return cell
}
