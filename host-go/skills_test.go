package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuiltinSkills(t *testing.T) {
	skills := builtinSkills()
	for _, want := range []string{"code-review", "explain", "test", "git"} {
		if _, ok := findSkill(skills, want); !ok {
			t.Fatalf("missing built-in skill %s", want)
		}
	}
	sk, ok := findSkill(skills, "test")
	if !ok || !strings.Contains(sk.Body, "make test") {
		t.Fatalf("test skill=%+v", sk)
	}
}

func TestLoadUserSkill(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".fenc", "skills", "custom")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw := "---\nname: custom\ndescription: A user skill\n---\nDo the custom thing.\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	skills := loadSkills(root)
	sk, ok := findSkill(skills, "custom")
	if !ok || sk.Description != "A user skill" || !strings.Contains(sk.Body, "Do the custom thing") {
		t.Fatalf("user skill=%+v", sk)
	}
	if len(skills) != 5 {
		t.Fatalf("skills=%d", len(skills))
	}
	if !strings.Contains(skillDescriptors(skills), "custom: A user skill") {
		t.Fatal("descriptor missing")
	}
}

func TestSkillToolAndDispatch(t *testing.T) {
	skills := builtinSkills()
	tool := skillTool(skills)
	if tool.Function.Name != "load_skill" || !strings.Contains(tool.Function.Description, "code-review") {
		t.Fatalf("tool=%+v", tool)
	}
	ag := &Agent{Root: t.TempDir(), Skills: skills}
	out := ag.dispatchTool(nil, toolCall("load_skill", `{"name":"git"}`), ".", 1000, nil)
	if !strings.Contains(out, "git status") {
		t.Fatalf("dispatch=%q", out)
	}
	out = ag.dispatchTool(nil, toolCall("load_skill", `{"name":"nope"}`), ".", 1000, nil)
	if !strings.Contains(out, "unknown skill") {
		t.Fatalf("bad dispatch=%q", out)
	}
}

func toolCall(name, args string) ToolCall {
	return ToolCall{ID: "t1", Type: "function", Function: FunctionCall{Name: name, Arguments: args}}
}
