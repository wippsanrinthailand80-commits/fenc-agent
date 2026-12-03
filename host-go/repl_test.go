package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type scriptLines struct {
	items []string
	i     int
}

func (s *scriptLines) ReadLine(prompt string) (string, error) {
	if s.i >= len(s.items) {
		return "", io.EOF
	}
	v := s.items[s.i]
	s.i++
	return v, nil
}

func TestSplitCommand(t *testing.T) {
	cases := []struct{ in, name, arg string }{
		{"  hello world  ", "run", "hello world"},
		{"/help", "help", ""},
		{"/search  foo bar", "search", "foo bar"},
		{"/", "", ""},
		{"/yes on", "yes", "on"},
	}
	for _, c := range cases {
		n, a := splitCommand(c.in)
		if n != c.name || a != c.arg {
			t.Fatalf("splitCommand(%q) = (%q,%q), want (%q,%q)", c.in, n, a, c.name, c.arg)
		}
	}
}

func TestREPLLoopCommands(t *testing.T) {
	tmp := t.TempDir()
	var out, errOut bytes.Buffer
	lines := &scriptLines{items: []string{
		"/version",
		"/root " + tmp,
		"/yes on",
		"/help",
		"/todos",
		"/tools",
		"/provider",
		"/models",
		"/new",
		"/sessions",
		"/undo",
		"/redo",
		"/skills",
		"/skill code-review",
		"/agent review",
		"/agent",
		"/mcps",
		"/reload",
		"/btw why?",
		"/resume nope",
		"/export",
		"/status",
		"/history",
		"/bogus",
		"/exit",
	}}
	r := &repl{out: &out, errOut: &errOut, lines: lines, root: ".", model: "m", llm: nil}
	r.todos = NewTodoStore(".")
	r.sessions = NewSessionStore(".")
	r.session = r.sessions.Create(".")
	r.skills = loadSkills(".")
	if code := r.loop(); code != 0 {
		t.Fatalf("loop code=%d err=%s", code, errOut.String())
	}
	s := out.String()
	for _, want := range []string{"fenc 0.2.0", "/search", "/todos", "/tools", "/provider", "/models", "/new", "/sessions", "/skills", "/skill", "code-review", "builtin", "/agent", "/mcps", "/reload", "/status", "/history", "search_symbol", "update_todos", "(no todos)", "openai", "anthropic", "gemini", "review", "MCP", "new session", "bye"} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q in output:\n%s", want, s)
		}
	}
	if r.root != tmp || !r.yes {
		t.Fatalf("state: root=%q yes=%v", r.root, r.yes)
	}
	if !strings.Contains(errOut.String(), "unknown command") || !strings.Contains(errOut.String(), "LLM not configured") {
		t.Fatalf("unknown command not on errOut: %q", errOut.String())
	}
}

func TestREPLConfirmGate(t *testing.T) {
	var out, errOut bytes.Buffer
	lines := &scriptLines{items: []string{"y", "no"}}
	r := &repl{out: &out, errOut: &errOut, lines: lines, root: "."}
	if !r.confirm("exec_cmd", `{"cmd":"x"}`) {
		t.Fatal("y should confirm")
	}
	if r.confirm("apply_patch", `{"x":1}`) {
		t.Fatal("no should deny")
	}

	r.yes = true
	if !r.confirm("exec_cmd", "{}") {
		t.Fatal("auto-confirm should allow")
	}
	if len(lines.items) != lines.i {
		t.Fatalf("auto-confirm consumed input: %d/%d", lines.i, len(lines.items))
	}
}

func TestREPLSearchAndChatWithoutLLM(t *testing.T) {
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "x.go"), []byte("needle here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	lines := &scriptLines{items: []string{"/search needle", "chat with no llm", "/exit"}}
	r := &repl{out: &out, errOut: &errOut, lines: lines, root: tmp}
	r.todos = NewTodoStore(tmp)
	r.sessions = NewSessionStore(tmp)
	r.session = r.sessions.Create(tmp)
	r.skills = loadSkills(tmp)
	if code := r.loop(); code != 0 {
		t.Fatalf("loop code=%d", code)
	}
	if !strings.Contains(out.String(), "x.go:1:") {
		t.Fatalf("search output=%q", out.String())
	}
	if !strings.Contains(errOut.String(), "LLM not configured") {
		t.Fatalf("chat error=%q", errOut.String())
	}
}

func TestREPLHelpMentionsDesignCommands(t *testing.T) {
	var out bytes.Buffer
	r := &repl{out: &out, errOut: &bytes.Buffer{}, root: "."}
	r.printHelp()
	for _, want := range []string{"/stream", "/patch", "/yes", "Ctrl+D"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("help missing %q", want)
		}
	}
}
