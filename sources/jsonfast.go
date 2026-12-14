package sources

import (
	"bytes"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/buger/jsonparser"
	"github.com/logdyhq/logdy-core/models"
	"github.com/logdyhq/logdy-core/modes"
	"github.com/valyala/fastjson"
)

// The JSON ingest path reads only the fields a source's labels and timestamp
// need, straight from the line bytes (jsonparser.EachKeyErr). Every other
// field is read for the sampled records the field inventory sees — the full
// flattened field map is no longer built for every line.
//
// One run has one reader goroutine (the tailer, the journal or the exec
// stream), so the scratch, caches and interning table below are not guarded.

// fieldRef names one value the label computation reads: a wanted JSON field
// (json >= 0) or a filename-derived field of that name (json < 0). A JSON
// value present in the line wins over the filename's (the overlay the full
// path applies by merging the filename fields into the parsed map).
type fieldRef struct {
	json int
	name string
}

type refVal struct {
	b  []byte // a view into the line's JSON value
	s  string // a filename-derived value
	vt jsonparser.ValueType
	ok bool
}

// templateFast is an already parsed label template: a literal, one
// "{field}" reference, or a mix of literals and references.
type templateFast struct {
	raw     string
	literal string
	parts   []templatePart
	single  bool
}

type templatePart struct {
	lit   string
	ref   fieldRef
	isLit bool
}

// levelFast is the compiled level rule map: the exact matches, their digit
// classes and the ranges parsed once instead of on every line.
type levelFast struct {
	exact  map[string]string
	ranges []levelRange
	// digitClass is the "5xx" rule per leading digit, resolved at compile:
	// the lookup would build the key string on every line.
	digitClass [10]string
	hasClass   [10]bool
	modulo     int
	def        string
}

type levelRange struct {
	lo, hi int
	value  string
}

// jsonFast is the compiled JSON ingest path of one run.
type jsonFast struct {
	names []string
	paths [][]string
	vals  []refVal

	tsCandidates []int
	tsFormat     string
	tsBootBase   bool
	tsBootOK     bool
	tsBoot       time.Time

	levelFrom  []fieldRef
	level      levelFast
	levelValue templateFast
	hasLevel   bool

	source  templateFast
	service templateFast
	unit    templateFast

	containerName int
	containerID   int
	systemdUnit   int

	// topLevel maps the wanted names that are a single object key to their
	// slot: the whole wanted set of a plain source (the timestamp candidates,
	// the label fields, the container names) is top-level, and one ObjectEach
	// pass with a direct name lookup is cheaper than matching every path of
	// EveryKey against every key.
	topLevel  map[string]int
	hasNested bool

	filePattern *regexp.Regexp
	files       map[string]*fileFields
	origins     map[originKey]*models.MessageOrigin

	intern      map[string]string
	scratch     []byte
	unescapeBuf []byte

	seen uint64
}

// labelInternMax / labelInternLen bound the run's label value table: short
// repeated values only, like the funnel's own facet interning.
const (
	labelInternMax = 50_000
	labelInternLen = 32
)

type fileFields struct {
	byName map[string]string
}

// originKey identifies one origin object. The strings are stored as their
// data pointers: the label and container values come from this run's interning
// table (or are the filename's per-path strings), so the same content is the
// same pointer. Equal content arriving under another pointer is a cache miss
// and a new entry (the funnel's shareOrigin still shares the value).
type originKey struct {
	file, source, service, unit, level, container, containerID uintptr
}

// originInternMax bounds the run's origin table: a label that is unique per
// line must not grow it forever.
const originInternMax = 4096

func strPtr(s string) uintptr {
	if s == "" {
		return 0
	}
	return uintptr(unsafe.Pointer(unsafe.StringData(s)))
}

