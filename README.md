# FenC Multi-Language Coding Agent

A modular coding agent written in **Go + Rust + Zig**, bridged through
**FenC**: a custom C-like Interface Definition Language (IDL) and C-ABI code
generator. Each language does what it is best at, and FenC generates the glue
so they talk to each other through one canonical C ABI.

Current version: **0.2.0** (see [`AGENTS.md`](AGENTS.md) for the FenC v0.1/v0.2 rules).

## Architecture

```text
            fenc/spec/agent.fenc
                    │  fenc-gen (Go)
                    ▼
      generated/  (C11 header + Go/Rust/Zig glue)
        ┌───────────┼────────────┐
        ▼           ▼            ▼
   engine-rust   sandbox-zig   host-go  ◄── LLM (OpenAI-compatible, SSE)
   CodeEngine    SandboxRunner  CLI + ReAct loop (calls Rust/Zig via cgo)
```

| Component | Language | What it does |
|---|---|---|
| `fenc/` (`fenc-gen`) | Go | Parses `.fenc` IDL and generates the C11 header `fenc_agent.h` plus Rust `#[repr(C)]`/`extern "C"` and Zig `extern struct`/`export fn` glue |
| `engine-rust/` (`CodeEngine`) | Rust (cdylib) | Ignore-aware regex symbol/text search and safe unified-diff patching (context is validated before writing, returns a diff preview). Panics are caught before crossing FFI |
| `sandbox-zig/` (`SandboxRunner`, `SandboxStream`) | Zig (shared lib) | Runs shell commands in their own process group with a strict timeout and stdout/stderr capture. Supports line-by-line streaming through a `fenc_line_cb` callback (v0.2) |
| `host-go/` | Go | The `fenc` CLI: cgo bridge, streaming LLM client (SSE + tool calling), ReAct loop with a confirmation gate, and a minimal MCP client and MCP server (`fenc mcp`) |
| `orchestrator/` | Elixir | Phase 5: background multi-agent tasks via a Port (no NIF) |

`generated/` is produced by `make gen`. **Do not edit it by hand**: change
`fenc/spec/agent.fenc` and regenerate.

## Requirements

- Linux (the build produces `.so` libraries)
- `go`, `cargo`, `zig`, `cc`, `make`
- `mix` (Elixir), only for the orchestrator tests

## Install

```sh
# one-line source installer (builds from source)
curl -fsSL https://raw.githubusercontent.com/wippsanrinthailand80-commits/fenc-agent/main/install.sh | sh

# or from a checkout
make install                      # -> ~/.local/bin/fenc
PREFIX=/usr/local make install    # system-wide
```

Add `~/.local/bin` to your `PATH` if it is not already there. The installer
prints a compact step-by-step UI (source → toolchain → build → install →
verify) and ends with an **access prompt** showing `fenc`, `fenc run "…"`, and
`fenc local list`; on a terminal it can launch the agent immediately. Set
`FENC_NO_LAUNCH=1` to skip that prompt in CI.

## Usage

```sh
fenc                              # interactive shell (prompts, history, slash commands)
fenc help
fenc search '<regex>'             # ignore-aware symbol/text search (Rust)
fenc exec '<cmd>' [timeout_ms]    # run a command with a timeout (Zig), default 30000 ms
fenc stream '<cmd>' [timeout_ms]  # same, but print output line by line in real time
fenc patch <file> [diff-file]     # apply a unified diff (reads stdin if no diff-file)
fenc run '<prompt>'               # ReAct agent loop (needs LLM env vars, see below)
fenc mcp                          # run as an MCP server over stdio (see below)
fenc install [dir]                # copy this binary to dir/fenc (default ~/.local/bin)
fenc version
```

### Interactive shell

Running `fenc` with no arguments opens a prompt-driven shell:

```text
fenc 0.2.0  · /path/to/project
Plain text runs the agent.  /help for commands.  Ctrl+C cancels.
────────────────────────────────────────────────────────
❯ fenc  /path/to/project  find the config parser and explain it
```

Plain text is sent to the ReAct agent; tokens stream back as they arrive.
Slash commands (OpenCode-style essentials):

