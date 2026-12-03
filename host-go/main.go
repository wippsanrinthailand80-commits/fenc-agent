// host-go — FenC host CLI / LLM gateway.
//
// Phase 4/5: cgo bridge, streaming LLM, ReAct loop, confirmation gate, MCP,
// and line-by-line streaming. This file provides the `fenc` CLI including
// `install` (self-install into PREFIX/bin).
package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"fencagent/host-go/bridge"
)

const version = "0.2.0"

func main() {
	// No args -> interactive FenC shell (OpenCode-style prompt).
	if len(os.Args) == 1 {
		os.Exit(replMain())
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Stdin))
}

func run(args []string, out, errOut io.Writer, in io.Reader) int {
	if len(args) == 0 {
		usage(out)
		return 0
	}

	root := envOr("FENC_ROOT", ".")

	switch args[0] {
	case "help", "-h", "--help":
		usage(out)
		return 0

	case "version", "-v", "--version":
		fmt.Fprintf(out, "fenc %s\n", version)
		return 0

	case "search":
		if len(args) < 2 {
			fmt.Fprintln(errOut, "usage: fenc search <regex>")
			return 2
		}
		res, err := bridge.SearchSymbol(root, strings.Join(args[1:], " "))
		if err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return 1
		}
		fmt.Fprint(out, res)
		return 0

	case "exec":
		if len(args) < 2 {
			fmt.Fprintln(errOut, "usage: fenc exec <cmd> [timeout_ms]")
			return 2
		}
		timeout := uint64(30_000)
		if len(args) > 2 {
			n, err := strconv.ParseUint(args[2], 10, 64)
			if err != nil {
				fmt.Fprintln(errOut, "error: invalid timeout_ms")
				return 2
			}
			timeout = n
		}
		res, err := bridge.ExecCmd(root, args[1], timeout)
		if err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return 1
		}
		fmt.Fprintf(out, "exit_code=%d timed_out=%v\nstdout:\n%s\nstderr:\n%s\n",
			res.ExitCode, res.TimedOut, res.Stdout, res.Stderr)
		if res.ExitCode != 0 {
			return int(res.ExitCode)
		}
		return 0

	case "stream":
		if len(args) < 2 {
			fmt.Fprintln(errOut, "usage: fenc stream <cmd> [timeout_ms]")
			return 2
		}
		timeout := uint64(30_000)
		if len(args) > 2 {
			n, err := strconv.ParseUint(args[2], 10, 64)
			if err != nil {
				fmt.Fprintln(errOut, "error: invalid timeout_ms")
				return 2
			}
			timeout = n
		}
		res, err := bridge.ExecCmdStream(root, args[1], timeout, func(line string) {
			fmt.Fprintln(out, line) // real-time line-by-line from Zig -> Go
		})
		if err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return 1
		}
		if res.ExitCode != 0 {
			fmt.Fprintln(errOut, "stderr:", res.Stderr)
			return int(res.ExitCode)
		}
		return 0

	case "patch":
		if len(args) < 2 {
			fmt.Fprintln(errOut, "usage: fenc patch <file> [diff-file]  (stdin if omitted)")
			return 2
		}
		var diffBytes []byte
		var err error
		if len(args) > 2 {
			diffBytes, err = os.ReadFile(args[2])
		} else {
			diffBytes, err = io.ReadAll(in)
		}
		if err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return 1
		}
		res, err := bridge.ApplyPatch(root, args[1], string(diffBytes))
		if err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return 1
		}
		fmt.Fprint(out, res.DiffPreview)
		return 0

	case "run":
		if len(args) < 2 {
			fmt.Fprintln(errOut, "usage: fenc run <prompt>")
			return 2
		}
		llm, err := llmFromEnv()
		if err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return 1
		}
		confirmConfirm := func(tool, argsJSON string) bool {
			if os.Getenv("FENC_YES") == "1" {
				return true
			}
			fmt.Fprintf(out, "Allow %s(%s)? [y/N] ", tool, argsJSON)
			line, _ := bufio.NewReader(in).ReadString('\n')
			answer := strings.ToLower(strings.TrimSpace(line))
			return answer == "y" || answer == "yes"
		}
		llm.OnDelta = func(tok string) { fmt.Fprint(out, tok) }
		ag := &Agent{
			LLM:        llm,
			Root:       root,
			WorkDir:    root,
			Confirm:    confirmConfirm,
			LocalTools: true,
			Skills:     loadSkills(root),
		}
		answer, err := ag.Run(context.Background(), strings.Join(args[1:], " "))
		if err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return 1
		}
		fmt.Fprintln(out)
		fmt.Fprintln(out, answer)
		return 0

	case "mcp":
		// MCP server over stdio: protocol on stdin/stdout, logs on stderr.
		allowRisky := os.Getenv("FENC_YES") == "1"
		srv := &MCPServer{Root: root, WorkDir: root, AllowRisky: allowRisky, Version: version}
		if allowRisky {
			fmt.Fprintln(errOut, "fenc mcp: ready (search_symbol, apply_patch, exec_cmd enabled via FENC_YES=1)")
		} else {
			fmt.Fprintln(errOut, "fenc mcp: ready (search_symbol only; set FENC_YES=1 to enable apply_patch and exec_cmd)")
		}
		if err := srv.Serve(context.Background(), in, out); err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return 1
		}
		return 0

	case "web":
		port := 8080
		if v := os.Getenv("FENC_WEB_PORT"); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				port = n
			}
		}
		if len(args) > 1 {
			if n, err := strconv.Atoi(args[1]); err == nil {
				port = n
			} else {
				fmt.Fprintln(errOut, "error: invalid port")
				return 2
			}
		}
		if err := ServeWeb(port, root); err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return 1
		}
		return 0

	case "local":
		if len(args) < 2 || args[1] == "list" {
			fmt.Fprint(out, localStatus(context.Background(), root))
			if cfg, err := loadLocalConfig(root); err == nil {
				fmt.Fprintf(out, "selected  %s/%s  %s\n", cfg.Provider, cfg.Model, cfg.BaseURL)
			} else {
				fmt.Fprintln(out, "(no local model selected — fenc local use <model>)")
			}
			return 0
		}
		switch args[1] {
		case "off":
			if err := os.Remove(localConfigPath(root)); err != nil && !os.IsNotExist(err) {
				fmt.Fprintln(errOut, "error:", err)
				return 1
			}
			fmt.Fprintln(out, "local model selection removed")
			return 0
		case "use":
			if len(args) < 3 {
				fmt.Fprintln(errOut, "usage: fenc local use <model>")
				return 2
			}
			model := args[2]
			for _, srv := range localServers(root) {
				ok, models, _ := probeLocal(context.Background(), srv)
				if !ok {
					continue
				}
				for _, m := range models {
					if m != model {
						continue
					}
					base := strings.TrimRight(srv.BaseURL, "/")
					if !strings.HasSuffix(base, "/v1") {
						base += "/v1"
					}
					if err := saveLocalConfig(root, LocalConfig{Provider: srv.Name, BaseURL: base, Model: model}); err != nil {
						fmt.Fprintln(errOut, "error:", err)
						return 1
					}
					fmt.Fprintf(out, "selected local model %s (%s -> %s)\n", model, srv.Name, base)
					return 0
				}
			}
			fmt.Fprintln(errOut, "error: model not found on a reachable local server — fenc local list")
			return 1
		default:
			fmt.Fprintln(errOut, "usage: fenc local [list|use <model>|off]")
			return 2
		}

	case "install":
		dir := ""
		if len(args) > 1 {
			dir = args[1]
		} else {
			home, err := os.UserHomeDir()
			if err != nil {
				fmt.Fprintln(errOut, "error:", err)
				return 1
			}
			dir = filepath.Join(home, ".local", "bin")
		}
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return 1
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return 1
		}
		dest := filepath.Join(dir, "fenc")
		data, err := os.ReadFile(exe)
		if err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return 1
		}
		if err := os.WriteFile(dest, data, 0o755); err != nil {
			fmt.Fprintln(errOut, "error:", err)
			return 1
		}
		fmt.Fprintf(out, "installed fenc %s -> %s\n", version, dest)
		return 0

	default:
		fmt.Fprintf(errOut, "unknown command: %s\n", args[0])
		usage(errOut)
		return 2
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func usage(w io.Writer) {
	fmt.Fprint(w, `fenc — FenC multi-language coding agent CLI

Usage:
  fenc                           interactive shell (prompts, history, slash commands)
  fenc web [port]                browser UI (http://127.0.0.1:8080)
  fenc search <regex>            ignore-aware symbol/text search (Rust)
  fenc exec <cmd> [timeout_ms]   sandboxed shell command (Zig)
  fenc stream <cmd> [timeout_ms] stream stdout line-by-line in real time
  fenc patch <file> [diff-file]  apply a unified diff (stdin if diff-file omitted)
  fenc run <prompt>              ReAct loop (needs FENC_LLM_BASE_URL + FENC_LLM_API_KEY)
  fenc mcp                       MCP server over stdio (FENC_YES=1 enables risky tools)
  fenc local [list|use <model>|off]  local AI (Ollama / LM Studio / custom)
  fenc install [dir]             copy this binary to dir/fenc (default ~/.local/bin)
  fenc version                   print version
  fenc help                      show this help

Environment:
  FENC_ROOT                workspace root (default .)
  FENC_LLM_BASE_URL        OpenAI-compatible base URL
  FENC_LLM_API_KEY         API key
  FENC_MODEL               model id (default gpt-4o-mini)
  FENC_YES=1               auto-confirm risky tool calls
`)
}
