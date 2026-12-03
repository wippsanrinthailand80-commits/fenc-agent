package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTodoStoreReplacePersistAndList(t *testing.T) {
	tmp := t.TempDir()
	s := NewTodoStore(tmp)
	items, err := s.Replace([]Todo{
		{Content: "inspect code", Status: "completed"},
		{Content: "run tests", Status: "in_progress"},
		{Content: "ship", Status: ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || items[0].ID != 1 || items[2].Status != "pending" {
		t.Fatalf("items=%+v", items)
	}
	if _, err := os.Stat(filepath.Join(tmp, ".fenc", "todos.json")); err != nil {
		t.Fatalf("todos not persisted: %v", err)
	}

	// reload from disk in a new store
	s2 := NewTodoStore(tmp)
	got := s2.List()
	if len(got) != 3 || got[1].Content != "run tests" || got[2].Status != "pending" {
		t.Fatalf("reloaded=%+v", got)
	}
}

func TestTodoStoreRejectsBadInput(t *testing.T) {
	s := NewTodoStore(t.TempDir())
	for _, in := range []string{"pending", "in_progress", "completed"} {
		if _, err := s.Replace([]Todo{{Content: "x", Status: in}}); err != nil {
			t.Fatalf("status %q rejected: %v", in, err)
		}
	}
	if _, err := s.Replace([]Todo{{Content: " ", Status: "pending"}}); err == nil {
		t.Fatal("empty content accepted")
	}
	if _, err := s.Replace([]Todo{{Content: "x", Status: "bogus"}}); err == nil {
		t.Fatal("bad status accepted")
	}
}

func TestAgentExposesUpdateTodosAndDispatches(t *testing.T) {
	tmp := t.TempDir()
	store := NewTodoStore(tmp)

	mc := &mockChatter{steps: []ChatResult{{Content: "done"}}}
	ag := &Agent{LLM: mc, Root: tmp, WorkDir: tmp, Todos: store}
	if _, err := ag.Run(context.Background(), "plan"); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tool := range mc.lastTool {
		if tool.Function.Name == "update_todos" {
			found = true
		}
	}
	if !found {
		t.Fatalf("update_todos not exposed: %+v", mc.lastTool)
	}

	out := ag.dispatchTool(context.Background(), ToolCall{
		ID: "c1", Type: "function",
		Function: FunctionCall{Name: "update_todos", Arguments: `{"todos":[{"content":"do it","status":"in_progress"}]}`},
	}, tmp, 1000, func(string, string) bool { return true })
	if !strings.Contains(out, "todo list updated (1 items)") {
		t.Fatalf("dispatch out=%q", out)
	}
	if len(store.List()) != 1 || store.List()[0].Content != "do it" {
		t.Fatalf("store=%+v", store.List())
	}
}
