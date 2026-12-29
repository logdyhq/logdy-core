package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"
)

// The read tools can answer with far more than the model should get in one
// answer: a page of records, a whole export, a source's field list. A result
// over aiMaxToolResultBytes is paginated rather than truncated: the model gets
// page 1 with a "$page" block, and tool_page fetches the rest. The server stays
// stateless — tool_page re-runs the read-only tool with the same arguments and
// returns another page of its answer.

// aiPageToolName is the AI-only tool that fetches another page of a result.
const aiPageToolName = "tool_page"

var aiPageTool = aiProviderTool{
	Type: "function",
	Function: aiProviderToolDef{
		Name: aiPageToolName,
		Description: "Fetch another page of a tool result that was too big for one answer. " +
			"If a tool result carries a \"$page\" block, pass that block's tool and args and the page you want " +
			"(usually its next_page). Only read-only tools can be paged — a tool that changes the buffer, the sources, " +
			"docker or the configuration must be called again with narrower arguments instead.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"tool": map[string]any{"type": "string", "description": "The tool whose result to page, from $page.tool."},
				"args": map[string]any{"type": "object", "description": "The arguments that tool was called with, from $page.args."},
				"page": map[string]any{"type": "integer", "description": "Page number, 1-based, from $page.next_page / $page.page."},
			},
			"required":             []string{"tool", "args", "page"},
			"additionalProperties": false,
		},
	},
}

// aiPageInfo is the "$page" block a paginated result carries: where this page
// sits among the pages, what the whole result was, and what to pass back to
// tool_page.
type aiPageInfo struct {
	Tool       string         `json:"tool"`
	Args       map[string]any `json:"args,omitempty"`
	Page       int            `json:"page"`
	Pages      int            `json:"pages"`
	NextPage   int            `json:"next_page,omitempty"`
	TotalBytes int            `json:"total_bytes"`
	// JSON answers are paged by their largest array: the items are counted.
	TotalItems int `json:"total_items,omitempty"`
	FirstItem  int `json:"first_item,omitempty"`
	LastItem   int `json:"last_item,omitempty"`
	// Anything else (text, a map of arrays, an item too big for a page) is
	// paged by the bytes of the answer.
	FirstByte int `json:"first_byte,omitempty"`
	LastByte  int `json:"last_byte,omitempty"`
}

// errNotPageable means this body is not paged the JSON way — the caller falls
// back to text pages.
var errNotPageable = errors.New("not pageable as JSON")

// aiPageResult returns page (1-based) of a tool result. A JSON object with a
// dominant array is paged by that array's items, so every page stays a valid
// JSON document with the other fields (next_after_seq and friends) visible;
// anything else — text, a map of arrays, a single item too big for a page — is
// paged by bytes of the answer.
func aiPageResult(tool string, args map[string]any, body []byte, page int) (string, aiPageInfo, error) {
	if page < 1 {
		return "", aiPageInfo{}, fmt.Errorf("page must be 1 or more")
	}
	if content, info, err := aiPageJSON(tool, args, body, page); !errors.Is(err, errNotPageable) {
		return content, info, err
	}
	return aiPageText(tool, args, body, page)
}

