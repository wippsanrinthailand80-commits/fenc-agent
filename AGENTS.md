# Project Context: FenC Multi-Language Coding Agent

You are a Senior Systems & Compiler Engineer helping build a modular Coding Agent composed of multiple programming languages bridged via **FenC** (a custom C-like Interface Definition Language and C-ABI code generator).

## 1. Architecture & Language Responsibilities
- **FenC (`fenc-gen` written in Go)**: Parses `.fenc` IDL files and generates:
  - `fenc_agent.h` (Canonical C11 ABI Header)
  - Language-specific FFI bindings (Go `cgo`, Rust `extern "C"`, Zig `export fn`)
- **Host / CLI / LLM Gateway (`host-go` in Go)**:
  - Handles user CLI/TUI, LLM streaming API (SSE), conversation state, and the main ReAct / tool-calling loop.
  - Acts as the sole orchestrator calling Rust and Zig shared libraries via `cgo`.
- **Code Intelligence & Patch Engine (`engine-rust` in Rust, `cdylib`)**:
  - High-speed symbol/text search, Tree-sitter AST inspection, and safe unified-diff file patching.
- **Sandbox & Process Runner (`sandbox-zig` in Zig, shared library)**:
  - Executes shell commands with strict timeout, working directory isolation, and stdout/stderr capture.

## 2. FenC v0.1 ABI & Memory Ownership Rules (STRICT)
1. **No Null-Terminated Strings Across Boundaries**: Always use `fenc_str { const uint8_t* ptr; size_t len; }` and `fenc_bytes { const uint8_t* ptr; size_t len; }`.
2. **Callee-Allocates, Callee-Frees**:
   - Any string, buffer, or struct allocated by Rust or Zig and returned to Go MUST be freed by calling the provider's corresponding `free_*` function (e.g., `CodeEngine_free_str`, `SandboxRunner_free_cmd_output`).
   - In Go, ALWAYS pair every FFI call that allocates output with `defer C.<Provider>_free_*(...)` immediately.
3. **Error Handling**: All fallible FFI functions return `int32_t` (`0` = OK, negative = error code). Output values and error messages are written to out-pointers.
4. **No Cross-Runtime Async Callbacks in v0.1**: Keep FFI boundaries synchronous per tool call. Go manages concurrency using goroutines around synchronous C-ABI calls.
5. **No Panics Across FFI**: Rust functions MUST catch panics (`std::panic::catch_unwind`) before returning across `extern "C"`.

## 3. Repository Structure
```text
.
├── fenc/                  # FenC IDL specs (.fenc) & fenc-gen compiler/codegen (Go)
│   ├── spec/agent.fenc
│   └── cmd/fenc-gen/
├── generated/             # Auto-generated headers & FFI glue (DO NOT EDIT MANUALLY)
├── engine-rust/           # Rust cdylib (CodeEngine)
├── sandbox-zig/           # Zig shared lib (SandboxRunner)
├── host-go/               # Go CLI + LLM Loop + cgo bindings
├── Makefile               # Unified build & test pipeline
└── AGENTS.md
```

## 4. Engineering Standards & Workflow
- Work strictly one milestone at a time. Do not scaffold future phases until the current phase compiles and passes tests.
- Every phase MUST include automated verification (unit tests + FFI boundary memory-leak check / ASan or `valgrind` where applicable).
- Never modify files inside `generated/` manually; always update `fenc/spec/agent.fenc` and re-run `fenc-gen`.
- Before finishing any task, run `make build && make test` and report exact command outputs.
