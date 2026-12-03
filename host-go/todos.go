package main

// AI todos: a small persistent task list the ReAct agent can maintain via the
// `update_todos` tool, and the user can inspect with `/todos` in the shell.
// Stored at <root>/.fenc/todos.json (workspace-scoped).

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type Todo struct {
	ID      int    `json:"id"`
	Content string `json:"content"`
	Status  string `json:"status"` // pending | in_progress | completed
}

type TodoStore struct {
	mu    sync.Mutex
	path  string
	items []Todo
	next  int
}

func NewTodoStore(root string) *TodoStore {
	t := &TodoStore{path: filepath.Join(root, ".fenc", "todos.json")}
	t.load()
	return t
}

func (t *TodoStore) load() {
	data, err := os.ReadFile(t.path)
	if err != nil {
		return
	}
	var items []Todo
	if json.Unmarshal(data, &items) != nil {
		return
	}
	t.items = items
	t.next = 0
	for _, it := range items {
		if it.ID > t.next {
			t.next = it.ID
		}
	}
}

// Replace validates and persists the full list (IDs assigned server-side).
func (t *TodoStore) Replace(items []Todo) ([]Todo, error) {
	clean := make([]Todo, 0, len(items))
	for _, it := range items {
		content := strings.TrimSpace(it.Content)
		if content == "" {
			return nil, fmt.Errorf("todo content cannot be empty")
		}
		status := it.Status
		if status == "" {
			status = "pending"
		}
		switch status {
		case "pending", "in_progress", "completed":
		default:
			return nil, fmt.Errorf("invalid todo status %q", status)
		}
		t.next++
		clean = append(clean, Todo{ID: t.next, Content: content, Status: status})
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(t.path), 0o755); err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(t.path, append(data, '\n'), 0o644); err != nil {
		return nil, err
	}
	t.items = clean
	return clean, nil
}

func (t *TodoStore) List() []Todo {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Todo, len(t.items))
	copy(out, t.items)
	return out
}

func (t *TodoStore) Path() string { return t.path }

// todoTool exposes the agent-facing tool definition.
func todoTool() Tool {
	return Tool{
		Type: "function",
		Function: FunctionDefinition{
			Name:        "update_todos",
			Description: "Replace the AI todo list with the given items (id assigned automatically). Use for multi-step tasks; statuses: pending, in_progress, completed.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"todos": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"content": map[string]any{"type": "string"},
								"status":  map[string]any{"type": "string", "enum": []string{"pending", "in_progress", "completed"}},
							},
							"required": []string{"content"},
						},
					},
				},
				"required": []string{"todos"},
			},
		},
	}
}