// newJSONFast compiles the JSON ingest path for a descriptor's parse and
// label specs. It always succeeds: the fast path mirrors the general parsers,
// including their quirks (the timestamp candidate order, the workspace
// filename overlay, the level rules).
func newJSONFast(d *Descriptor) *jsonFast {
	jf := &jsonFast{
		tsFormat: d.Parse.TsFormat,
	}

	if d.Parse.TsBase == tsBaseBoot {
		jf.tsBootBase = true
		jf.tsBoot, jf.tsBootOK = readBootClock()
	}

	// wanted names: timestamp candidates first, then the label references,
	// then the reader metadata the manager reads by name
	add := func(name string) int {
		for i, n := range jf.names {
			if n == name {
				return i
			}
		}
		jf.names = append(jf.names, name)
		jf.paths = append(jf.paths, strings.Split(name, "."))
		return len(jf.names) - 1
	}

	if d.Parse.TsField != "" {
		jf.tsCandidates = []int{add(d.Parse.TsField)}
	} else {
		for _, name := range wellKnownTsFields {
			jf.tsCandidates = append(jf.tsCandidates, add(name))
		}
	}

	// the label field names: every template placeholder and the level's from list
	referenced := map[string]bool{}
	for _, tmpl := range []string{d.Map.Source, d.Map.Service, d.Map.Unit, d.Map.Level.Value} {
		for _, name := range templateNames(tmpl) {
			referenced[name] = true
		}
	}
	if d.Map.Level.From != "" {
		for _, name := range strings.Split(d.Map.Level.From, ",") {
			referenced[strings.TrimSpace(name)] = true
		}
	}

	if d.Parse.FilePattern != "" {
		if re, err := regexp.Compile(d.Parse.FilePattern); err == nil {
			jf.filePattern = re
			for _, name := range re.SubexpNames() {
				if name != "" {
					referenced[name] = true
				}
			}
		}
	}

	// stable wanted order: sorted names, so two compilations of the same
	// descriptor address the same slots
	labelNames := make([]string, 0, len(referenced))
	for name := range referenced {
		labelNames = append(labelNames, name)
	}
	sort.Strings(labelNames)
	for _, name := range labelNames {
		add(name)
	}

	jf.containerName = add("CONTAINER_NAME")
	jf.containerID = add("CONTAINER_ID")
	jf.systemdUnit = add("_SYSTEMD_UNIT")

	ref := func(name string) fieldRef {
		return fieldRef{json: add(name), name: name}
	}

	jf.source = compileTemplate(d.Map.Source, ref)
	jf.service = compileTemplate(d.Map.Service, ref)
	jf.unit = compileTemplate(d.Map.Unit, ref)

	lv := d.Map.Level
	jf.hasLevel = true
	if lv.From != "" {
		for _, name := range strings.Split(lv.From, ",") {
			jf.levelFrom = append(jf.levelFrom, ref(strings.TrimSpace(name)))
		}
	} else {
		jf.levelValue = compileTemplate(lv.Value, ref)
	}
	jf.level.exact = lv.Rules
	jf.level.modulo = lv.Modulo
	jf.level.def = lv.Default
	for key, rule := range lv.Rules {
		if lo, hi, ok := parseRange(key); ok {
			jf.level.ranges = append(jf.level.ranges, levelRange{lo: lo, hi: hi, value: rule})
			continue
		}
		if len(key) == 3 && key[1] == 'x' && key[2] == 'x' && key[0] >= '0' && key[0] <= '9' {
			jf.level.digitClass[key[0]-'0'] = rule
			jf.level.hasClass[key[0]-'0'] = true
		}
	}
	sort.Slice(jf.level.ranges, func(a, b int) bool {
		if jf.level.ranges[a].lo != jf.level.ranges[b].lo {
			return jf.level.ranges[a].lo < jf.level.ranges[b].lo
		}
		return jf.level.ranges[a].hi < jf.level.ranges[b].hi
	})

	jf.vals = make([]refVal, len(jf.names))
	jf.topLevel = make(map[string]int, len(jf.names))
	for i, path := range jf.paths {
		if len(path) == 1 {
			jf.topLevel[path[0]] = i
		} else {
			jf.hasNested = true
		}
	}
	return jf
}

// templateNames lists the {name} placeholders of a label template.
func templateNames(tmpl string) []string {
	if !strings.ContainsRune(tmpl, '{') {
		return nil
	}
	var out []string
	rest := tmpl
	for {
		start := strings.IndexByte(rest, '{')
		if start < 0 {
			return out
		}
		end := strings.IndexByte(rest[start:], '}')
		if end < 0 {
			return out
		}
		out = append(out, rest[start+1:start+end])
		rest = rest[start+end+1:]
	}
}