// aiPageJSON pages a JSON object by its largest array field.
func aiPageJSON(tool string, args map[string]any, body []byte, page int) (string, aiPageInfo, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(body, &doc); err != nil || len(doc) == 0 {
		return "", aiPageInfo{}, errNotPageable
	}

	field := ""
	var items []json.RawMessage
	arrayBytes := 0
	for key, raw := range doc {
		if key == "$page" {
			continue
		}
		var arr []json.RawMessage
		if json.Unmarshal(raw, &arr) != nil || len(arr) == 0 {
			continue
		}
		size := 0
		for _, item := range arr {
			size += len(item) + 1
		}
		if size > arrayBytes {
			field, items, arrayBytes = key, arr, size
		}
	}
	if field == "" {
		return "", aiPageInfo{}, errNotPageable
	}

	// The rest of the document goes into every page: when it is not small
	// enough to leave room for a meaningful page, the answer is text-paged.
	skeleton := make(map[string]json.RawMessage, len(doc))
	for key, raw := range doc {
		if key != field && key != "$page" {
			skeleton[key] = raw
		}
	}

	// The "$page" block names the tool and its arguments when they are small
	// enough to be worth repeating (the model also has its own call).
	meta := aiPageInfo{Tool: tool, TotalBytes: len(body), TotalItems: len(items), Page: 1, Pages: 1}
	if len(args) > 0 {
		if raw, err := json.Marshal(args); err == nil && len(raw) <= 512 {
			meta.Args = args
		}
	}

	fixed := 0
	for key, raw := range skeleton {
		fixed += len(key) + len(raw) + 4
	}
	placeholder, _ := json.Marshal(meta)
	fixed += len(`"$page":`) + len(placeholder) + len(field) + 4

	// a margin for the page numbers' digits and the brackets/commas
	budget := aiMaxToolResultBytes - fixed - 64
	if budget < 512 {
		return "", aiPageInfo{}, errNotPageable
	}

	// Page boundaries are sequential and depend only on the item sizes, so
	// every call computes the same pages.
	type span struct{ start, end int }
	spans := make([]span, 0, 4)
	start, used := 0, 0
	for i, item := range items {
		size := len(item) + 1
		if size > budget {
			return "", aiPageInfo{}, errNotPageable
		}
		if used+size > budget && i > start {
			spans = append(spans, span{start, i})
			start, used = i, 0
		}
		used += size
	}
	spans = append(spans, span{start, len(items)})

	if page > len(spans) {
		return "", aiPageInfo{}, fmt.Errorf("page %d is out of range — the result has %d page(s)", page, len(spans))
	}

	sp := spans[page-1]
	meta.Page = page
	meta.Pages = len(spans)
	if page < len(spans) {
		meta.NextPage = page + 1
	}
	meta.FirstItem = sp.start + 1
	meta.LastItem = sp.end

	pageItems, err := json.Marshal(items[sp.start:sp.end])
	if err != nil {
		return "", aiPageInfo{}, errNotPageable
	}
	metaRaw, _ := json.Marshal(meta)
	doc[field] = pageItems
	doc["$page"] = metaRaw
	out, err := json.Marshal(doc)
	if err != nil {
		return "", aiPageInfo{}, err
	}
	return string(out), meta, nil
}

// aiPageText pages any answer by its bytes: the "$page" block is the first
// line, the bytes of the answer follow. The ranges are sequential and cut at
// rune boundaries, so the pages join back into the original text.
func aiPageText(tool string, args map[string]any, body []byte, page int) (string, aiPageInfo, error) {
	headerRoom := 360
	budget := aiMaxToolResultBytes - headerRoom
	if budget < 1024 {
		budget = 1024
	}

	starts := []int{0}
	for starts[len(starts)-1] < len(body) {
		start := starts[len(starts)-1]
		end := start + budget
		if end >= len(body) {
			end = len(body)
		} else {
			for end > start && !utf8.RuneStart(body[end]) {
				end--
			}
			if end == start {
				end = start + 1
			}
		}
		starts = append(starts, end)
	}
	pages := len(starts) - 1
	if pages == 0 {
		// an empty answer is one empty page
		starts = append(starts, 0)
		pages = 1
	}
	if page > pages {
		return "", aiPageInfo{}, fmt.Errorf("page %d is out of range — the result has %d page(s)", page, pages)
	}

	start, end := starts[page-1], starts[page]
	info := aiPageInfo{Tool: tool, Page: page, Pages: pages, TotalBytes: len(body), FirstByte: start, LastByte: end}
	if len(args) > 0 {
		if raw, err := json.Marshal(args); err == nil && len(raw) <= 512 {
			info.Args = args
		}
	}
	if page < pages {
		info.NextPage = page + 1
	}

	header, _ := json.Marshal(map[string]aiPageInfo{"$page": info})
	return string(header) + "\n" + string(body[start:end]), info, nil
}
