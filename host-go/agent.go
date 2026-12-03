package main

import (
	"context"
	"encoding/json"
	"fmt"

	"fencagent/host-go/bridge"
)

// Chatter is the LLM backend used by the ReAct loop (mockable in tests).
type Chatter interface {
	ChatStream(ctx context.Context, messages []Message, tools []Tool, onDelta func(string)) (ChatResult, error)
}

// Confirmer gates risky actions. Returns true to proceed.
// (FenC v0.1/Phase 4: interactive confirmation before apply_patch or exec_cmd.)
type Confirmer func(tool string, argsJSON string) bool

// Agent is the ReAct tool-calling orchestrator.
type Agent struct {
	LLM          Chatter
	Root         string       // workspace root for CodeEngine + SandboxRunner
	MaxIter      int          // ReAct loop cap
	Confirm      Confirmer    // required for apply_patch / exec_cmd
	OnToken      func(string) // streamed LLM tokens
	OnStep       func(string) // human-readable trace
	WorkDir      string       // sandbox working dir for exec_cmd (defaults to Root)
	CmdTimeout   uint64       // exec_cmd timeout ms (default 30s)
	Todos        *TodoStore   // AI todo list exposed as the `update_todos` tool
	History      []Message    // prior conversation turns (session continuity)
	System       string       // optional system prompt override (agent role)
	LocalTools   bool         // offer read_file/write_file/list_files/web_fetch
	Skills       []Skill      // available skills (load_skill tool + descriptors)
	ActiveSkills []string     // skill bodies injected at startup
}

// FenC tool schemas exposed to the LLM.
func fencTools() []Tool {
	return []Tool{
		{
			Type: "function",
			Function: FunctionDefinition{
				Name:        "search_symbol",
				Description: "Fast ignore-aware regex symbol/text search across the workspace. Returns newline-delimited path:line:column:match.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query": map[string]any{"type": "string", "description": "regex to search for"},
					},
					"required": []string{"query"},
				},
			},
		},
		{
			Type: "function",
			Function: FunctionDefinition{
				Name:        "apply_patch",
				Description: "Apply a UNIFIED DIFF to a file (path relative to workspace root). Context is validated before writing; returns a diff preview. Risky: requires confirmation.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"file_path": map[string]any{"type": "string", "description": "path relative to workspace root"},
						"patch":     map[string]any{"type": "string", "description": "unified diff"},
					},
					"required": []string{"file_path", "patch"},
				},
			},
		},
		{
			Type: "function",
			Function: FunctionDefinition{
				Name:        "exec_cmd",
				Description: "Run a shell command in a sandboxed working directory with a strict timeout; captures stdout/stderr/exit_code. Risky: requires confirmation.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"cmd":        map[string]any{"type": "string", "description": "shell command"},
						"timeout_ms": map[string]any{"type": "integer", "description": "timeout ms", "default": 30000},
					},
					"required": []string{"cmd"},
				},
			},
		},
	}
}

// risky tools require confirmation (FenC v0.1 safety rule).
func isRisky(tool string) bool {
	return tool == "apply_patch" || tool == "exec_cmd" || tool == "write_file"
}

