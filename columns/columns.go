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
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/logdyhq/logdy-core/models"

	"github.com/dop251/goja"
	"github.com/evanw/esbuild/pkg/api"
)

// DefaultRecordTimeout bounds how long one record may spend in user code. A
// handler with an accidental infinite loop must not hang the request.
const DefaultRecordTimeout = 100 * time.Millisecond

// Cell is a rendered column value. The type lives in models so a message can
// carry rendered cells on the wire; these aliases keep the package's own API
// readable.
type Cell = models.Cell

// Facet is one filterable value a column contributes.
type Facet = models.Facet

// Column describes one configured column.
type Column struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type handler struct {
	column  Column
	faceted bool
	fn      goja.Callable // nil for declarative columns
	extract *extractSpec  // nil for JS columns
}

// middleware transforms a whole message (it can rewrite content, json_content
// or ts), so unlike a column it has to run before the message is buffered.
type middleware struct {
	name string
	fn   goja.Callable
}

// Set is a compiled, ready to run collection of column handlers.
//
// A goja runtime is not safe for concurrent use, so EvaluateMany serialises on a
// mutex. Pages are small (a few hundred records), so this is a cheap way to keep
// one runtime instead of one per request.
type Set struct {
	mu          sync.Mutex
	vm          *goja.Runtime
	columns     []Column
	handlers    []handler
	middlewares []middleware
	timeout     time.Duration
	// epoch identifies this compilation. Records keep the epoch of the layout
	// that indexed their facets, so a reload can be detected.
	epoch uint64
	// hasJS reports whether any handler needs the JS runtime; a fully
	// declarative set skips building line objects entirely.
	hasJS bool
	// parser is the layout's per-line plain-text parser (nil when the
	// layout has none); tsExtract is the timestamp column used to stamp the
	// rows a parser produces.
	parser    goja.Callable
	hasParser bool
	tsExtract *extractSpec

	// faceted counts the columns that produce facets. Without any, a buffer has
	// nothing to index and paying for a JS call per record would be waste.
	faceted int
	// facetJS counts the faceted JavaScript handlers: only those need the goja
	// line object built at ingest (a JS column that is not faceted runs at
	// read time, not here).
	facetJS int
	// facetFast is the one-pass byte extraction for declarative faceted
	// columns: the compiled columns, their unique paths and the scratch the
	// pass works in. facetFastOK says every faceted column qualifies.
	facetFast      []facetFastCol
	facetFastPaths [][]string
	facetFastOK    bool
	facetVals      []facetFastVal
	facetOut       []models.Facet
	facetIntern    map[string]string
	unescapeBuf    []byte
	// evalFast is the same idea for the read-side rendering (Evaluate): every
	// column declarative, read from the record's bytes in one pass.
	evalFastCols  []evalFastCol
	evalFastPaths [][]string
	evalFastOK    bool
	evalVals      []facetFastVal
}

var setEpoch atomic.Uint64

// HasParser reports whether the layout has a per-line plain-text parser.
func (s *Set) HasParser() bool { return s != nil && s.hasParser }

