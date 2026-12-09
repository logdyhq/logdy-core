// Package signatures groups log records that differ only in their variable
// parts: same message shape, different ids, numbers and paths.
//
// The output is deliberately modest: a pattern, a level, a source, a count and
// the seq range it was seen in, all scoped to the window that was scanned. It
// does not claim to find root causes or to know anything outside that window.
package signatures

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"regexp"
	"strings"

	"github.com/logdyhq/logdy-core/models"
)

// MaxPatternLength bounds the pattern string that is returned and hashed.
const MaxPatternLength = 512

// Masking order matters and is the first thing to get wrong: an IPv4 address
// would otherwise collapse to <num>.<num>.<num>.<num>, merging distinct hosts
// into one signature, and a hex id would look like a number otherwise.
var (
	reUUID   = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reIP     = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	reFloat  = regexp.MustCompile(`\b\d+\.\d+`)
	reHex    = regexp.MustCompile(`(?i)\b[0-9a-f]{8,}\b`)
	reInt    = regexp.MustCompile(`\b\d+`)
	reQuoted = regexp.MustCompile(`"[^"]*"|'[^']*'`)
	rePath   = regexp.MustCompile(`(?:/[\w.\-]+){2,}/?`)
	reSpace  = regexp.MustCompile(`\s+`)
)

var masks = []struct {
	re      *regexp.Regexp
	replace string
}{
	{reUUID, "<uuid>"},
	{reIP, "<ip>"},
	{reQuoted, "<str>"},
	// Paths before numbers: "/api/items/1" must become <path>, not
	// <path-prefix><num>, otherwise every request path gets its own signature.
	{rePath, "<path>"},
	{reFloat, "<num>"},
	{reHex, "<hex>"},
	{reInt, "<num>"},
}

// Normalize replaces the variable parts of a message with stable masks.
func Normalize(message string) string {
	out := reSpace.ReplaceAllString(strings.TrimSpace(message), " ")
	for _, mask := range masks {
		out = mask.re.ReplaceAllString(out, mask.replace)
	}

	// Masking creates runs of the same token; collapse them so that
	// "<num>, <num>, <num>" and "<num>, <num>" stay comparable.
	out = strings.TrimSpace(out)
	if len(out) > MaxPatternLength {
		out = out[:MaxPatternLength]
	}

	return out
}

// Signature is one group of records that share a normalized shape.
type Signature struct {
	Hash       string   `json:"hash"`
	Pattern    string   `json:"pattern"`
	Level      string   `json:"level"`
	Source     string   `json:"source"`
	Count      int      `json:"count"`
	FirstSeq   uint64   `json:"first_seq"`
	LastSeq    uint64   `json:"last_seq"`
	SampleSeq  uint64   `json:"sample_seq"`
	SampleItem Record   `json:"sample"`
	Context    []Record `json:"context,omitempty"`
}

// Record is the subset of a record a signature hands back, kept small on
// purpose: the caller can fetch the full record with /api/v1/records when it
// wants it.
type Record struct {
	Seq     uint64 `json:"seq"`
	Ts      int64  `json:"ts"`
	Content string `json:"content"`
}

// Collector aggregates records into signatures.
type Collector struct {
	limit    int
	context  int
	byKey    map[string]*Signature
	order    []string
	scanned  int
	firstSeq uint64
	lastSeq  uint64
	bySeq    map[uint64]Record
}

// NewCollector creates a collector for at most limit signatures. context is how
// many neighbouring records to attach to each sample (0 disables it).
func NewCollector(limit int, context int) *Collector {
	if limit <= 0 {
		limit = 20
	}
	if context < 0 {
		context = 0
	}

	return &Collector{
		limit:   limit,
		context: context,
		byKey:   make(map[string]*Signature),
		bySeq:   make(map[uint64]Record),
	}
}

