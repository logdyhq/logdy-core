package http

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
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
type aiProviderMessage struct {
	Role       string               `json:"role"`
	Content    string               `json:"content"`
	ToolCalls  []aiProviderToolCall `json:"tool_calls,omitempty"`
	ToolCallID string               `json:"tool_call_id,omitempty"`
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

// aiStreamResult is what one completion call produced.
type aiStreamResult struct {
	Text         string
	ToolCalls    []aiProviderToolCall
	FinishReason string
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

// aiChatCompletion runs one streamed chat-completions call. Text deltas go to
// onText as they arrive; the complete text, the assembled tool calls and the
// finish reason are returned when the stream ends.
func aiChatCompletion(ctx context.Context, inst AIInstance, messages []aiProviderMessage, tools []aiProviderTool, onText func(string)) (aiStreamResult, error) {
	payload, err := json.Marshal(struct {
		Model    string              `json:"model"`
		Messages []aiProviderMessage `json:"messages"`
		Tools    []aiProviderTool    `json:"tools,omitempty"`
		Stream   bool                `json:"stream"`
	}{Model: inst.Model, Messages: messages, Tools: tools, Stream: true})
	if err != nil {
		return aiStreamResult{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, inst.BaseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return aiStreamResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if inst.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+inst.APIKey)
	}

	res, err := aiProviderClient.Do(req)
	if err != nil {
		return aiStreamResult{}, err
	}
	defer res.Body.Close()

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, aiMaxProviderErrorBytes))
		msg := strings.TrimSpace(string(raw))
		if msg == "" {
			msg = http.StatusText(res.StatusCode)
		}
		return aiStreamResult{}, fmt.Errorf("the model endpoint answered %s: %s", res.Status, msg)
	}

	if strings.Contains(strings.ToLower(res.Header.Get("Content-Type")), "event-stream") {
		return aiReadStream(res.Body, onText)
	}

	// Some servers (and proxies in between) answer a stream request with one
	// JSON document. Read it whole and handle both shapes.
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return aiStreamResult{}, err
	}
	if bytes.Contains(raw, []byte("data:")) {
		return aiReadStream(bytes.NewReader(raw), onText)
	}
	return aiReadWhole(raw, onText)
}

// aiReadStream parses the server-sent-events stream of one completion.
func aiReadStream(r io.Reader, onText func(string)) (aiStreamResult, error) {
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
				if perr := acc.consumeChunk(data, onText); perr != nil {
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
func aiReadWhole(raw []byte, onText func(string)) (aiStreamResult, error) {
	var resp struct {
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
				ToolCalls []struct {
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

	out := aiStreamResult{FinishReason: resp.Choices[0].FinishReason}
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

// aiChatAccumulator folds the streamed deltas into the complete response: the
// text and the tool calls, whose arguments arrive in fragments.
type aiChatAccumulator struct {
	text         strings.Builder
	calls        []aiProviderToolCall
	byIndex      map[int]int
	finishReason string
	hasFinish    bool
	selfIndex    int
}

func (a *aiChatAccumulator) consumeChunk(data string, onText func(string)) error {
	var chunk struct {
		Choices []struct {
			Delta struct {
				Content   string `json:"content"`
				ToolCalls []struct {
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
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return fmt.Errorf("unreadable stream chunk from the model endpoint: %v", err)
	}
	if chunk.Error != nil && chunk.Error.Message != "" {
		return fmt.Errorf("the model endpoint reported an error: %s", chunk.Error.Message)
	}
	for _, choice := range chunk.Choices {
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
	out := aiStreamResult{Text: a.text.String(), ToolCalls: a.calls}
	if a.hasFinish {
		out.FinishReason = a.finishReason
	}
	return out
}
