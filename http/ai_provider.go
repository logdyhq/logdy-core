package http

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// The provider client speaks the OpenAI chat-completions wire format: the one
// shape every hosted endpoint, local server (Ollama, vLLM, llama.cpp) and
// gateway implements. Streaming only matters for the text: tool calls are
// assembled from their deltas and handed back whole.

// aiProviderMessage is one message of the chat-completions conversation.
// ReasoningContent carries the model's reasoning back (DeepSeek's thinking
// mode requires it on replayed assistant messages when tools are in the
// request); nil leaves the field out for providers that never send one.
type aiProviderMessage struct {
	Role             string               `json:"role"`
	Content          string               `json:"content"`
	ReasoningContent *string              `json:"reasoning_content,omitempty"`
	ToolCalls        []aiProviderToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string               `json:"tool_call_id,omitempty"`
}

// aiProviderToolCall is a function call the model asked for, or one replayed
// from the transcript.
type aiProviderToolCall struct {
	ID       string             `json:"id"`
	Type     string             `json:"type,omitempty"`
	Function aiProviderFunction `json:"function"`
}

type aiProviderFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// aiProviderTool is a tool the model may call.
type aiProviderTool struct {
	Type     string            `json:"type"`
	Function aiProviderToolDef `json:"function"`
}

type aiProviderToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// aiStreamResult is what one completion call produced. HasReasoning says the
// provider's answer carried a reasoning_content field at all (even empty) —
// the signal that this is a thinking-mode model whose reasoning has to be
// replayed with its history.
type aiStreamResult struct {
	Text         string
	Reasoning    string
	HasReasoning bool
	ToolCalls    []aiProviderToolCall
	FinishReason string
	Usage        aiUsage
}

// aiUsage is what the provider reported for one completion: the prompt, the
// completion and the part of the prompt it served from its prompt cache.
type aiUsage struct {
	Input  int `json:"input"`
	Output int `json:"output"`
	Cached int `json:"cached"`
}

// aiUsageWire is the usage object of the chat-completions response: OpenAI's
// shape (prompt_tokens_details.cached_tokens), with DeepSeek's
// prompt_cache_hit_tokens as the fallback for the cached part.
type aiUsageWire struct {
	PromptTokens         int `json:"prompt_tokens"`
	CompletionTokens     int `json:"completion_tokens"`
	PromptCacheHitTokens int `json:"prompt_cache_hit_tokens"`
	PromptTokensDetails  *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

func (u *aiUsageWire) usage() aiUsage {
	if u == nil {
		return aiUsage{}
	}
	out := aiUsage{Input: u.PromptTokens, Output: u.CompletionTokens}
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens > 0 {
		out.Cached = u.PromptTokensDetails.CachedTokens
	} else {
		out.Cached = u.PromptCacheHitTokens
	}
	return out
}

// aiProviderClient has no overall timeout: a stream lives as long as the model
// keeps talking. The response header must arrive eventually, and the caller's
// context (the browser closing the stream) cancels the rest.
var aiProviderClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ResponseHeaderTimeout: 2 * time.Minute,
	},
}

const aiMaxProviderErrorBytes = 4 << 10

// How many times one completion is tried. A provider does fail transiently — a
// 429, a 5xx, a connection dropped before the first token — and a retry is
// invisible to the user; once text or reasoning has reached the browser a
// retry would repeat it, so that attempt is final.
const aiProviderAttempts = 3

// aiProviderRetryDelay is the wait before the next attempt (a variable so the
// tests do not wait it out).
var aiProviderRetryDelay = func(attempt int) time.Duration {
	return time.Duration(attempt) * 300 * time.Millisecond
}

// aiRetryable marks a provider failure worth another attempt.
type aiRetryable struct{ err error }

func (e aiRetryable) Error() string { return e.err.Error() }
func (e aiRetryable) Unwrap() error { return e.err }

// aiChatCompletion runs one streamed chat-completions call. Text deltas go to
// onText and the model's reasoning (when it streams reasoning_content) to
// onThinking as they arrive; the complete text, the reasoning, the assembled
// tool calls and the finish reason are returned when the stream ends.
func aiChatCompletion(ctx context.Context, inst AIInstance, messages []aiProviderMessage, tools []aiProviderTool, onText func(string), onThinking func(string)) (aiStreamResult, error) {
	payload, err := json.Marshal(struct {
		Model         string              `json:"model"`
		Messages      []aiProviderMessage `json:"messages"`
		Tools         []aiProviderTool    `json:"tools,omitempty"`
		Stream        bool                `json:"stream"`
		StreamOptions map[string]any      `json:"stream_options,omitempty"`
	}{
		Model: inst.Model, Messages: messages, Tools: tools, Stream: true,
		// the usage of a streamed answer comes in a final chunk, and OpenAI's
		// endpoint only sends it when it is asked
		StreamOptions: map[string]any{"include_usage": true},
	})
	if err != nil {
		return aiStreamResult{}, err
	}

	for attempt := 1; attempt <= aiProviderAttempts; attempt++ {
		result, emitted, err := aiChatAttempt(ctx, inst, payload, onText, onThinking)
		if err == nil {
			return result, nil
		}
		var retryable aiRetryable
		if emitted || !errors.As(err, &retryable) || ctx.Err() != nil || attempt == aiProviderAttempts {
			return aiStreamResult{}, err
		}
		if delay := aiProviderRetryDelay(attempt); delay > 0 {
			select {
			case <-ctx.Done():
				return aiStreamResult{}, ctx.Err()
			case <-time.After(delay):
			}
		}
	}
	return aiStreamResult{}, errors.New("the model endpoint failed")
}

