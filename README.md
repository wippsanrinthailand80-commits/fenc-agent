# FenC Multi-Language Coding Agent

A modular coding agent bridging **Go + Rust + Zig** through **FenC**, a custom
C-like Interface Definition Language and **C-ABI** code generator, per
[`AGENTS.md`](AGENTS.md) and the FenC v0.1/v0.2 rules.

- **`fenc-gen` (Go)** parses `.fenc` IDL → canonical C11 `fenc_agent.h` +
  Rust `#[repr(C)]`/`extern "C"` + Zig `extern struct`/`export fn` glue.
- **`engine-rust` (Rust cdylib `CodeEngine`)** ignore-aware regex symbol search
  (`ignore`+`regex`) + safe unified-diff `apply_patch` (context validated before
  writing + diff preview) + `catch_unwind` + callee-frees.
- **`sandbox-zig` (Zig shared lib `SandboxRunner` + `SandboxStream`)** shell
  commands in `setsid` process-group isolation, strict timeout kill, stdout/stderr
  capture, no leaks (GPA-checked); **v0.2 line-by-line streaming** via
  `fenc_line_cb` function pointer.
- **`host-go` (Go host)** cgo bridge (safe string↔`fenc_str`, paired
  `defer C.*_free_*`), OpenAI-compatible **streaming LLM** (SSE + tool calling),
  **ReAct** loop with **confirmation gate**, **MCP** client, and streaming.
- **`orchestrator` (Elixir, Phase 5)** background **multi-agent** tasks via
  **Port** (no NIF).

## Install CLI
```sh
# one-line source installer (needs go, cargo, zig, cc, make):
curl -fsSL https://raw.githubusercontent.com/wippsanrinthailand80-commits/fenc-agent/main/install.sh | sh
# or from a checkout:
make install                      # -> ~/.local/bin/fenc
PREFIX=/usr/local make install    # system-wide
```
Then: `fenc help`, `fenc search <regex>`, `fenc exec '<cmd>'`, `fenc stream '<cmd>'`,
`fenc patch <file> <diff>`, `fenc run '<prompt>'` (needs LLM env vars), `fenc install [dir]`.

## Build & test
```sh
make build && make test   # gen + zig + rust + go, unit + C-ABI integration
(cd orchestrator && mix test)
```

Generated `generated/` is produced by `make gen`; **do not edit it**.

## License

[MIT](LICENSE) © 2026 wippsanrinthailand80-commits
