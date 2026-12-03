package main

// Local starting tools implemented in Go (no C ABI). Paths are confined to
// the workspace root; writes are gated by the same confirmer as apply_patch.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxReadBytes = 256 * 1024
	maxListItems = 1000
)

// startingTools are the Go-side tools offered alongside the FenC C-ABI tools.
func startingTools() []Tool {
	return []Tool{
		{
			Type: "function",
			Function: FunctionDefinition{
				Name: "read_file", Description: "Read a UTF-8 text file (path relative to workspace root). Max 256 KiB.",
				Parameters: map[string]any{
					"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}, "required": []string{"path"},
				},
			},
		},
		{
			Type: "function",
			Function: FunctionDefinition{
				Name: "write_file", Description: "Write text to a file (path relative to workspace root). Risky: requires confirmation.",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{"path": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}},
					"required":   []string{"path", "content"},
				},
			},
		},
		{
			Type: "function",
			Function: FunctionDefinition{
				Name: "list_files", Description: "List files under a workspace directory with optional name substring filter.",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{"path": map[string]any{"type": "string"}, "filter": map[string]any{"type": "string"}},
				},
			},
		},
		{
			Type: "function",
			Function: FunctionDefinition{
				Name: "web_fetch", Description: "Fetch a URL and return up to 256 KiB of text (read-only, 15s timeout).",
				Parameters: map[string]any{
					"type": "object", "properties": map[string]any{"url": map[string]any{"type": "string"}}, "required": []string{"url"},
				},
			},
		},
	}
}

// safeResolve keeps paths inside root (blocks `..` / absolute escape / NUL).
func safeResolve(root, rel string) (string, error) {
	if rel == "" || strings.ContainsRune(rel, 0) {
		return "", fmt.Errorf("invalid path")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	p := rel
	if !filepath.IsAbs(p) {
		p = filepath.Join(absRoot, p)
	}
	absP, err := filepath.Abs(filepath.Clean(p))
	if err != nil {
		return "", err
	}
	if absP != absRoot && !strings.HasPrefix(absP, absRoot+string(os.PathSeparator)) {
		return "", fmt.Errorf("path escapes workspace root")
	}
	return absP, nil
}

func dispatchLocalTool(root string, name, argsJSON string) string {
	switch name {
	case "read_file":
		var args struct {
			Path string `json:"path"`
		}
		if err := jsonUnmarshal(argsJSON, &args); err != nil {
			return "error: invalid arguments: " + err.Error()
		}
		p, err := safeResolve(root, args.Path)
		if err != nil {
			return "error: " + err.Error()
		}
		f, err := os.Open(p)
		if err != nil {
			return "error: " + err.Error()
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, maxReadBytes))
		if err != nil {
			return "error: " + err.Error()
		}
		return string(b)

	case "write_file":
		var args struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}
		if err := jsonUnmarshal(argsJSON, &args); err != nil {
			return "error: invalid arguments: " + err.Error()
		}
		p, err := safeResolve(root, args.Path)
		if err != nil {
			return "error: " + err.Error()
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "error: " + err.Error()
		}
		if err := os.WriteFile(p, []byte(args.Content), 0o644); err != nil {
			return "error: " + err.Error()
		}
		return fmt.Sprintf("wrote %d bytes to %s", len(args.Content), args.Path)

	case "list_files":
		var args struct {
			Path   string `json:"path"`
			Filter string `json:"filter"`
		}
		if err := jsonUnmarshal(argsJSON, &args); err != nil {
			return "error: invalid arguments: " + err.Error()
		}
		dir := args.Path
		if dir == "" {
			dir = "."
		}
		p, err := safeResolve(root, dir)
		if err != nil {
			return "error: " + err.Error()
		}
		var out []string
		_ = filepath.WalkDir(p, func(path string, d os.DirEntry, err error) error {
			if err != nil || len(out) >= maxListItems {
				return nil
			}
			name := d.Name()
			if d.IsDir() && (name == ".git" || name == "target" || name == "node_modules" || name == ".fenc") {
				return filepath.SkipDir
			}
			if d.IsDir() {
				return nil
			}
			if args.Filter != "" && !strings.Contains(name, args.Filter) {
				return nil
			}
			rel, _ := filepath.Rel(p, path)
			out = append(out, rel)
			return nil
		})
		if len(out) == 0 {
			return "(no files)"
		}
		return strings.Join(out, "\n")

	case "web_fetch":
		var args struct {
			URL string `json:"url"`
		}
		if err := jsonUnmarshal(argsJSON, &args); err != nil {
			return "error: invalid arguments: " + err.Error()
		}
		if !strings.HasPrefix(args.URL, "https://") && !strings.HasPrefix(args.URL, "http://") {
			return "error: only http(s) URLs are allowed"
		}
		client := &http.Client{Timeout: 15 * time.Second}
		resp, err := client.Get(args.URL)
		if err != nil {
			return "error: " + err.Error()
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, maxReadBytes))
		if err != nil {
			return "error: " + err.Error()
		}
		return fmt.Sprintf("HTTP %d\n%s", resp.StatusCode, string(b))
	}
	return "error: unknown local tool: " + name
}

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }
