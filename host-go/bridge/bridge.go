// Package bridge is the cgo boundary: it links the FenC-generated C11 header
// (generated/fenc_agent.h) against the Rust (`libcode_engine`) and Zig
// (`libsandbox`) shared libraries.
//
// FenC v0.1 rules enforced here:
//   - No null-terminated strings across boundaries: use `fenc_str{ptr,len}`.
//   - FFI is synchronous; Go manages concurrency with goroutines.
//   - Callee-allocates, callee-frees: every provider-allocated output is paired
//     with an immediate `defer C.<Provider>_free_*(...)`.
//   - int32_t 0 = OK, negative = error.
package bridge

/*
#cgo CFLAGS: -I${SRCDIR}/../../generated
#cgo LDFLAGS: -L${SRCDIR}/../../build/lib -Wl,-rpath,${SRCDIR}/../../build/lib -lcode_engine -lsandbox
#include <stdlib.h>
#include <string.h>
#include "fenc_agent.h"
*/
import "C"

import (
	"errors"
	"unsafe"
)

// Hello reports a health string proving the package + link are wired.
func Hello() string {
	return "hello from host-go (cgo bridge linked: libcode_engine + libsandbox)"
}

// PatchResult mirrors C `PatchResult`.
type PatchResult struct {
	Status       int32
	DiffPreview  string
	ErrorMessage string
}

// CmdOutput mirrors C `CmdOutput`.
type CmdOutput struct {
	ExitCode int32
	TimedOut bool
	Stdout   string
	Stderr   string
}

// ---- string marshaling ----

// goStringToFencStr copies a Go string into C memory. Caller MUST C.free it.
func goStringToFencStr(s string) (C.fenc_str, unsafe.Pointer) {
	n := len(s)
	buf := C.malloc(C.size_t(n + 1))
	if n > 0 {
		C.memcpy(buf, unsafe.Pointer(unsafe.StringData(s)), C.size_t(n))
	}
	*(*byte)(unsafe.Pointer(uintptr(buf) + uintptr(n))) = 0
	fs := C.fenc_str{ptr: (*C.uint8_t)(buf), len: C.size_t(n)}
	return fs, buf
}

func fencStrToGo(s C.fenc_str) string {
	if s.ptr == nil || s.len == 0 {
		return ""
	}
	return C.GoStringN((*C.char)(unsafe.Pointer(s.ptr)), C.int(s.len))
}

// withFencStr marshals `s`, runs `fn`, frees C memory afterward.
func withFencStr(s string, fn func(C.fenc_str)) {
	fs, p := goStringToFencStr(s)
	defer C.free(p)
	fn(fs)
}

// ---- CodeEngine (engine-rust) ----

// SearchSymbol runs `CodeEngine_search_symbol`. Result string is copied to Go;
// provider buffer freed with `CodeEngine_free_str`.
func SearchSymbol(root, query string) (string, error) {
	var out C.fenc_str
	var rc C.int32_t
	withFencStr(root, func(r C.fenc_str) {
		withFencStr(query, func(q C.fenc_str) {
			rc = C.CodeEngine_search_symbol(r, q, &out)
		})
	})
	// callee-allocates, callee-frees
	defer C.CodeEngine_free_str(out)
	if rc != 0 {
		return "", errors.New(codeEngineErr(int32(rc)))
	}
	return fencStrToGo(out), nil
}

// ApplyPatch runs `CodeEngine_apply_patch`. Context is validated before any
// write; provider-allocated inner strings freed with `CodeEngine_free_patch_result`.
func ApplyPatch(root, filePath, patch string) (PatchResult, error) {
	var res C.PatchResult
	var rc C.int32_t
	withFencStr(root, func(r C.fenc_str) {
		withFencStr(filePath, func(f C.fenc_str) {
			withFencStr(patch, func(p C.fenc_str) {
				rc = C.CodeEngine_apply_patch(r, f, p, &res)
			})
		})
	})
	// callee-allocates, callee-frees
	defer C.CodeEngine_free_patch_result(&res)

	pr := PatchResult{
		Status:       int32(res.status),
		DiffPreview:  fencStrToGo(res.diff_preview),
		ErrorMessage: fencStrToGo(res.error_message),
	}
	if rc != 0 {
		msg := pr.ErrorMessage
		if msg == "" {
			msg = codeEngineErr(int32(rc))
		}
		return pr, errors.New(msg)
	}
	return pr, nil
}

// ---- SandboxRunner (sandbox-zig) ----

// ExecCmd runs `SandboxRunner_exec_cmd`. Provider-allocated stdout/stderr are
// freed with `SandboxRunner_free_cmd_output`.
func ExecCmd(workDir, cmd string, timeoutMS uint64) (CmdOutput, error) {
	var out C.CmdOutput
	var rc C.int32_t
	withFencStr(workDir, func(w C.fenc_str) {
		withFencStr(cmd, func(c C.fenc_str) {
			rc = C.SandboxRunner_exec_cmd(w, c, C.uint64_t(timeoutMS), &out)
		})
	})
	// callee-allocates, callee-frees
	defer C.SandboxRunner_free_cmd_output(&out)

	co := CmdOutput{
		ExitCode: int32(out.exit_code),
		TimedOut: out.timed_out != 0,
		Stdout:   fencStrToGo(out.stdout),
		Stderr:   fencStrToGo(out.stderr),
	}
	if rc != 0 {
		return co, errors.New(sandboxErr(int32(rc)))
	}
	return co, nil
}

func codeEngineErr(rc int32) string {
	switch rc {
	case -2:
		return "invalid argument"
	case -3:
		return "io error"
	case -4:
		return "regex error"
	case -5:
		return "patch context mismatch (file not written)"
	case -6:
		return "malformed unified diff"
	case -7:
		return "panic caught at FFI boundary"
	case -8:
		return "out of memory"
	default:
		return "CodeEngine error"
	}
}

func sandboxErr(rc int32) string {
	switch rc {
	case -2:
		return "invalid argument"
	case -3:
		return "work_dir invalid or not a directory"
	case -4:
		return "failed to spawn process"
	case -5:
		return "out of memory"
	default:
		return "SandboxRunner error"
	}
}

// Phase0ABIProbe kept for backward-compatible linkage checks.
func Phase0ABIProbe() int32 {
	var empty C.fenc_str
	rc := C.SandboxRunner_exec_cmd(empty, empty, 0, nil)
	C.SandboxRunner_free_cmd_output(nil)
	return int32(rc)
}
