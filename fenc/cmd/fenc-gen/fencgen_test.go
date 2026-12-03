package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sample = `
// test module
module agent;

struct fenc_str {
    ptr: *const u8,
    len: usize,
}

struct PatchResult {
    status: i32,
    diff_preview: fenc_str,
    error_message: fenc_str;
}

@provider("rust")
interface CodeEngine {
    fn search_symbol(root: fenc_str, query: fenc_str, out_results: *mut fenc_str) -> i32;
    fn apply_patch(root: fenc_str, file_path: fenc_str, patch: fenc_str, out_result: *mut PatchResult) -> i32;
    fn free_str(s: fenc_str) -> void;
    fn free_patch_result(result: *mut PatchResult) -> void;
}

@provider("zig")
interface SandboxRunner {
    fn exec_cmd(work_dir: fenc_str, cmd: fenc_str, timeout_ms: u64, out_cmd: *mut CmdOutput) -> i32;
    fn free_cmd_output(out: *mut CmdOutput) -> void;
}

struct CmdOutput {
    exit_code: i32,
    timed_out: i32,
    stdout: fenc_str,
    stderr: fenc_str,
}
`

func TestLexCommentsAndStrings(t *testing.T) {
	toks, err := lex(`module a; @provider("rust") // hi
/* block */ interface X {}`)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, tk := range toks {
		if tk.kind != tokEOF {
			texts = append(texts, tk.text)
		}
	}
	joined := strings.Join(texts, " ")
	for _, want := range []string{"module", "a", "@", "provider", "rust", "interface", "X"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing token %q in %q", want, joined)
		}
	}
}

func TestParseSample(t *testing.T) {
	m, err := parse(sample)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "agent" {
		t.Fatalf("module name = %q", m.Name)
	}
	if len(m.Structs) != 3 {
		t.Fatalf("structs = %d", len(m.Structs))
	}
	if len(m.Interfaces) != 2 {
		t.Fatalf("interfaces = %d", len(m.Interfaces))
	}
	ce := m.Interfaces[0]
	if ce.Provider != "rust" || ce.Name != "CodeEngine" {
		t.Fatalf("interface0 = %+v", ce)
	}
	if len(ce.Methods) != 4 {
		t.Fatalf("CodeEngine methods = %d", len(ce.Methods))
	}
	ap := ce.Methods[1]
	if ap.Name != "apply_patch" || ap.Ret.Name != "i32" {
		t.Fatalf("apply_patch = %+v", ap)
	}
	last := ap.Params[len(ap.Params)-1]
	if last.Type.Ptr != "mut" || last.Type.Name != "PatchResult" {
		t.Fatalf("out param = %+v", last)
	}
	if ce.Methods[2].Ret.Name != "void" {
		t.Fatalf("free_str ret = %+v", ce.Methods[2].Ret)
	}
	sr := m.Interfaces[1]
	if sr.Provider != "zig" || sr.Name != "SandboxRunner" {
		t.Fatalf("interface1 = %+v", sr)
	}
	if sr.Methods[0].Params[2].Type.Name != "u64" {
		t.Fatalf("timeout type = %+v", sr.Methods[0].Params[2].Type)
	}
}