func compileTemplate(tmpl string, ref func(string) fieldRef) templateFast {
	names := templateNames(tmpl)
	if names == nil {
		return templateFast{raw: tmpl, literal: tmpl}
	}

	t := templateFast{raw: tmpl}
	if strings.HasPrefix(tmpl, "{") && strings.HasSuffix(tmpl, "}") && len(names) == 1 &&
		strings.IndexByte(tmpl, '}') == len(tmpl)-1 {
		t.single = true
		t.parts = []templatePart{{ref: ref(names[0])}}
		return t
	}

	rest := tmpl
	for {
		start := strings.IndexByte(rest, '{')
		if start < 0 {
			t.parts = append(t.parts, templatePart{lit: rest, isLit: true})
			return t
		}
		end := strings.IndexByte(rest[start:], '}')
		if end < 0 {
			t.parts = append(t.parts, templatePart{lit: rest, isLit: true})
			return t
		}
		if start > 0 {
			t.parts = append(t.parts, templatePart{lit: rest[:start], isLit: true})
		}
		t.parts = append(t.parts, templatePart{ref: ref(rest[start+1 : start+end])})
		rest = rest[start+end+1:]
	}
}

// lineBytes views a line string as bytes for the readers below. The view is
// only valid while the line is (the values are read, never retained).
func lineBytes(s string) []byte {
	if len(s) == 0 {
		return nil
	}
	return unsafe.Slice(unsafe.StringData(s), len(s))
}

// scan reads the wanted fields from one line into jf.vals. Only a line the
// caller validated as JSON is read: EachKeyErr is permissive, so an unvalidated
// read would extract fields from a line the flattened field map rejects as a
// whole (a truncated object would keep the labels its prefix carries).
func (jf *jsonFast) scan(line string, valid bool) {
	for i := range jf.vals {
		jf.vals[i] = refVal{}
	}
	if !valid || len(jf.paths) == 0 {
		return
	}

	if !jf.hasNested {
		_ = jsonparser.ObjectEach(lineBytes(line), func(key, value []byte, vt jsonparser.ValueType, _ int) error {
			idx, ok := jf.topLevel[string(key)]
			if !ok {
				return nil
			}
			jf.vals[idx] = refVal{b: value, vt: vt, ok: true}
			return nil
		})
		return
	}

	_ = jsonparser.EachKeyErr(lineBytes(line), func(idx int, value []byte, vt jsonparser.ValueType, err error) error {
		if err != nil {
			return nil
		}
		if idx >= 0 && idx < len(jf.vals) {
			jf.vals[idx] = refVal{b: value, vt: vt, ok: true}
		}
		return nil
	}, jf.paths...)
}

// timestamp is the line's event time: the first parseable timestamp candidate,
// the same order the field-map parser tries them in.
func (jf *jsonFast) timestamp() (time.Time, bool) {
	for _, idx := range jf.tsCandidates {
		v := jf.vals[idx]
		if !v.ok || len(v.b) == 0 {
			continue
		}
		b := v.b
		if bytes.IndexByte(b, '\\') >= 0 {
			unescaped, ok := jf.unescape(b)
			if !ok {
				continue
			}
			b = unescaped
		}
		if t, ok := parseTsBytes(b, jf.tsFormat); ok {
			if jf.tsBootBase && jf.tsBootOK {
				t = jf.tsBoot.Add(t.Sub(time.Unix(0, 0)))
			}
			return t, true
		}
	}
	return time.Time{}, false
}

// value resolves one reference exactly as the flattened field map holds it:
// a string is unescaped, an array minified, a number or bool literal text, a
// null empty, and an object only as "{}" (a non-empty object is flattened
// into its children, the parent key does not exist). A missing or empty field
// falls back to the filename-derived one, the overlay the full path applies.
func (jf *jsonFast) value(ref fieldRef, file *fileFields) refVal {
	if ref.json >= 0 && ref.json < len(jf.vals) {
		if v := jf.vals[ref.json]; v.ok {
			switch v.vt {
			case jsonparser.Object:
				if len(bytes.TrimSpace(v.b)) <= 2 {
					return refVal{s: "{}", ok: true}
				}
			case jsonparser.Null:
				return refVal{ok: true}
			case jsonparser.String:
				if bytes.IndexByte(v.b, '\\') >= 0 {
					if unescaped, ok := jf.unescape(v.b); ok {
						return refVal{b: unescaped, vt: v.vt, ok: true}
					}
				}
				if len(v.b) > 0 {
					return v
				}
			default:
				if len(v.b) > 0 {
					return v
				}
			}
		}
	}
	if file != nil {
		if s, ok := file.byName[ref.name]; ok && s != "" {
			return refVal{s: s, ok: true}
		}
	}
	return refVal{}
}