// aiChatAttempt is one HTTP attempt. emitted reports whether any text or
// reasoning reached the caller (a retry would show it twice).
func aiChatAttempt(ctx context.Context, inst AIInstance, payload []byte, onText, onThinking func(string)) (aiStreamResult, bool, error) {
	emitted := false
	text := func(delta string) {
		emitted = true
		if onText != nil {
			onText(delta)
		}
	}
	thinking := func(delta string) {
		emitted = true
		if onThinking != nil {
			onThinking(delta)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, inst.BaseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return aiStreamResult{}, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if inst.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+inst.APIKey)
	}

	res, err := aiProviderClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return aiStreamResult{}, false, err
		}
		return aiStreamResult{}, false, aiRetryable{err}
	}
	defer res.Body.Close()

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, aiMaxProviderErrorBytes))
		msg := strings.TrimSpace(string(raw))
		if msg == "" {
			msg = http.StatusText(res.StatusCode)
		}
		perr := fmt.Errorf("the model endpoint answered %s: %s", res.Status, msg)
		if res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
			return aiStreamResult{}, false, aiRetryable{perr}
		}
		return aiStreamResult{}, false, perr
	}

	readStream := func(r io.Reader) (aiStreamResult, bool, error) {
		result, err := aiReadStream(r, text, thinking)
		if err != nil && !emitted && ctx.Err() == nil {
			return result, emitted, aiRetryable{err}
		}
		return result, emitted, err
	}

	if strings.Contains(strings.ToLower(res.Header.Get("Content-Type")), "event-stream") {
		return readStream(res.Body)
	}

	// Some servers (and proxies in between) answer a stream request with one
	// JSON document. Read it whole and handle both shapes.
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		if !emitted && ctx.Err() == nil {
			return aiStreamResult{}, false, aiRetryable{err}
		}
		return aiStreamResult{}, emitted, err
	}
	if bytes.Contains(raw, []byte("data:")) {
		return readStream(bytes.NewReader(raw))
	}
	result, err := aiReadWhole(raw, text, thinking)
	if err != nil && ctx.Err() == nil {
		return result, emitted, aiRetryable{err}
	}
	return result, emitted, err
}

// aiReadStream parses the server-sent-events stream of one completion.
func aiReadStream(r io.Reader, onText, onThinking func(string)) (aiStreamResult, error) {
	var acc aiChatAccumulator
	acc.byIndex = map[int]int{}

	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := br.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "data:") {
			data := strings.TrimSpace(trimmed[len("data:"):])
			if data == "[DONE]" {
				break
			}
			if data != "" {
				if perr := acc.consumeChunk(data, onText, onThinking); perr != nil {
					return acc.result(), perr
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return acc.result(), err
		}
	}

	return acc.result(), nil
}