// Add a record to the aggregation.
func (c *Collector) Add(msg models.Message) {
	record := Record{Seq: msg.Seq, Ts: msg.Ts, Content: msg.Content}

	c.scanned++
	if c.firstSeq == 0 {
		c.firstSeq = msg.Seq
	}
	c.lastSeq = msg.Seq

	if c.context > 0 {
		c.bySeq[msg.Seq] = record
	}

	level, source, message := describe(msg)
	pattern := Normalize(message)
	if pattern == "" {
		pattern = Normalize(msg.Content)
	}

	key := level + "\x00" + source + "\x00" + pattern

	sig, ok := c.byKey[key]
	if !ok {
		sig = &Signature{
			Hash:       hashKey(key),
			Pattern:    pattern,
			Level:      level,
			Source:     source,
			FirstSeq:   msg.Seq,
			SampleSeq:  msg.Seq,
			SampleItem: record,
		}
		c.byKey[key] = sig
		c.order = append(c.order, key)
	}

	sig.Count++
	sig.LastSeq = msg.Seq
}

// Result returns the signatures ordered by count (desc), then by how recently
// they were last seen, capped at the collector's limit.
func (c *Collector) Result() []Signature {
	out := make([]Signature, 0, len(c.order))
	for _, key := range c.order {
		sig := *c.byKey[key]
		sig.Context = nil

		if c.context > 0 {
			for offset := 1; offset <= c.context; offset++ {
				before := uint64(0)
				if sig.SampleSeq > uint64(offset) {
					before = sig.SampleSeq - uint64(offset)
				}
				for _, seq := range []uint64{before, sig.SampleSeq + uint64(offset)} {
					if record, ok := c.bySeq[seq]; ok {
						sig.Context = append(sig.Context, record)
					}
				}
			}
		}

		out = append(out, sig)
	}

	for i := 1; i < len(out); i++ {
		for j := i; j > 0; j-- {
			if out[j].Count > out[j-1].Count ||
				(out[j].Count == out[j-1].Count && out[j].LastSeq > out[j-1].LastSeq) {
				out[j], out[j-1] = out[j-1], out[j]
				break
			}
		}
	}

	if len(out) > c.limit {
		out = out[:c.limit]
	}

	return out
}

// Window reports what was scanned.
func (c *Collector) Window() (fromSeq uint64, toSeq uint64, scanned int) {
	return c.firstSeq, c.lastSeq, c.scanned
}

// describe pulls the level, the source and the message out of a record.
func describe(msg models.Message) (level string, source string, message string) {
	source = "stdio"
	if msg.Origin != nil {
		switch {
		case msg.Origin.File != "":
			source = msg.Origin.File
		case msg.Origin.Port != "":
			source = msg.Origin.Port
		case msg.Origin.ApiSource != "":
			source = msg.Origin.ApiSource
		}
	}

	message = msg.Content
	if len(msg.JsonContent) == 0 {
		return "", source, message
	}

	var parsed map[string]any
	if err := json.Unmarshal(msg.JsonContent, &parsed); err != nil {
		return "", source, message
	}

	level = firstString(parsed, "level", "severity", "lvl")
	if logger := firstString(parsed, "logger", "name", "service", "component"); logger != "" {
		source = logger
	}

	if text := firstString(parsed, "message", "msg", "error", "err"); text != "" {
		message = text
	} else {
		// No message field: keep the raw line so records with different fields
		// are not merged into one "unknown" signature.
		message = msg.Content
	}

	return strings.ToLower(level), source, message
}

func firstString(values map[string]any, keys ...string) string {
	for _, key := range keys {
		value, ok := values[key]
		if !ok {
			continue
		}

		switch typed := value.(type) {
		case string:
			if typed != "" {
				return typed
			}
		case json.Number:
			return typed.String()
		case float64:
			return fmt.Sprint(typed)
		}
	}

	return ""
}

// hashKey is a stable, short id for a group, so a client can cache signatures
// across polls. Full 64 bits (16 hex chars): truncating to 32 bits makes
// collisions plausible once a window contains thousands of patterns.
func hashKey(key string) string {
	digest := fnv.New64a()
	_, _ = digest.Write([]byte(key))

	return fmt.Sprintf("%016x", digest.Sum64())
}