- Session: `/new`, `/sessions`, `/resume <id>`, `/export [path]`, `/undo`, `/redo`
- Models & agents: `/models [provider]`, `/provider [name]`, `/agent [role]` (`build`, `review`, `plan`, `explain`)
- Context: `/btw <question>` (side question, not saved), `/editor [text]` (uses `$VISUAL`/`$EDITOR`)
- Tools: `/tools`, `/todos`, `/mcps`, `/reload`
- Work: `/run <prompt>`, `/search <regex>`, `/exec <cmd>`, `/stream <cmd>`, `/patch <file> [diff-file]`
- State: `/status`, `/history`, `/root [dir]`, `/model [id]`, `/yes on|off`, `/clear`, `/version`, `/exit`

Sessions persist at `<root>/.fenc/sessions/<id>.json`. Before and after each
turn FenC captures a **workspace snapshot** (text files, excluding `.git`,
`.fenc`, `target`, `build`, `node_modules`); `/undo`/`/redo` restore both files
and conversation turns. Files created after a snapshot are removed on undo, so
review the printed file count. `/btw` uses the session as context but never
writes to it.

**Attachments & multi-line:** type `@path/to/file` (optionally
`@path#L20-45`) in a prompt to inject that file (or line range) into the
context; tokens that do not resolve to a workspace file are left as text.
Enter submits; **Ctrl+J**, **Shift+Enter**, or **Alt+Enter** insert a newline. Nine starting tools are ready: `search_symbol`, `apply_patch`, `exec_cmd`,
`update_todos`, `read_file`, `write_file`, `list_files`, `web_fetch`,
`load_skill`. The agent maintains an **AI todo list** with
`update_todos`; view it with `/todos` (persisted at `<root>/.fenc/todos.json`). Use `↑/↓` for history,
`←/→` to edit, `Ctrl+C` to cancel, `Ctrl+D` to exit. Risky tools ask
`Allow tool(args)? [y/N]` inline; `/yes on` skips that prompt.

### Web UI

```sh
fenc web            # http://127.0.0.1:8080  (FENC_WEB_PORT or: fenc web 3000)
```

A zero-dependency browser UI: chat with streamed tokens, tool-call steps,
session list, provider/model selectors, tools + skills rail, and an
`allow risky` switch (risky tools are blocked and reported inline when off).
It talks to the same Agent, sessions, tools, skills, and local-AI stack as the
CLI via a small JSON/SSE API (`/api/status`, `/api/sessions`, `/api/session`,
`/api/models`, `/api/model`, `/api/chat`). Enter sends, Shift+Enter inserts a
newline. The page is embedded in the binary — no static files to deploy.

### Local AI (no API key)

FenC discovers local models from **Ollama** (`http://localhost:11434`) and
**LM Studio** (`http://localhost:1234`), plus any custom OpenAI-compatible
endpoint set via `FENC_LLM_BASE_URL` / `FENC_BASEURL`.

```sh
fenc local list                 # show reachable servers + their models
fenc local use llama3.1:latest  # select one (saved to <root>/.fenc/local.json)
fenc local off                  # forget the selection
fenc run "explain this repo"    # now uses the local model, no key needed
```

In the shell: `/local`, `/local use <model>`, `/local off`, and
`/models ollama` / `/models lmstudio` / `/models local` for **live** model
lists. The selected provider is `local`; override with `FENC_PROVIDER`.
Selection lives at `<root>/.fenc/local.json` — no credentials are stored.

### Starting tools & skills

| Tool | Backing | Confirm |
|---|---|---|
| `search_symbol` | Rust `CodeEngine` | no |
| `apply_patch` | Rust `CodeEngine` | yes |
| `exec_cmd` | Zig `SandboxRunner` | yes |
| `update_todos` | AI todo store | no |
| `read_file` / `write_file` / `list_files` / `web_fetch` | Go local tools (paths confined to `FENC_ROOT`) | `write_file` yes |
| `load_skill` | Skill registry | no |

Four built-in skills ship with the shell: `code-review`, `explain`, `test`, `git`.
Use `/skills` to list and `/skill <name>` to toggle one into the system prompt;
the agent can also fetch any skill body with `load_skill`. Add your own at
`<root>/.fenc/skills/<name>/SKILL.md`:

