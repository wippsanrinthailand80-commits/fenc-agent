package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// LLMClient is an OpenAI-compatible chat client with SSE streaming + tool
// calling. Phase 4 wires it into the ReAct loop.
type LLMClient struct {
	Provider   string       // registry name (openai, anthropic, gemini, ...)
	Protocol   string       // openai | anthropic | gemini ("" = openai)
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

func (c *LLMClient) wireProtocol() string {
	if c.Protocol == "" {
		return "openai"
	}
	return c.Protocol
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
	switch c.wireProtocol() {
	case "anthropic":
		return c.chatAnthropic(ctx, messages, tools, onDelta)
	case "gemini":
		return c.chatGemini(ctx, messages, tools, onDelta)
	default:
		return c.chatOpenAI(ctx, messages, tools, onDelta)
	}
}

func (c *LLMClient) chatOpenAI(ctx context.Context, messages []Message, tools []Tool, onDelta func(string)) (ChatResult, error) {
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

// ============================================================================
//  Anthropic Messages API (streaming SSE)
// ============================================================================

func (c *LLMClient) chatAnthropic(ctx context.Context, messages []Message, tools []Tool, onDelta func(string)) (ChatResult, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		return ChatResult{}, fmt.Errorf("LLMClient.BaseURL is empty")
	}
	systemParts := ""
	bodyMsgs := make([]map[string]any, 0, len(messages))
	for _, m := range messages {
		switch m.Role {
		case "system":
			if systemParts != "" {
				systemParts += "\n"
			}
			systemParts += m.Content
			continue
		case "tool":
			bodyMsgs = append(bodyMsgs, map[string]any{
				"role": "user",
				"content": []map[string]any{{
					"type": "tool_result", "tool_use_id": m.ToolCallID, "content": m.Content,
				}},
			})
			continue
		}
		content := []map[string]any{}
		if m.Content != "" {
			content = append(content, map[string]any{"type": "text", "text": m.Content})
		}
		for _, tc := range m.ToolCalls {
			var input map[string]any
			_ = json.Unmarshal([]byte(tc.Function.Arguments), &input)
			if input == nil {
				input = map[string]any{}
			}
			content = append(content, map[string]any{
				"type": "tool_use", "id": tc.ID, "name": tc.Function.Name, "input": input,
			})
		}
		bodyMsgs = append(bodyMsgs, map[string]any{"role": m.Role, "content": content})
	}

	payload := map[string]any{
		"model": c.Model, "max_tokens": 8192, "stream": true, "messages": bodyMsgs,
	}
	if systemParts != "" {
		payload["system"] = systemParts
	}
	if len(tools) > 0 {
		defs := make([]map[string]any, 0, len(tools))
		for _, t := range tools {
			defs = append(defs, map[string]any{
				"name": t.Function.Name, "description": t.Function.Description,
				"input_schema": t.Function.Parameters,
			})
		}
		payload["tools"] = defs
	}
	raw, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/messages", bytes.NewReader(raw))
	if err != nil {
		return ChatResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("x-api-key", c.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return ChatResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		return ChatResult{}, fmt.Errorf("Anthropic HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}

	delta := onDelta
	if delta == nil {
		delta = c.OnDelta
	}
	return parseAnthropicSSE(resp.Body, delta)
}

type anthropicToolAcc struct{ id, name, args string }

func parseAnthropicSSE(r io.Reader, onDelta func(string)) (ChatResult, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var res ChatResult
	var sb strings.Builder
	tools := map[int]*anthropicToolAcc{}
	toolIndexes := map[int]bool{}

	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var ev struct {
			Type         string `json:"type"`
			Index        int    `json:"index"`
			ContentBlock struct {
				Type  string `json:"type"`
				ID    string `json:"id"`
				Name  string `json:"name"`
				Input any    `json:"input"`
			} `json:"content_block"`
			Delta struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				PartialJSON string `json:"partial_json"`
			} `json:"delta"`
		}
		if json.Unmarshal([]byte(data), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "content_block_start":
			if ev.ContentBlock.Type == "tool_use" {
				acc := &anthropicToolAcc{id: ev.ContentBlock.ID, name: ev.ContentBlock.Name}
				if b, err := json.Marshal(ev.ContentBlock.Input); err == nil && string(b) != "null" && string(b) != "{}" {
					acc.args = string(b)
				}
				tools[ev.Index] = acc
				toolIndexes[ev.Index] = true
			}
		case "content_block_delta":
			if ev.Delta.Type == "text_delta" && ev.Delta.Text != "" {
				sb.WriteString(ev.Delta.Text)
				if onDelta != nil {
					onDelta(ev.Delta.Text)
				}
			}
			if ev.Delta.Type == "input_json_delta" {
				acc := tools[ev.Index]
				if acc == nil {
					acc = &anthropicToolAcc{}
					tools[ev.Index] = acc
					toolIndexes[ev.Index] = true
				}
				acc.args += ev.Delta.PartialJSON
			}
		}
	}
	if err := sc.Err(); err != nil {
		return res, err
	}
	res.Content = sb.String()
	indexes := make([]int, 0, len(toolIndexes))
	for i := range toolIndexes {
		indexes = append(indexes, i)
	}
	sort.Ints(indexes)
	for _, i := range indexes {
		a := tools[i]
		if a == nil || a.name == "" {
			continue
		}
		res.ToolCalls = append(res.ToolCalls, ToolCall{
			ID: a.id, Type: "function",
			Function: FunctionCall{Name: a.name, Arguments: a.args},
		})
	}
	return res, nil
}

// ============================================================================
//  Google Gemini generateContent (streaming SSE)
// ============================================================================

func (c *LLMClient) chatGemini(ctx context.Context, messages []Message, tools []Tool, onDelta func(string)) (ChatResult, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		return ChatResult{}, fmt.Errorf("LLMClient.BaseURL is empty")
	}
	contents := make([]map[string]any, 0, len(messages))
	for _, m := range messages {
		role := "user"
		if m.Role == "assistant" || m.Role == "tool" {
			role = "model"
		}
		parts := []map[string]any{}
		if m.Content != "" {
			parts = append(parts, map[string]any{"text": m.Content})
		}
		for _, tc := range m.ToolCalls {
			var args map[string]any
			_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
			if args == nil {
				args = map[string]any{}
			}
			parts = append(parts, map[string]any{"functionCall": map[string]any{"name": tc.Function.Name, "args": args}})
		}
		if m.Role == "tool" {
			parts = []map[string]any{{"functionResponse": map[string]any{
				"name": m.Name, "response": map[string]any{"content": m.Content},
			}}}
		}
		if len(parts) > 0 {
			contents = append(contents, map[string]any{"role": role, "parts": parts})
		}
	}
	payload := map[string]any{"contents": contents}
	if len(tools) > 0 {
		defs := make([]map[string]any, 0, len(tools))
		for _, t := range tools {
			defs = append(defs, map[string]any{
				"functionDeclarations": []map[string]any{{
					"name": t.Function.Name, "description": t.Function.Description,
					"parameters": t.Function.Parameters,
				}},
			})
		}
		// Gemini expects one flat array
		flat := make([]map[string]any, 0, len(tools))
		for _, d := range defs {
			flat = append(flat, d["functionDeclarations"].([]map[string]any)[0])
		}
		payload["tools"] = []map[string]any{{"functionDeclarations": flat}}
	}
	raw, _ := json.Marshal(payload)

	url := base + "/models/" + c.Model + ":streamGenerateContent?alt=sse"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return ChatResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if c.APIKey != "" {
		req.Header.Set("x-goog-api-key", c.APIKey)
	}

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return ChatResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		return ChatResult{}, fmt.Errorf("Gemini HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}

	delta := onDelta
	if delta == nil {
		delta = c.OnDelta
	}
	return parseGeminiSSE(resp.Body, delta)
}

func parseGeminiSSE(r io.Reader, onDelta func(string)) (ChatResult, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var res ChatResult
	var sb strings.Builder

	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var chunk struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text         string `json:"text"`
						FunctionCall struct {
							Name string         `json:"name"`
							Args map[string]any `json:"args"`
						} `json:"functionCall"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		for _, cand := range chunk.Candidates {
			for _, part := range cand.Content.Parts {
				if part.Text != "" {
					sb.WriteString(part.Text)
					if onDelta != nil {
						onDelta(part.Text)
					}
				}
				if part.FunctionCall.Name != "" {
					b, _ := json.Marshal(part.FunctionCall.Args)
					if part.FunctionCall.Args == nil {
						b = []byte("{}")
					}
					res.ToolCalls = append(res.ToolCalls, ToolCall{
						ID: "gemini_" + part.FunctionCall.Name, Type: "function",
						Function: FunctionCall{Name: part.FunctionCall.Name, Arguments: string(b)},
					})
				}
			}
		}
	}
	if err := sc.Err(); err != nil {
		return res, err
	}
	res.Content = sb.String()
	return res, nil
}