// valueString renders a referenced value as an interned string: the JSON
// string form (unescaped), numbers and bools as their literal text, an array
// or object as the minified JSON text (the flattened field map's rendering).
func (jf *jsonFast) valueString(ref fieldRef, file *fileFields) string {
	v := jf.value(ref, file)
	if !v.ok {
		return ""
	}
	if v.b == nil {
		return v.s
	}
	return jf.bytesString(v.b, true)
}

// bytesString turns a JSON value's bytes into a shared string. A JSON string
// is unescaped; an array or object is minified like the field map does.
func (jf *jsonFast) bytesString(b []byte, minifyContainers bool) string {
	if minifyContainers && len(b) > 0 && (b[0] == '[' || b[0] == '{') && bytes.IndexAny(b, " \t\n\r") >= 0 {
		return jf.internString(minifyJSONRaw(b))
	}
	return jf.internBytes(b)
}

func (jf *jsonFast) renderTemplate(t templateFast, file *fileFields) string {
	if len(t.parts) == 0 {
		return t.literal
	}
	if t.single {
		v := jf.value(t.parts[0].ref, file)
		if !v.ok {
			return ""
		}
		if v.b == nil {
			return v.s
		}
		return jf.bytesString(v.b, true)
	}

	var b strings.Builder
	for _, part := range t.parts {
		if part.isLit {
			b.WriteString(part.lit)
			continue
		}
		v := jf.value(part.ref, file)
		if !v.ok {
			continue
		}
		if v.b == nil {
			b.WriteString(v.s)
			continue
		}
		b.WriteString(jf.bytesString(v.b, true))
	}
	return jf.internString(b.String())
}

// labels computes the source labels for the line: the templates over the
// line's values and the filename's, and the level rules.
func (jf *jsonFast) labels(file *fileFields) Labels {
	labs := Labels{
		Source:  jf.renderTemplate(jf.source, file),
		Service: jf.renderTemplate(jf.service, file),
		Unit:    jf.renderTemplate(jf.unit, file),
	}
	if labs.Source == "" {
		labs.Source = jf.source.raw
	}
	labs.Level = jf.levelOf(file)
	return labs
}

func (jf *jsonFast) levelOf(file *fileFields) string {
	if len(jf.levelFrom) > 0 {
		for _, ref := range jf.levelFrom {
			// an empty value is absent for the rule: the next field in the
			// list gets its turn
			if v := jf.value(ref, file); v.ok && (len(v.b) > 0 || v.s != "") {
				if v.b == nil {
					return jf.mapLevel(v.s)
				}
				return jf.mapLevelBytes(v.b)
			}
		}
		return jf.mapLevel("")
	}
	return jf.renderTemplate(jf.levelValue, file)
}

// mapLevel applies the level rules to one field value: the exact match, the
// digit class ("5xx"), then the ranges, then the default.
func (jf *jsonFast) mapLevel(value string) string {
	if value == "" {
		return jf.level.def
	}
	v := strings.ToLower(strings.TrimSpace(value))
	if jf.level.modulo > 0 {
		if n, err := strconv.Atoi(v); err == nil {
			v = strconv.Itoa(((n % jf.level.modulo) + jf.level.modulo) % jf.level.modulo)
		}
	}
	if rule, ok := jf.level.exact[v]; ok {
		return rule
	}
	if len(v) > 0 && v[0] >= '0' && v[0] <= '9' && jf.level.hasClass[v[0]-'0'] && isDigits(v) {
		return jf.level.digitClass[v[0]-'0']
	}
	for _, r := range jf.level.ranges {
		if n, err := strconv.Atoi(v); err == nil && n >= r.lo && n <= r.hi {
			return r.value
		}
	}
	return jf.level.def
}

// mapLevelBytes is mapLevel for a JSON value, without copying the value into
// a string for the map lookups. A non-ASCII value takes the string path: the
// rules compare case-insensitively the Go way.
func (jf *jsonFast) mapLevelBytes(b []byte) string {
	trimmed := bytes.TrimSpace(b)
	for _, c := range trimmed {
		if c >= 0x80 {
			return jf.mapLevel(string(trimmed))
		}
	}

	lower := jf.lowerASCII(trimmed)
	if len(lower) == 0 {
		return jf.level.def
	}
	if jf.level.modulo > 0 {
		if n, ok := atoiBytes(lower); ok {
			lower = strconv.AppendInt(jf.scratch[:0], ((n%int64(jf.level.modulo))+int64(jf.level.modulo))%int64(jf.level.modulo), 10)
			jf.scratch = lower
		}
	}
	if rule, ok := jf.level.exact[string(lower)]; ok {
		return rule
	}
	if lower[0] >= '0' && lower[0] <= '9' && jf.level.hasClass[lower[0]-'0'] && isDigitsBytes(lower) {
		return jf.level.digitClass[lower[0]-'0']
	}
	for _, r := range jf.level.ranges {
		if n, ok := atoiBytes(lower); ok && int(n) >= r.lo && int(n) <= r.hi {
			return r.value
		}
	}
	return jf.level.def
}

// lowerASCII lowercases ASCII letters of a trimmed value into a reusable
// buffer: the same comparison the rules make, without a per-line string.
func (jf *jsonFast) lowerASCII(b []byte) []byte {
	out := jf.scratch[:0]
	for _, c := range b {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out = append(out, c)
	}
	jf.scratch = out
	return out
}