// aiReadWhole handles a plain JSON completion (no streaming).
func aiReadWhole(raw []byte, onText, onThinking func(string)) (aiStreamResult, error) {
	var resp struct {
		Choices []struct {
			Message struct {
				Content          string          `json:"content"`
				ReasoningContent *string         `json:"reasoning_content"`
				Reasoning        json.RawMessage `json:"reasoning"`
				ToolCalls        []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage *aiUsageWire `json:"usage"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return aiStreamResult{}, fmt.Errorf("the model endpoint answered with something that is not a completion: %v", err)
	}
	if resp.Error != nil && resp.Error.Message != "" {
		return aiStreamResult{}, fmt.Errorf("the model endpoint reported an error: %s", resp.Error.Message)
	}
	if len(resp.Choices) == 0 {
		return aiStreamResult{}, fmt.Errorf("the model endpoint returned no choices")
	}

	out := aiStreamResult{FinishReason: resp.Choices[0].FinishReason, Usage: resp.Usage.usage()}
	reasoningContent := ""
	if resp.Choices[0].Message.ReasoningContent != nil {
		reasoningContent = *resp.Choices[0].Message.ReasoningContent
		out.HasReasoning = true
	}
	out.Reasoning = aiReasoningText(reasoningContent, resp.Choices[0].Message.Reasoning)
	if out.Reasoning != "" && onThinking != nil {
		onThinking(out.Reasoning)
	}
	out.Text = resp.Choices[0].Message.Content
	if out.Text != "" && onText != nil {
		onText(out.Text)
	}
	for _, tc := range resp.Choices[0].Message.ToolCalls {
		out.ToolCalls = append(out.ToolCalls, aiProviderToolCall{
			ID:   tc.ID,
			Type: "function",
			Function: aiProviderFunction{
				Name:      tc.Function.Name,
				Arguments: tc.Function.Arguments,
			},
		})
	}
	return out, nil
}

// aiReasoningText reads a reasoning delta from either field the providers use:
// DeepSeek's reasoning_content, or reasoning (which some gateways send as a
// string; anything else there is ignored).
func aiReasoningText(reasoningContent string, reasoning json.RawMessage) string {
	if reasoningContent != "" {
		return reasoningContent
	}
	if len(reasoning) > 0 {
		var text string
		if json.Unmarshal(reasoning, &text) == nil {
			return text
		}
	}
	return ""
}

// aiChatAccumulator folds the streamed deltas into the complete response: the
// text, the reasoning and the tool calls, whose arguments arrive in fragments.
type aiChatAccumulator struct {
	text         strings.Builder
	reasoning    strings.Builder
	calls        []aiProviderToolCall
	byIndex      map[int]int
	finishReason string
	hasFinish    bool
	hasReasoning bool
	selfIndex    int
	usage        aiUsage
}

func (a *aiChatAccumulator) consumeChunk(data string, onText, onThinking func(string)) error {
	var chunk struct {
		Choices []struct {
			Delta struct {
				Content          string          `json:"content"`
				ReasoningContent *string         `json:"reasoning_content"`
				Reasoning        json.RawMessage `json:"reasoning"`
				ToolCalls        []struct {
					Index    int    `json:"index"`
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"delta"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage *aiUsageWire `json:"usage"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return fmt.Errorf("unreadable stream chunk from the model endpoint: %v", err)
	}
	if chunk.Usage != nil && (chunk.Usage.PromptTokens > 0 || chunk.Usage.CompletionTokens > 0) {
		a.usage = chunk.Usage.usage()
	}
	if chunk.Error != nil && chunk.Error.Message != "" {
		return fmt.Errorf("the model endpoint reported an error: %s", chunk.Error.Message)
	}
	for _, choice := range chunk.Choices {
		reasoningContent := ""
		if choice.Delta.ReasoningContent != nil {
			reasoningContent = *choice.Delta.ReasoningContent
			a.hasReasoning = true
		}
		if reasoning := aiReasoningText(reasoningContent, choice.Delta.Reasoning); reasoning != "" {
			a.reasoning.WriteString(reasoning)
			if onThinking != nil {
				onThinking(reasoning)
			}
		}
		if choice.Delta.Content != "" {
			a.text.WriteString(choice.Delta.Content)
			if onText != nil {
				onText(choice.Delta.Content)
			}
		}
		for _, tc := range choice.Delta.ToolCalls {
			a.addToolDelta(tc.Index, tc.ID, tc.Function.Name, tc.Function.Arguments)
		}
		if choice.FinishReason != "" {
			a.finishReason = choice.FinishReason
			a.hasFinish = true
		}
	}
	return nil
}

// addToolDelta merges one tool-call delta. OpenAI sends the id and the
// function name once and then fragments of the arguments, all keyed by the
// call's index; a server that leaves the index out gets sequential slots.
func (a *aiChatAccumulator) addToolDelta(index int, id, name, args string) {
	pos, ok := a.byIndex[index]
	if !ok {
		a.calls = append(a.calls, aiProviderToolCall{Type: "function"})
		pos = len(a.calls) - 1
		a.byIndex[index] = pos
	}
	call := &a.calls[pos]
	if id != "" {
		call.ID = id
	}
	call.Function.Name += name
	call.Function.Arguments += args
}

func (a *aiChatAccumulator) result() aiStreamResult {
	out := aiStreamResult{Text: a.text.String(), Reasoning: a.reasoning.String(), HasReasoning: a.hasReasoning, ToolCalls: a.calls, Usage: a.usage}
	if a.hasFinish {
		out.FinishReason = a.finishReason
	}
	return out
}

// aiFillReasoning gives every replayed assistant message without a
// reasoning_content value an empty one: DeepSeek's thinking mode rejects a
// request whose assistant history omits the field once tools are involved,
// even when the field is empty.
func aiFillReasoning(msgs []aiProviderMessage) {
	for i := range msgs {
		if msgs[i].Role == "assistant" && msgs[i].ReasoningContent == nil {
			empty := ""
			msgs[i].ReasoningContent = &empty
		}
	}
}

// aiReasoningError reports whether a provider error is the thinking-mode
// rejection of a history without reasoning_content.
func aiReasoningError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "reasoning_content")
}