// ParseLine runs the layout's per-line parser on one plain-text line. It
// returns the fields as JSON and, when the layout has a timestamp column,
// the timestamp the parsed fields carry in milliseconds (0 = unresolved).
func (s *Set) ParseLine(line string) ([]byte, int64) {
	if s == nil || !s.hasParser || s.parser == nil {
		return nil, 0
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	timer := time.AfterFunc(s.timeout, func() {
		s.vm.Interrupt("line parser timed out")
	})
	defer func() {
		timer.Stop()
		s.vm.ClearInterrupt()
	}()

	result, err := s.parser(goja.Undefined(), s.vm.ToValue(line))
	if err != nil || goja.IsUndefined(result) || goja.IsNull(result) {
		return nil, 0
	}
	object, ok := result.Export().(map[string]any)
	if !ok || len(object) == 0 {
		return nil, 0
	}
	payload, err := json.Marshal(object)
	if err != nil {
		return nil, 0
	}

	var tsMillis int64
	if s.tsExtract != nil {
		if value, found := walkSegments(object, s.tsExtract.segments); found {
			if parsed, err := s.tsExtract.parseTime(value); err == nil {
				tsMillis = parsed.UnixMilli()
			}
		}
	}
	return payload, tsMillis
}

// Epoch identifies the compilation of this layout. Two Sets compiled from the
// same document are still different epochs: handlers are re-created, so cached
// values must be recomputed.
func (s *Set) Epoch() uint64 { return s.epoch }

// HasFaceted reports whether any column produces facets.
func (s *Set) HasFaceted() bool { return s != nil && s.faceted > 0 }

// layout is the subset of the UI layout file this package needs.
type layout struct {
	Settings struct {
		Middlewares []struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			HandlerTsCode string `json:"handlerTsCode"`
		} `json:"middlewares"`
	} `json:"settings"`
	// Parser is the optional per-line parser: a JS function that turns one
	// plain-text line into an object of fields, which the declarative columns
	// and facets then read like any JSON record.
	Parser struct {
		TsCode string `json:"tsCode"`
	} `json:"parser"`
	Columns []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		// From/Type/DateFormat are the declarative spec: a dotted path into
		// the record with its type and optional date layout. A column with a
		// spec needs no handlerTsCode — and never pays for JavaScript.
		From          string `json:"from"`
		Type          string `json:"type"`
		DateFormat    string `json:"dateFormat"`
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
		epoch:   setEpoch.Add(1),
	}

	if strings.TrimSpace(parsed.Parser.TsCode) != "" {
		value, err := runCompile(set.vm, "("+parsed.Parser.TsCode+")", set.timeout)
		if err != nil {
			return nil, fmt.Errorf("parser: %w", err)
		}
		fn, ok := goja.AssertFunction(value)
		if !ok {
			return nil, fmt.Errorf("parser: the code must be a function (line) => ({...})")
		}
		set.parser = fn
		set.hasParser = true
		set.hasJS = true
	}

	facetFastOK := true
	evalFastOK := true

	for _, col := range parsed.Columns {
		id := col.ID
		if id == "" {
			id = col.Name
		}

		if strings.TrimSpace(col.From) != "" {
			// a declarative column: a path and a type, no JavaScript
			extract, err := compileExtract(col.From, col.Type, col.DateFormat)
			if err != nil {
				return nil, fmt.Errorf("column %q: %w", col.Name, err)
			}
			if col.Faceted {
				set.faceted++
				if !set.addFacetFast(col.Name, extract) {
					facetFastOK = false
				}
			}
			if !set.addEvalFast(id, col.Name, col.Faceted, extract) {
				evalFastOK = false
			}
			set.columns = append(set.columns, Column{ID: id, Name: col.Name})
			if col.Type == "timestamp" && set.tsExtract == nil {
				set.tsExtract = extract
			}
			set.handlers = append(set.handlers, handler{
				column:  Column{ID: id, Name: col.Name},
				faceted: col.Faceted,
				extract: extract,
			})
			continue
		}

		if strings.TrimSpace(col.HandlerTsCode) == "" {
			continue
		}

		js, err := transpile(col.HandlerTsCode)
		if err != nil {
			return nil, fmt.Errorf("column %q: %w", col.Name, err)
		}

		fn, err := compileHandler(set.vm, js)
		if err != nil {
			return nil, fmt.Errorf("column %q: %w", col.Name, err)
		}

		if col.Faceted {
			set.faceted++
			set.facetJS++
			facetFastOK = false
		}
		evalFastOK = false

		set.hasJS = true
		set.columns = append(set.columns, Column{ID: id, Name: col.Name})
		set.handlers = append(set.handlers, handler{
			column:  Column{ID: id, Name: col.Name},
			faceted: col.Faceted,
			fn:      fn,
		})
	}

	set.facetFastOK = facetFastOK && set.faceted > 0 && len(set.facetFast) == set.faceted
	if set.facetFastOK {
		set.facetVals = make([]facetFastVal, len(set.facetFastPaths))
		set.facetOut = make([]models.Facet, 0, len(set.facetFast))
	}
	set.evalFastOK = evalFastOK && len(set.evalFastCols) > 0
	if set.evalFastOK {
		set.evalVals = make([]facetFastVal, len(set.evalFastPaths))
	}

	for _, mw := range parsed.Settings.Middlewares {
		if strings.TrimSpace(mw.HandlerTsCode) == "" {
			continue
		}

		js, err := transpile(mw.HandlerTsCode)
		if err != nil {
			return nil, fmt.Errorf("middleware %q: %w", mw.Name, err)
		}

		fn, err := compileMiddleware(set.vm, js)
		if err != nil {
			return nil, fmt.Errorf("middleware %q: %w", mw.Name, err)
		}

		name := mw.Name
		if name == "" {
			name = mw.ID
		}

		set.middlewares = append(set.middlewares, middleware{name: name, fn: fn})
	}

	if len(set.handlers) == 0 && len(set.middlewares) == 0 {
		return nil, nil
	}

	return set, nil
}

