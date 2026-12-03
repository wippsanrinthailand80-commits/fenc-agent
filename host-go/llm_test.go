package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func sseServer(t *testing.T, events []string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		for _, e := range events {
			fmt.Fprintf(w, "data: %s\n\n", e)
			if fl != nil {
				fl.Flush()
			}
		}
	}))
}

func TestChatStream_ContentAndToolCalls(t *testing.T) {
	events := []string{
		`{"choices":[{"delta":{"content":"Hel"}}]}`,
		`{"choices":[{"delta":{"content":"lo"}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"exec_cmd","arguments":"{\"cmd\":"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"ls\"}"}}]}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		`[DONE]`,
	}
	srv := sseServer(t, events)
	defer srv.Close()

	c := &LLMClient{BaseURL: srv.URL, Model: "test", HTTPClient: srv.Client()}
	var tokens []string
	res, err := c.ChatStream(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, func(tok string) { tokens = append(tokens, tok) })
	if err != nil {
		t.Fatal(err)
	}
	if res.Content != "Hello" {
		t.Fatalf("content=%q", res.Content)
	}
	if strings.Join(tokens, "") != "Hello" {
		t.Fatalf("streamed tokens=%v", tokens)
	}
	if len(res.ToolCalls) != 1 {
		t.Fatalf("toolcalls=%+v", res.ToolCalls)
	}
	tc := res.ToolCalls[0]
	if tc.ID != "call_1" || tc.Type != "function" || tc.Function.Name != "exec_cmd" {
		t.Fatalf("toolcall=%+v", tc)
	}
	if tc.Function.Arguments != `{"cmd":"ls"}` {
		t.Fatalf("args=%q", tc.Function.Arguments)
	}
}

func TestChatStream_HTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusUnauthorized)
	}))
	defer srv.Close()
	c := &LLMClient{BaseURL: srv.URL, Model: "x", HTTPClient: srv.Client()}
	if _, err := c.ChatStream(context.Background(), nil, nil, nil); err == nil {
		t.Fatal("expected error on HTTP 401")
	}
}
