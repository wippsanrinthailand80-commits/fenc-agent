package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProviderRegistry(t *testing.T) {
	ps := providerRegistry()
	want := []string{"openai", "anthropic", "gemini", "openrouter", "groq", "deepseek", "mistral", "together", "ollama", "lmstudio", "local"}
	if len(ps) != len(want) {
		t.Fatalf("providers=%d want %d", len(ps), len(want))
	}
	for i, p := range ps {
		if p.Name != want[i] {
			t.Fatalf("provider[%d]=%s want %s", i, p.Name, want[i])
		}
		if p.Protocol == "" {
			t.Fatalf("incomplete preset: %+v", p)
		}
		if p.Name != "local" && (p.DefaultModel == "" || len(p.Models) == 0) {
			t.Fatalf("incomplete preset: %+v", p)
		}
	}
	if _, ok := findProvider("ANTHROPIC"); !ok {
		t.Fatal("case-insensitive lookup failed")
	}
}

func TestLLMTFromEnvAliases(t *testing.T) {
	t.Setenv("FENC_PROVIDER", "anthropic")
	t.Setenv("FENC_APIKEY", "test-key")
	t.Setenv("FENC_MODEL", "claude-test")
	c, err := llmFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if c.Provider != "anthropic" || c.Protocol != "anthropic" || c.APIKey != "test-key" || c.Model != "claude-test" {
		t.Fatalf("client=%+v", c)
	}
	if !strings.Contains(c.BaseURL, "anthropic.com") {
		t.Fatalf("base=%s", c.BaseURL)
	}
}

func sseSrv(t *testing.T, events []string, check func(*http.Request)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if check != nil {
			check(r)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range events {
			fmt.Fprintf(w, "data: %s\n\n", e)
		}
	}))
}

func TestAnthropicStreamTextAndTool(t *testing.T) {
	events := []string{
		`{"type":"message_start","message":{"type":"message"}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hel"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"lo"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tu_1","name":"exec_cmd","input":{}}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"cmd\":"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"true\"}"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"message_stop"}`,
		`[DONE]`,
	}
	srv := sseSrv(t, events, func(r *http.Request) {
		if r.Header.Get("x-api-key") != "k" || r.Header.Get("anthropic-version") == "" {
			t.Errorf("bad headers: %v", r.Header)
		}
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			t.Errorf("path=%s", r.URL.Path)
		}
	})
	defer srv.Close()

	c := &LLMClient{Provider: "anthropic", Protocol: "anthropic", BaseURL: srv.URL, APIKey: "k", Model: "claude-test", HTTPClient: srv.Client()}
	var toks []string
	res, err := c.ChatStream(context.Background(), nil, nil, func(s string) { toks = append(toks, s) })
	if err != nil {
		t.Fatal(err)
	}
	if res.Content != "Hello" || strings.Join(toks, "") != "Hello" {
		t.Fatalf("content=%q toks=%v", res.Content, toks)
	}
	if len(res.ToolCalls) != 1 || res.ToolCalls[0].ID != "tu_1" || res.ToolCalls[0].Function.Name != "exec_cmd" || res.ToolCalls[0].Function.Arguments != `{"cmd":"true"}` {
		t.Fatalf("tools=%+v", res.ToolCalls)
	}
}

func TestGeminiStreamTextAndFunction(t *testing.T) {
	events := []string{
		`{"candidates":[{"content":{"parts":[{"text":"Hi"}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"text":" there"}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"search_symbol","args":{"query":"foo"}}}]}}]}`,
		`[DONE]`,
	}
	srv := sseSrv(t, events, func(r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "g" {
			t.Errorf("missing api key header: %v", r.Header)
		}
		if !strings.Contains(r.URL.Path, "gemini-test:streamGenerateContent") || r.URL.Query().Get("alt") != "sse" {
			t.Errorf("url=%s", r.URL)
		}
	})
	defer srv.Close()

	c := &LLMClient{Provider: "gemini", Protocol: "gemini", BaseURL: srv.URL, APIKey: "g", Model: "gemini-test", HTTPClient: srv.Client()}
	res, err := c.ChatStream(context.Background(), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Content != "Hi there" {
		t.Fatalf("content=%q", res.Content)
	}
	if len(res.ToolCalls) != 1 || res.ToolCalls[0].Function.Name != "search_symbol" || !strings.Contains(res.ToolCalls[0].Function.Arguments, `"query":"foo"`) {
		t.Fatalf("tools=%+v", res.ToolCalls)
	}
}

func TestOpenAIProtocolStillWorksWithProviders(t *testing.T) {
	srv := sseSrv(t, []string{`{"choices":[{"delta":{"content":"ok"}}]}`, `[DONE]`}, nil)
	defer srv.Close()
	c := &LLMClient{Provider: "groq", Protocol: "openai", BaseURL: srv.URL, APIKey: "x", Model: "m", HTTPClient: srv.Client()}
	res, err := c.ChatStream(context.Background(), nil, nil, nil)
	if err != nil || res.Content != "ok" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}
