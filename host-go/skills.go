package main

// Basic skills: small, focused instruction sets loaded from
// <root>/.fenc/skills/<name>/SKILL.md, plus four built-ins. Skills are shown
// to the agent as descriptors; /skill selects one for full injection, and the
// `load_skill` tool fetches one on demand.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Skill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Body        string `json:"body"`
	Builtin     bool   `json:"builtin"`
}

func builtinSkills() []Skill {
	return []Skill{
		{
			Name: "code-review", Description: "Review code and diffs for bugs, risks, and edge cases.", Builtin: true,
			Body: `Review workflow:
1. Use search_symbol / read_file to locate the change and its callers.
2. Check error handling, boundary checks, concurrency, and resource cleanup (especially FenC free_* pairing).
3. Run the relevant tests with exec_cmd.
4. Report findings as file:line — severity — concrete fix. Do not edit unless asked.`,
		},
		{
			Name: "explain", Description: "Explain code with concrete references and no edits.", Builtin: true,
			Body: `Explain workflow:
1. Locate the entry point with search_symbol.
2. Read the minimal set of files needed with read_file.
3. Explain control flow and data flow with file:line references.
4. Note invariants and FenC ABI rules where relevant. Do not edit files.`,
		},
		{
			Name: "test", Description: "Run and fix the project's test suite.", Builtin: true,
			Body: `Test workflow:
1. Inspect Makefile / Cargo.toml / go.mod for the test commands.
2. Run ` + "`make test`" + ` first; include Zig, Rust, Go, and Elixir suites where present.
3. On failure, isolate the failing tool/language, fix the smallest cause, and re-run the full suite.
4. Report exact command output.`,
		},
		{
			Name: "git", Description: "Safe git workflow: status, diff, commit, push.", Builtin: true,
			Body: `Git workflow:
1. ` + "`git status --short`" + ` and ` + "`git diff --stat`" + ` before touching anything.
2. Never commit secrets, tokens, or generated/ artifacts.
3. Commit with a focused message; show the diff summary.
4. Pull/rebase before pushing; if push is rejected, inspect before forcing.`,
		},
	}
}

// loadSkills reads built-ins plus any user skills under .fenc/skills/*/SKILL.md.
func loadSkills(root string) []Skill {
	skills := builtinSkills()
	base := filepath.Join(root, ".fenc", "skills")
	entries, err := os.ReadDir(base)
	if err != nil {
		return skills
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(base, e.Name(), "SKILL.md"))
		if err != nil {
			continue
		}
		skills = append(skills, parseSkill(string(data), e.Name()))
	}
	return skills
}

func parseSkill(raw, fallbackName string) Skill {
	s := Skill{Name: fallbackName}
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	front := false
	var body []string
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if i == 0 && trimmed == "---" {
			front = true
			continue
		}
		if front && trimmed == "---" {
			front = false
			continue
		}
		if front {
			if k, v, ok := strings.Cut(trimmed, ":"); ok {
				switch strings.TrimSpace(k) {
				case "name":
					s.Name = strings.TrimSpace(v)
				case "description":
					s.Description = strings.TrimSpace(v)
				}
			}
			continue
		}
		body = append(body, line)
	}
	s.Body = strings.TrimSpace(strings.Join(body, "\n"))
	if s.Description == "" {
		s.Description = "User-defined skill"
	}
	return s
}

func skillTool(skills []Skill) Tool {
	names := make([]string, 0, len(skills))
	for _, s := range skills {
		names = append(names, s.Name)
	}
	return Tool{
		Type: "function",
		Function: FunctionDefinition{
			Name: "load_skill", Description: "Load the full instructions of a named skill. Available: " + strings.Join(names, ", "),
			Parameters: map[string]any{
				"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}, "required": []string{"name"},
			},
		},
	}
}

func findSkill(skills []Skill, name string) (Skill, bool) {
	for _, s := range skills {
		if s.Name == name {
			return s, true
		}
	}
	return Skill{}, false
}

func skillDescriptors(skills []Skill) string {
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nAvailable skills (use load_skill for full instructions):\n")
	for _, s := range skills {
		fmt.Fprintf(&b, "- %s: %s\n", s.Name, s.Description)
	}
	return b.String()
}