// Run executes the ReAct loop: prompt -> (stream) -> tool_calls -> tool results
// -> ... until the model answers with no tool calls. Returns final content.
func (a *Agent) Run(ctx context.Context, userPrompt string) (string, error) {
	maxIter := a.MaxIter
	if maxIter <= 0 {
		maxIter = 12
	}
	workDir := a.WorkDir
	if workDir == "" {
		workDir = a.Root
	}
	timeout := a.CmdTimeout
	if timeout == 0 {
		timeout = 30_000
	}
	confirm := a.Confirm
	if confirm == nil {
		// safe default: require explicit confirmation -> deny risky actions
		confirm = func(tool, args string) bool { return false }
	}

	sys := a.System
	if sys == "" {
		sys = systemPrompt()
	}
	if len(a.Skills) > 0 {
		sys += skillDescriptors(a.Skills)
		for _, name := range a.ActiveSkills {
			if sk, ok := findSkill(a.Skills, name); ok {
				sys += "\n\n## Skill: " + sk.Name + "\n" + sk.Body
			}
		}
	}
	messages := []Message{{Role: "system", Content: sys}}
	messages = append(messages, append([]Message{}, a.History...)...)
	messages = append(messages, Message{Role: "user", Content: userPrompt})

	tools := fencTools()
	if a.LocalTools {
		tools = append(tools, startingTools()...)
	}
	if a.Todos != nil {
		tools = append(tools, todoTool())
	}
	if len(a.Skills) > 0 {
		tools = append(tools, skillTool(a.Skills))
	}

	for iter := 0; iter < maxIter; iter++ {
		res, err := a.LLM.ChatStream(ctx, messages, tools, a.OnToken)
		if err != nil {
			return "", err
		}
		// record assistant turn
		messages = append(messages, Message{Role: "assistant", Content: res.Content, ToolCalls: res.ToolCalls})

		if len(res.ToolCalls) == 0 {
			return res.Content, nil // final answer
		}

		for _, tc := range res.ToolCalls {
			if a.OnStep != nil {
				a.OnStep(fmt.Sprintf("tool_call %s(%s)", tc.Function.Name, tc.Function.Arguments))
			}
			output := a.dispatchTool(ctx, tc, workDir, timeout, confirm)
			messages = append(messages, Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				Name:       tc.Function.Name,
				Content:    output,
			})
		}
	}
	return "", fmt.Errorf("ReAct loop exceeded max iterations (%d)", maxIter)
}

func (a *Agent) dispatchTool(ctx context.Context, tc ToolCall, workDir string, timeout uint64, confirm Confirmer) string {
	name := tc.Function.Name
	argsJSON := tc.Function.Arguments

	// confirmation gate BEFORE any risky file edit or shell command
	if isRisky(name) && !confirm(name, argsJSON) {
		return "error: action not confirmed by user; aborted (nothing was executed)"
	}

	if a.LocalTools {
		switch name {
		case "read_file", "write_file", "list_files", "web_fetch":
			return dispatchLocalTool(a.Root, name, argsJSON)
		}
	}

	switch name {
	case "load_skill":
		var args struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "error: invalid arguments: " + err.Error()
		}
		if sk, ok := findSkill(a.Skills, args.Name); ok {
			return "## " + sk.Name + "\n" + sk.Body
		}
		return "error: unknown skill: " + args.Name + " (use /skills to list)"

	case "search_symbol":
		var args struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "error: invalid arguments: " + err.Error()
		}
		res, err := bridge.SearchSymbol(a.Root, args.Query)
		if err != nil {
			return "error: " + err.Error()
		}
		return res

	case "apply_patch":
		var args struct {
			FilePath string `json:"file_path"`
			Patch    string `json:"patch"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "error: invalid arguments: " + err.Error()
		}
		res, err := bridge.ApplyPatch(a.Root, args.FilePath, args.Patch)
		if err != nil {
			return "error: " + err.Error()
		}
		return "applied. diff preview:\n" + res.DiffPreview

	case "update_todos":
		if a.Todos == nil {
			return "error: todo store not configured"
		}
		var args struct {
			Todos []Todo `json:"todos"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "error: invalid arguments: " + err.Error()
		}
		items, err := a.Todos.Replace(args.Todos)
		if err != nil {
			return "error: " + err.Error()
		}
		return fmt.Sprintf("todo list updated (%d items) at %s", len(items), a.Todos.Path())

	case "exec_cmd":
		var args struct {
			Cmd       string `json:"cmd"`
			TimeoutMS uint64 `json:"timeout_ms"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "error: invalid arguments: " + err.Error()
		}
		t := timeout
		if args.TimeoutMS > 0 {
			t = args.TimeoutMS
		}
		out, err := bridge.ExecCmd(workDir, args.Cmd, t)
		if err != nil {
			return "error: " + err.Error()
		}
		return fmt.Sprintf("exit_code=%d timed_out=%v\nstdout:\n%s\nstderr:\n%s",
			out.ExitCode, out.TimedOut, out.Stdout, out.Stderr)

	default:
		return "error: unknown tool: " + name
	}
}

func systemPrompt() string {
	return "You are a Senior Systems & Compiler Engineer in the FenC multi-language coding agent. " +
		"Use the provided tools (search_symbol, apply_patch, exec_cmd) to inspect and edit the workspace, then run tests. " +
		"apply_patch requires a valid unified diff with correct context; exec_cmd runs in a sandbox with a timeout. " +
		"Risky actions (apply_patch, exec_cmd) require user confirmation. When done, answer concisely."
}