```markdown
---
name: my-skill
description: What it is for
---
Step-by-step instructions for the agent.
```

### Environment variables

| Variable | Meaning | Default |
|---|---|---|
| `FENC_ROOT` | Workspace root | `.` |
| `FENC_PROVIDER` | Provider: `openai`, `anthropic`, `gemini`, `openrouter`, `groq`, `deepseek`, `mistral`, `together`, `ollama`, `lmstudio` | auto-detected from key env |
| `FENC_APIKEY` / `FENC_LLM_API_KEY` | Provider-agnostic API key override | provider env below |
| `FENC_BASEURL` / `FENC_LLM_BASE_URL` | Base URL override | provider preset |
| `FENC_MODEL` | Model id | provider default |

Provider-specific key env vars: `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`,
`GEMINI_API_KEY` (or `GOOGLE_API_KEY`), `OPENROUTER_API_KEY`, `GROQ_API_KEY`,
`DEEPSEEK_API_KEY`, `MISTRAL_API_KEY`, `TOGETHER_API_KEY`. Ollama and LM Studio
are local and need no key. Inside the shell use `/provider <name>` to switch
and `/models <provider>` to list models; `/status` shows the active pair.
| `FENC_YES=1` | Auto-confirm risky tool calls. For `fenc mcp`: also offer `apply_patch` and `exec_cmd` | off |

### How `fenc run` works

`fenc run` starts a ReAct loop (max 12 iterations): the model streams its
answer, may call tools, sees the results, and repeats until it replies without
a tool call. Tools exposed to the model:

| Tool | Backed by | Needs confirmation |
|---|---|---|
| `search_symbol` | Rust `CodeEngine` | no |
| `apply_patch` | Rust `CodeEngine` | **yes** |
| `exec_cmd` | Zig `SandboxRunner` | **yes** |

Before `apply_patch` or `exec_cmd` runs, the CLI asks `Allow tool(args)? [y/N]`.
Anything other than `y`/`yes` aborts that call and nothing is executed.
`FENC_YES=1` skips the prompt, so use it only in environments you trust.

### Use FenC as an MCP server

`fenc mcp` speaks MCP (JSON-RPC 2.0, newline-delimited, stdio transport), so
any MCP client (Claude Desktop, Cursor, ...) can use FenC's tools directly.
Example client config:

```json
{
  "mcpServers": {
    "fenc": {
      "command": "fenc",
      "args": ["mcp"],
      "env": { "FENC_ROOT": "/path/to/your/project" }
    }
  }
}
```

By default only the read-only `search_symbol` tool is offered. Because the
protocol owns stdin/stdout, the server cannot ask you for confirmation, so
`apply_patch` and `exec_cmd` are listed and callable only when the server is
started with `FENC_YES=1` (add it to `env` above). Without it, calling them
returns an error. Logs go to stderr.

## Build & test

```sh
make build        # gen + zig + rust + go
make test         # build, then Go + Rust + Zig unit tests
make test-integration   # Go tests through the C ABI (cgo)
(cd orchestrator && mix test)
make clean
```

## FenC ABI rules (summary)

The full rules are in [`AGENTS.md`](AGENTS.md). In short:

- Strings and buffers cross the boundary as `fenc_str` / `fenc_bytes` (`ptr` + `len`), never null-terminated.
- Whoever allocates, frees: memory returned by Rust or Zig must be released with the provider's `*_free_*` function (paired with `defer` on the Go side).
- Fallible functions return `int32_t` (`0` = OK, negative = error) and write results to out-pointers.
- No panics across FFI.

## Project status

- Implemented: FenC codegen, Rust engine, Zig runner (with line streaming), Go host with streaming LLM, ReAct loop, confirmation gate.
- MCP server: `fenc mcp` (`host-go/mcp_server.go`) exposes the FenC tools to MCP clients.
- The MCP client in `host-go/mcp.go` (stdio, JSON-RPC 2.0) is a library only for now. It is not yet exposed through the `fenc` CLI or offered to the model as a tool.
- `orchestrator/` (Elixir) is Phase 5.

## License

[MIT](LICENSE) © 2026 wippsanrinthailand80-commits