func isDigitsBytes(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, c := range b {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// atoiBytes parses a decimal integer of the value bytes.
func atoiBytes(b []byte) (int64, bool) {
	if len(b) == 0 {
		return 0, false
	}
	neg := false
	i := 0
	if b[0] == '-' {
		neg = true
		i = 1
	}
	if i == len(b) {
		return 0, false
	}
	var n int64
	for ; i < len(b); i++ {
		c := b[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		if n > (1<<63-1-9)/10 {
			return 0, false
		}
		n = n*10 + int64(c-'0')
	}
	if neg {
		n = -n
	}
	return n, true
}

// fileFieldsFor matches the filename pattern for one path, once per line's
// path (the tailer emits many lines from the same file).
func (jf *jsonFast) fileFieldsFor(path string) *fileFields {
	if jf.filePattern == nil || path == "" {
		return nil
	}
	if f, ok := jf.files[path]; ok {
		return f
	}
	var f *fileFields
	if m := jf.filePattern.FindStringSubmatch(filepath.Base(path)); m != nil {
		f = &fileFields{byName: map[string]string{}}
		for i, name := range jf.filePattern.SubexpNames() {
			if i > 0 && name != "" {
				f.byName[name] = m[i]
			}
		}
	}
	if jf.files == nil {
		jf.files = map[string]*fileFields{}
	}
	jf.files[path] = f
	return f
}

// origin returns the shared origin for one line: the file, the labels and the
// container metadata. A file logs a handful of label combinations, so the
// cache holds a few entries and the rows share one origin object.
func (jf *jsonFast) origin(path string, file *fileFields, labs Labels) *models.MessageOrigin {
	container := jf.valueString(fieldRef{json: jf.containerName, name: "CONTAINER_NAME"}, file)
	containerID := jf.valueString(fieldRef{json: jf.containerID, name: "CONTAINER_ID"}, file)
	key := originKey{
		file: strPtr(path), source: strPtr(labs.Source), service: strPtr(labs.Service),
		unit: strPtr(labs.Unit), level: strPtr(labs.Level),
		container: strPtr(container), containerID: strPtr(containerID),
	}
	if o, ok := jf.origins[key]; ok {
		return o
	}
	o := &models.MessageOrigin{
		File: path, Source: labs.Source, Service: labs.Service, Unit: labs.Unit,
		Level: labs.Level, Container: container, ContainerId: containerID,
	}
	if jf.origins == nil {
		jf.origins = map[originKey]*models.MessageOrigin{}
	}
	if len(jf.origins) < originInternMax {
		jf.origins[key] = o
	}
	return o
}

// systemdUnitOf names the journal unit a line belongs to, for the field
// inventory's item key.
func (jf *jsonFast) systemdUnitOf(file *fileFields) string {
	return jf.valueString(fieldRef{json: jf.systemdUnit, name: "_SYSTEMD_UNIT"}, file)
}

// sample reports whether the field inventory should see this record: every
// record of the first few hundred, then one in sixty-four. The inventory is a
// wizard aid (presence, kind, a few samples), not part of any record.
func (jf *jsonFast) sample() bool {
	jf.seen++
	return jf.seen <= 256 || jf.seen%64 == 0
}

// LineCount is the number of lines the sampler has seen, for tests.
func (jf *jsonFast) LineCount() uint64 { return jf.seen }

func (jf *jsonFast) internBytes(b []byte) string {
	if len(b) > labelInternLen {
		return string(b)
	}
	if v, ok := jf.intern[string(b)]; ok {
		return v
	}
	v := string(b)
	if jf.intern == nil {
		jf.intern = make(map[string]string, 64)
	}
	if len(jf.intern) < labelInternMax {
		jf.intern[v] = v
	}
	return v
}

func (jf *jsonFast) internString(v string) string {
	if len(v) > labelInternLen {
		return v
	}
	if shared, ok := jf.intern[v]; ok {
		return shared
	}
	if jf.intern == nil {
		jf.intern = make(map[string]string, 64)
	}
	if len(jf.intern) < labelInternMax {
		jf.intern[v] = v
	}
	return v
}

// unescape resolves JSON escapes into a reusable buffer.
func (jf *jsonFast) unescape(b []byte) ([]byte, bool) {
	out, err := jsonparser.Unescape(b, jf.unescapeBuf[:0])
	if err != nil {
		return nil, false
	}
	jf.unescapeBuf = out
	return out, true
}

// handleJSONLine is handleLine for a JSON source: the timestamp, the labels
// and the origin come from the wanted-fields byte scan; the field inventory
// sees a sample of the records.
func (r *run) handleJSONLine(m *Manager, ev lineEvent) {
	jf := r.jsonFast
	line := ev.raw
	// a raw ANSI escape inside the line makes it invalid JSON, so a clean line
	// is the only one worth validating; the producer reuses the verdict (and
	// skips its own validate) when nothing stripped the line
	clean := strings.IndexByte(line, 0x1b) < 0
	valid := clean && fastjson.Validate(line) == nil
	jf.scan(line, valid)

	ts := time.Now()
	if ev.tsOK {
		ts = ev.ts
	}
	if t, ok := jf.timestamp(); ok {
		ts = t
	}

	file := jf.fileFieldsFor(ev.path)
	labs := jf.labels(file)

	item := ev.path
	if item == "" {
		item = jf.systemdUnitOf(file)
	}

	if jf.sample() {
		// the field inventory: the full flattened map, on a sample
		parsed := r.parser(line)
		if parsed.Fields != nil {
			if file != nil {
				for i, name := range jf.filePattern.SubexpNames() {
					if i > 0 && name != "" && parsed.Fields[name] == "" {
						parsed.Fields[name] = file.byName[name]
					}
				}
			}
			m.observeFields(r.desc.Source, item, parsed.Fields)
			if parsed.Free != nil {
				parsed.Free(parsed.Fields)
			}
		}
	}

	r.lines.Add(1)
	r.noteIngested(ev.path)

	origin := jf.origin(ev.path, file, labs)
	stripped := modes.DisableANSICodeStripping || clean
	srcRef := models.ContentRef{}
	if ev.srcRef.Seg != 0 && stripped {
		srcRef = ev.srcRef
	} else if ev.srcRef.Seg != 0 {
		m.Sources.Release(uint32(-int(ev.srcRef.Seg)))
	}

	if stripped {
		modes.ProduceMessageParsedLineValidated(m.ch, line, LogType(labs.Level), origin, ts, srcRef, valid)
		return
	}
	modes.ProduceMessageParsedLine(m.ch, line, LogType(labs.Level), origin, ts, srcRef)
}
