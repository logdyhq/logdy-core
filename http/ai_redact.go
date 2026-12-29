package http

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// The copilot reads log records and sends them to a model provider, so what
// leaves the process is everything the tools returned. --ai-redact scrubs
// secrets out of that outbound conversation: presets for the usual suspects
// (email, bearer, basic, jwt, aws, keyvalue, privatekey) plus custom regexes.
// The redaction happens when the provider messages are built — the UI, the
// transcript and the session files keep the raw logs (they are the user's own
// data on the user's own server).
type aiRedactRule struct {
	Name string
	re   *regexp.Regexp
}

// aiRedactPresets are the built-in patterns, by the name --ai-redact uses.
var aiRedactPresets = map[string]string{
	"email":  `[A-Za-z0-9._%+\-]+@[A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)+`,
	"bearer": `(?i)\bBearer\s+[A-Za-z0-9._~+/=\-]{8,}`,
	"basic":  `(?i)\bBasic\s+[A-Za-z0-9+/=]{8,}`,
	"jwt":    `\beyJ[A-Za-z0-9_\-]{4,}\.[A-Za-z0-9_\-]{4,}\.[A-Za-z0-9_\-]{4,}\b`,
	"aws":    `\b(?:AKIA|ASIA|AIDA|AROA)[0-9A-Z]{16}\b`,
	// the value class excludes "[" so an already-redacted placeholder
	// ("Authorization: [REDACTED:bearer]") is not swallowed by a later rule
	"keyvalue":   `(?i)\b(?:password|passwd|pwd|secret|token|api[_\-]?key|access[_\-]?key|client[_\-]?secret|authorization)\b"?\s*[:=]\s*"?[^\s",;\[]{4,}"?`,
	"privatekey": `-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----`,
}

// aiRedactPresetNames is the list --ai-redact documents (sorted for the error
// message and the flag help).
var aiRedactPresetNames = "aws, basic, bearer, email, jwt, keyvalue, privatekey"

// ParseAIRedact reads --ai-redact / LOGDY_AI_REDACT: a comma-separated list of
// preset names, or a JSON array whose entries are preset names or
// {"name": …, "pattern": …} objects with custom regexes. Each rule replaces
// what it matches with [REDACTED:<name>].
func ParseAIRedact(raw string) ([]aiRedactRule, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}

	var rules []aiRedactRule
	addPreset := func(name string) error {
		name = strings.ToLower(strings.TrimSpace(name))
		pattern, ok := aiRedactPresets[name]
		if !ok {
			return fmt.Errorf("unknown redaction preset %q (known: %s)", name, aiRedactPresetNames)
		}
		// the presets are compile-time constants: a broken one is a bug, not input
		rules = append(rules, aiRedactRule{Name: name, re: regexp.MustCompile(pattern)})
		return nil
	}

	if strings.HasPrefix(raw, "[") {
		var entries []json.RawMessage
		if err := json.Unmarshal([]byte(raw), &entries); err != nil {
			return nil, fmt.Errorf("must be a JSON array of preset names or {name, pattern} objects: %v", err)
		}
		for i, entry := range entries {
			var name string
			if json.Unmarshal(entry, &name) == nil {
				if err := addPreset(name); err != nil {
					return nil, fmt.Errorf("entry %d: %v", i, err)
				}
				continue
			}
			var custom struct {
				Name    string `json:"name"`
				Pattern string `json:"pattern"`
			}
			if err := json.Unmarshal(entry, &custom); err != nil {
				return nil, fmt.Errorf("entry %d: a preset name or {name, pattern}", i)
			}
			custom.Name = strings.TrimSpace(custom.Name)
			if custom.Name == "" {
				custom.Name = "custom"
			}
			if strings.TrimSpace(custom.Pattern) == "" {
				return nil, fmt.Errorf("entry %d: pattern is required", i)
			}
			re, err := regexp.Compile(custom.Pattern)
			if err != nil {
				return nil, fmt.Errorf("entry %d (%s): %v", i, custom.Name, err)
			}
			rules = append(rules, aiRedactRule{Name: custom.Name, re: re})
		}
		return rules, nil
	}

	for _, name := range strings.Split(raw, ",") {
		if strings.TrimSpace(name) == "" {
			continue
		}
		if err := addPreset(name); err != nil {
			return nil, err
		}
	}
	return rules, nil
}

// aiRedactText applies every rule in order. The replacement is built by hand
// (not as a regexp template) so a custom rule's name cannot expand $1.
func aiRedactText(rules []aiRedactRule, text string) string {
	for _, rule := range rules {
		placeholder := "[REDACTED:" + rule.Name + "]"
		text = rule.re.ReplaceAllStringFunc(text, func(string) string { return placeholder })
	}
	return text
}

// aiRedactProviderMessages scrubs a provider conversation in place: every
// message's text, the replayed reasoning and the tool-call arguments.
func aiRedactProviderMessages(rules []aiRedactRule, msgs []aiProviderMessage) {
	if len(rules) == 0 {
		return
	}
	for i := range msgs {
		msgs[i].Content = aiRedactText(rules, msgs[i].Content)
		if msgs[i].ReasoningContent != nil {
			reasoning := aiRedactText(rules, *msgs[i].ReasoningContent)
			msgs[i].ReasoningContent = &reasoning
		}
		for j := range msgs[i].ToolCalls {
			msgs[i].ToolCalls[j].Function.Arguments = aiRedactText(rules, msgs[i].ToolCalls[j].Function.Arguments)
		}
	}
}