// HasMiddlewares reports whether the layout defines line middlewares.
func (s *Set) HasMiddlewares() bool {
	if s == nil {
		return false
	}

	return len(s.middlewares) > 0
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

// errCompileTimeout is the interrupt a layout's top-level code is stopped with:
// the parser and the handler wrappers are evaluated at compile time, and a
// layout with a top-level loop used to hang the compile (and every reader
// waiting on the loader's mutex) forever.
var errCompileTimeout = errors.New("layout code timed out while compiling")

// runCompile evaluates the layout's top-level code with a deadline.
func runCompile(vm *goja.Runtime, code string, d time.Duration) (goja.Value, error) {
	if d <= 0 {
		d = DefaultRecordTimeout
	}
	timer := time.AfterFunc(d, func() { vm.Interrupt(errCompileTimeout) })
	defer timer.Stop()
	value, err := vm.RunString(code)
	if err != nil {
		vm.ClearInterrupt()
	}
	return value, err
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

	value, err := runCompile(vm, code, DefaultRecordTimeout)
	if err != nil {
		return nil, fmt.Errorf("compile: %w", err)
	}

	fn, ok := goja.AssertFunction(value)
	if !ok {
		return nil, fmt.Errorf("handler is not a function")
	}

	return fn, nil
}

// compileMiddleware builds the UI's middleware wrapper: a throw returns the line
// unchanged (the UI logs and keeps going), and returning null drops the line.
func compileMiddleware(vm *goja.Runtime, js string) (goja.Callable, error) {
	code := `(function(){return function(line){
		try{
			let fn = ` + js + `
			return fn(line)
		}catch(e){
			return line
		}
	}})()`

	value, err := runCompile(vm, code, DefaultRecordTimeout)
	if err != nil {
		return nil, fmt.Errorf("compile: %w", err)
	}

	fn, ok := goja.AssertFunction(value)
	if !ok {
		return nil, fmt.Errorf("middleware is not a function")
	}

	return fn, nil
}

// Apply runs the layout middlewares over a message before it is buffered.
//
// Middlewares can rewrite content, json_content, ts or drop the line entirely,
// so they belong on the ingest path: what the API, the download endpoint and the
// UI see must be the transformed record, not the raw one with a client-side
// transformation layered on top.
func (s *Set) Apply(msg models.Message) (models.Message, bool, error) {
	if s == nil || len(s.middlewares) == 0 {
		return msg, true, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	line, err := lineObject(s.vm, msg)
	if err != nil {
		return msg, true, err
	}

	for _, mw := range s.middlewares {
		timer := time.AfterFunc(s.timeout, func() {
			s.vm.Interrupt("middleware timed out")
		})

		result, callErr := mw.fn(goja.Undefined(), line)
		timer.Stop()

		if callErr != nil {
			s.vm.ClearInterrupt()

			return msg, true, fmt.Errorf("middleware %q: %w", mw.name, callErr)
		}

		if result == nil || goja.IsNull(result) || goja.IsUndefined(result) {
			return msg, false, nil
		}

		if object, ok := result.(*goja.Object); ok {
			line = object
		}
	}

	return messageFromLine(msg, line), true, nil
}

// messageFromLine maps the (possibly mutated) JS line back onto a message.
func messageFromLine(original models.Message, line *goja.Object) models.Message {
	exported, ok := line.Export().(map[string]any)
	if !ok {
		return original
	}

	out := original

	if content, ok := exported["content"].(string); ok {
		out.Content = content
	}
	// goja exports integral numbers as int64 and fractional ones as float64, so
	// both have to be accepted: a middleware setting ts to 42 must take effect.
	if ts, ok := numberValue(exported["ts"]); ok {
		out.Ts = ts
	}
	if logType, ok := numberValue(exported["log_type"]); ok {
		out.Mtype = models.LogType(int(logType))
	}
	if isJSON, ok := exported["is_json"].(bool); ok {
		out.IsJson = isJSON
	}

	if jsonContent, ok := exported["json_content"]; ok && jsonContent != nil {
		if encoded, err := json.Marshal(jsonContent); err == nil {
			// Keep the original bytes when the middleware did not change the
			// document: re-marshalling would reorder keys and re-escape strings
			// for no reason.
			if !sameJSON(original.JsonContent, encoded) {
				out.JsonContent = encoded
			}
		}
	}

	if origin, ok := exported["origin"].(map[string]any); ok {
		out.Origin = &models.MessageOrigin{
			File:        stringValue(origin["file"]),
			Port:        stringValue(origin["port"]),
			ApiSource:   stringValue(origin["api_source"]),
			Container:   stringValue(origin["container"]),
			ContainerId: stringValue(origin["container_id"]),
			Source:      stringValue(origin["source"]),
			Service:     stringValue(origin["service"]),
			Unit:        stringValue(origin["unit"]),
			Level:       stringValue(origin["level"]),
		}
	}

	return out
}

// numberValue converts the numeric representations goja exports into an int64.
func numberValue(value any) (int64, bool) {
	switch typed := value.(type) {
	case int64:
		return typed, true
	case int:
		return int64(typed), true
	case float64:
		return int64(typed), true
	case json.Number:
		parsed, err := typed.Int64()
		return parsed, err == nil
	}

	return 0, false
}

func stringValue(value any) string {
	if text, ok := value.(string); ok {
		return text
	}

	return ""
}

// sameJSON reports whether two JSON documents are equal regardless of formatting.
func sameJSON(a, b []byte) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}

	var left, right any
	if err := json.Unmarshal(a, &left); err != nil {
		return false
	}
	if err := json.Unmarshal(b, &right); err != nil {
		return false
	}

	return reflect.DeepEqual(left, right)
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
// EvaluateFacets runs only the faceted column handlers and returns the facet
// values they produced.
//
// The buffer calls this once per message as it arrives, so a query can count
// facets over the whole buffer without running any JavaScript. Facets are the
// only part of a record that has to be computed for every record; cells are a
// presentation detail and stay lazy.
func (s *Set) EvaluateFacets(msg models.Message) ([]models.Facet, error) {
	if s == nil || !s.HasFaceted() {
		return nil, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// The declarative faceted columns read the record's JSON bytes in one
	// pass: no decode into a map, no per-value strings beyond the interned
	// ones. Value shapes the byte pass cannot render (an object printed as a
	// string) fall through to the decoded path below.
	if s.facetFastOK {
		if data := facetData(msg); data != nil {
			if facets, ok := s.facetsFastLocked(data); ok {
				return facets, nil
			}
		}
	}

	// one decode serves every declarative column of this record
	var payload any
	payloadDecoded := false
	extractPayload := func() any {
		if !payloadDecoded {
			payloadDecoded = true
			if msg.IsJson || len(msg.JsonContent) > 0 {
				_ = msg.DecodeJSON(&payload)
			}
		}
		return payload
	}

	var line *goja.Object
	if s.facetJS > 0 {
		var err error
		line, err = lineObject(s.vm, msg)
		if err != nil {
			return nil, err
		}
	}

	var facets []models.Facet

	for _, h := range s.handlers {
		if !h.faceted {
			continue
		}

		var cell Cell
		if h.extract != nil {
			cell = h.extract.cellFrom(extractPayload())
		} else {
			timeout := time.AfterFunc(s.timeout, func() {
				s.vm.Interrupt("handler timed out")
			})

			result, callErr := h.fn(goja.Undefined(), line)
			timeout.Stop()

			if callErr != nil {
				s.vm.ClearInterrupt()
				continue
			}
			cell = parseCell(result)
		}

		if cell.Error != "" || cell.Text == "" {
			continue
		}

		facets = append(facets, cell.Facets...)
		facets = append(facets, models.Facet{Name: h.column.Name, Value: cell.Text})
	}

	return facets, nil
}

func (s *Set) EvaluateMany(msgs []models.Message) ([]map[string]Cell, error) {
	if s == nil {
		return nil, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]map[string]Cell, len(msgs))
	for i, msg := range msgs {
		cells, err := s.evaluateOneLocked(msg)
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

	return s.evaluateOneLocked(msg)
}

// evaluateOneLocked is evaluateLocked with the byte path: a declarative set
// reads its columns from the record's JSON bytes in one pass, the decoded
// path stays for layouts with JavaScript and for value shapes the byte pass
// cannot render exactly.
func (s *Set) evaluateOneLocked(msg models.Message) (map[string]Cell, error) {
	if s.evalFastOK {
		if data := facetData(msg); data != nil {
			if cells, ok := s.evalFastLocked(data); ok {
				return cells, nil
			}
		}
	}
	return s.evaluateLocked(msg)
}

func (s *Set) evaluateLocked(msg models.Message) (map[string]Cell, error) {
	// one decode serves every declarative column of this record
	var payload any
	payloadDecoded := false
	extractPayload := func() any {
		if !payloadDecoded {
			payloadDecoded = true
			if msg.IsJson || len(msg.JsonContent) > 0 {
				_ = msg.DecodeJSON(&payload)
			}
		}
		return payload
	}
	// The line object only exists for JavaScript handlers: a declarative set
	// never pays for building one.
	var line *goja.Object
	if s.hasJS {
		var err error
		line, err = lineObject(s.vm, msg)
		if err != nil {
			return nil, err
		}
	}

	cells := make(map[string]Cell, len(s.handlers))

	for _, h := range s.handlers {
		var cell Cell
		if h.extract != nil {
			cell = h.extract.cellFrom(extractPayload())
		} else {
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
			cell = parseCell(result)
		}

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

	if msg.IsJson || len(msg.JsonContent) > 0 {
		var parsed any
		if err := msg.DecodeJSON(&parsed); err != nil {
			return nil, fmt.Errorf("record %d has invalid json: %w", msg.Seq, err)
		}
		line["json_content"] = parsed
	}

	if msg.Origin != nil {
		line["origin"] = map[string]any{
			"file":         msg.Origin.File,
			"port":         msg.Origin.Port,
			"api_source":   msg.Origin.ApiSource,
			"container":    msg.Origin.Container,
			"container_id": msg.Origin.ContainerId,
			"source":       msg.Origin.Source,
			"service":      msg.Origin.Service,
			"unit":         msg.Origin.Unit,
			"level":        msg.Origin.Level,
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
