package main

import (
	"context"
	"testing"
)

// mockChatter scripts LLM responses.
type mockChatter struct {
	steps    []ChatResult
	i        int
	lastMsgs []Message
	lastTool []Tool
}

func (m *mockChatter) ChatStream(ctx context.Context, messages []Message, tools []Tool, onDelta func(string)) (ChatResult, error) {
	m.lastMsgs = messages
	m.lastTool = tools
	if m.i >= len(m.steps) {
		return ChatResult{Content: "done"}, nil
	}
	r := m.steps[m.i]
	m.i++
	if onDelta != nil && r.Content != "" {
		onDelta(r.Content)
	}
	return r, nil
}

func TestReActLoop_ToolThenFinal_WithConfirmation(t *testing.T) {
	mc := &mockChatter{steps: []ChatResult{
		{ToolCalls: []ToolCall{{
			ID:   "call_1",
			Type: "function",
			Function: FunctionCall{
				Name:      "exec_cmd",
				Arguments: `{"cmd":"true"}`,
			},
		}}},
		{Content: "final answer"},
	}}

	var confirmedTool string
	ag := &Agent{
		LLM:     mc,
		Root:    ".",
		WorkDir: ".",
		Confirm: func(tool, args string) bool {
			confirmedTool = tool
			return true
		},
	}

	out, err := ag.Run(context.Background(), "run true then answer")
	if err != nil {
		t.Fatal(err)
	}
	if out != "final answer" {
		t.Fatalf("out=%q", out)
	}
	if confirmedTool != "exec_cmd" {
		t.Fatalf("confirmation gate not called for exec_cmd (got %q)", confirmedTool)
	}
	// FenC tools exposed to the LLM
	names := map[string]bool{}
	for _, tl := range mc.lastTool {
		names[tl.Function.Name] = true
	}
	for _, want := range []string{"search_symbol", "apply_patch", "exec_cmd"} {
		if !names[want] {
			t.Fatalf("tool %s not exposed; got %v", want, names)
		}
	}
	// tool result fed back into conversation
	foundToolMsg := false
	for _, msg := range mc.lastMsgs {
		if msg.Role == "tool" && msg.ToolCallID == "call_1" && msg.Name == "exec_cmd" {
			foundToolMsg = true
		}
	}
	if !foundToolMsg {
		t.Fatalf("tool result not appended to messages: %+v", mc.lastMsgs)
	}
}

func TestReActLoop_ConfirmationDenied_BlocksRisky(t *testing.T) {
	mc := &mockChatter{steps: []ChatResult{
		{ToolCalls: []ToolCall{{
			ID:   "c1",
			Type: "function",
			Function: FunctionCall{
				Name:      "apply_patch",
				Arguments: `{"file_path":"x","patch":"@@ -1 +1 @@\n-a\n+b\n"}`,
			},
		}}},
		{Content: "ok"},
	}}
	ag := &Agent{
		LLM:     mc,
		Root:    t.TempDir(),
		Confirm: func(tool, args string) bool { return false }, // user denies
	}
	if _, err := ag.Run(context.Background(), "edit"); err != nil {
		t.Fatal(err)
	}
	// denied action returns an error string to the model; nothing executed
	var toolOut string
	for _, msg := range mc.lastMsgs {
		if msg.Role == "tool" {
			toolOut = msg.Content
		}
	}
	if toolOut == "" || !contains(toolOut, "not confirmed") {
		t.Fatalf("expected denied tool result, got %q", toolOut)
	}
}

func TestReActLoop_MaxIterations(t *testing.T) {
	// always returns a tool call -> must hit cap
	always := &alwaysToolChatter{}
	ag := &Agent{LLM: always, Root: ".", WorkDir: ".", MaxIter: 3, Confirm: func(string, string) bool { return true }}
	_, err := ag.Run(context.Background(), "loop")
	if err == nil {
		t.Fatal("expected max-iteration error")
	}
}

type alwaysToolChatter struct{}

func (alwaysToolChatter) ChatStream(ctx context.Context, m []Message, t []Tool, d func(string)) (ChatResult, error) {
	return ChatResult{ToolCalls: []ToolCall{{ID: "x", Type: "function", Function: FunctionCall{Name: "exec_cmd", Arguments: `{"cmd":"true"}`}}}}, nil
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}