func TestParseErrors(t *testing.T) {
	for _, bad := range []string{
		`interface X { fn y() -> i32 }`, // missing provider is fine actually; keep for control
		`struct S { a: *i32 }`,          // pointer without const/mut
		`struct S { a: i32`,             // unterminated
		`@wat("x") interface X {}`,      // unknown annotation
		`@provider(x) interface X {}`,   // non-string provider
	} {
		if bad == `interface X { fn y() -> i32 }` {
			continue // no annotation required
		}
		if _, err := parse(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}

func TestEmitC(t *testing.T) {
	m, err := parse(sample)
	if err != nil {
		t.Fatal(err)
	}
	h := emitC(m)
	for _, want := range []string{
		"#ifndef FENC_AGENT_H",
		"#include <stdint.h>",
		"extern \"C\" {",
		"typedef struct fenc_str {",
		"const uint8_t* ptr;",
		"size_t len;",
		"int32_t status;",
		"fenc_str diff_preview;",
		"int32_t CodeEngine_apply_patch(fenc_str root, fenc_str file_path, fenc_str patch, PatchResult* out_result);",
		"int32_t CodeEngine_search_symbol(fenc_str root, fenc_str query, fenc_str* out_results);",
		"void CodeEngine_free_str(fenc_str s);",
		"void CodeEngine_free_patch_result(PatchResult* result);",
		"int32_t SandboxRunner_exec_cmd(fenc_str work_dir, fenc_str cmd, uint64_t timeout_ms, CmdOutput* out_cmd);",
		"void SandboxRunner_free_cmd_output(CmdOutput* out);",
		"typedef struct CmdOutput {",
	} {
		if !strings.Contains(h, want) {
			t.Fatalf("C header missing %q\n---\n%s", want, h)
		}
	}
}

func TestEmitRust(t *testing.T) {
	m, err := parse(sample)
	if err != nil {
		t.Fatal(err)
	}
	r := emitRust(m, "rust")
	for _, want := range []string{
		"#[repr(C)]",
		"pub struct fenc_str",
		"pub ptr: *const u8,",
		"pub len: usize,",
		"pub trait CodeEngine",
		"#[no_mangle]",
		`pub extern "C" fn CodeEngine_apply_patch(`,
		"*mut PatchResult",
		"-> i32",
		`pub extern "C" fn CodeEngine_free_str(`,
	} {
		if !strings.Contains(r, want) {
			t.Fatalf("rust missing %q\n---\n%s", want, r)
		}
	}
	// zig-provided interfaces must NOT leak into the rust file
	if strings.Contains(r, "SandboxRunner_exec_cmd") {
		t.Fatal("rust output contains zig provider symbols")
	}
}

func TestEmitZig(t *testing.T) {
	m, err := parse(sample)
	if err != nil {
		t.Fatal(err)
	}
	z := emitZig(m, "zig")
	for _, want := range []string{
		"pub const fenc_str = extern struct",
		"ptr: [*c]const u8,",
		"len: usize,",
		"pub const CmdOutput = extern struct",
		"pub export fn SandboxRunner_exec_cmd(",
		"[*c]CmdOutput",
		"callconv(.C)",
		"pub export fn SandboxRunner_free_cmd_output(",
	} {
		if !strings.Contains(z, want) {
			t.Fatalf("zig missing %q\n---\n%s", want, z)
		}
	}
	if strings.Contains(z, "CodeEngine_apply_patch") {
		t.Fatal("zig output contains rust provider symbols")
	}
}

func TestGenerateWritesAllFiles(t *testing.T) {
	m, err := parse(sample)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := generate(m, dir); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"fenc_agent.h", "code_engine_ffi.rs", "sandbox_ffi.zig"} {
		data, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			t.Fatalf("missing %s: %v", n, err)
		}
		if len(data) == 0 {
			t.Fatalf("empty %s", n)
		}
	}
}

func TestCTypeMapping(t *testing.T) {
	cases := map[string]string{
		"i32": "int32_t", "u8": "uint8_t", "u64": "uint64_t", "usize": "size_t",
		"isize": "ptrdiff_t", "f32": "float", "f64": "double", "bool": "bool", "void": "void",
	}
	for in, want := range cases {
		if got := cType(Type{Name: in}); got != want {
			t.Fatalf("cType(%s) = %s, want %s", in, got, want)
		}
	}
	if got := cType(Type{Name: "u8", Ptr: "const"}); got != "const uint8_t*" {
		t.Fatalf("ptr const = %s", got)
	}
	if got := cType(Type{Name: "PatchResult", Ptr: "mut"}); got != "PatchResult*" {
		t.Fatalf("ptr mut = %s", got)
	}
}
