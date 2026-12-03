package main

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

// LLMClient is an OpenAI-compatible chat client with SSE streaming + tool
// calling. Phase 4 wires it into the ReAct loop.
type LLMClient struct {
	BaseURL    string       // e.g. https://api.openai.com/v1
	APIKey     string       // bearer token
	Model      string       // model id
	HTTPClient *http.Client // optional; default has 60s timeout
	// OnDelta, if set, receives streamed content tokens in real time.
	OnDelta func(token string)
}

// Message is one chat message. ToolCalls/ToolCallID used for tool round-trips.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	Name       string     `json:"name,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

// ToolCall is an LLM-requested tool invocation.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // JSON string
}

// Tool is an OpenAI-compatible tool/function definition.
type Tool struct {
	Type     string             `json:"type"`
	Function FunctionDefinition `json:"function"`
}

type FunctionDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ChatResult is the assembled result of a streamed completion.
type ChatResult struct {
	Content   string
	ToolCalls []ToolCall
}

func (c *LLMClient) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 120 * time.Second}
}

// ChatStream sends `messages` + `tools`, streams SSE, assembles content +
// tool_calls, and returns the result. `onDelta` (or c.OnDelta) gets tokens.
func (c *LLMClient) ChatStream(ctx context.Context, messages []Message, tools []Tool, onDelta func(string)) (ChatResult, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		return ChatResult{}, fmt.Errorf("LLMClient.BaseURL is empty")
	}
	body := map[string]any{
		"model":    c.Model,
		"messages": messages,
		"stream":   true,
	}
	if len(tools) > 0 {
		body["tools"] = tools
		body["tool_choice"] = "auto"
	}
	payload, _ := json.Marshal(body)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return ChatResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return ChatResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		return ChatResult{}, fmt.Errorf("LLM HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}

	delta := onDelta
	if delta == nil {
		delta = c.OnDelta
	}
	return parseSSEStream(resp.Body, delta)
}

// streamChunk is the OpenAI streaming chunk shape.
type streamChunk struct {
	Choices []struct {
		Delta struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
}

// parseSSEStream reads `data:` SSE events until `[DONE]`, accumulating content
// and streamed tool_call fragments (indexed; arguments concatenated).
func parseSSEStream(r io.Reader, onDelta func(string)) (ChatResult, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var res ChatResult
	var sb strings.Builder
	type acc struct {
		id, name, args, typ string
	}
	accs := map[int]*acc{}

	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		if data == "" {
			continue
		}
		var chunk streamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue // tolerate keepalives / non-JSON
		}
		for _, ch := range chunk.Choices {
			if ch.Delta.Content != "" {
				sb.WriteString(ch.Delta.Content)
				if onDelta != nil {
					onDelta(ch.Delta.Content)
				}
			}
			for _, tc := range ch.Delta.ToolCalls {
				a := accs[tc.Index]
				if a == nil {
					a = &acc{}
					accs[tc.Index] = a
				}
				if tc.ID != "" {
					a.id = tc.ID
				}
				if tc.Type != "" {
					a.typ = tc.Type
				}
				if tc.Function.Name != "" {
					a.name = tc.Function.Name
				}
				a.args += tc.Function.Arguments
			}
		}
	}
	if err := sc.Err(); err != nil {
		return res, err
	}

	res.Content = sb.String()
	// stable order by index
	maxIdx := -1
	for i := range accs {
		if i > maxIdx {
			maxIdx = i
		}
	}
	for i := 0; i <= maxIdx; i++ {
		a := accs[i]
		if a == nil {
			continue
		}
		typ := a.typ
		if typ == "" {
			typ = "function"
		}
		res.ToolCalls = append(res.ToolCalls, ToolCall{
			ID:   a.id,
			Type: typ,
			Function: FunctionCall{
				Name:      a.name,
				Arguments: a.args,
			},
		})
	}
	return res, nil
}
