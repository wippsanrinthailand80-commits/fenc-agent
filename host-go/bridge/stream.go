package bridge

/*
// NOTE: cgo rule — a file using //export cannot contain C definitions in its
// preamble; only includes here.
#include "fenc_agent.h"
fenc_line_cb fenc_go_line_cb(void);
*/
import "C"

import (
	"errors"
	"runtime/cgo"
	"unsafe"
)

// ExecCmdStream runs `SandboxStream_exec_cmd_stream`. Each stdout line is
// delivered to `onLine` in real time (Zig -> C `fenc_line_cb` -> Go callback),
// and full captured output + exit status is returned. Provider-allocated
// strings are freed with `SandboxRunner_free_cmd_output`.
func ExecCmdStream(workDir, cmd string, timeoutMS uint64, onLine func(line string)) (CmdOutput, error) {
	var out C.CmdOutput
	var rc C.int32_t

	// pass a cgo.Handle as opaque user_data; never pass raw Go pointers to C.
	var h cgo.Handle
	if onLine != nil {
		h = cgo.NewHandle(onLine)
		defer h.Delete()
	}

	withFencStr(workDir, func(w C.fenc_str) {
		withFencStr(cmd, func(c C.fenc_str) {
			rc = C.SandboxStream_exec_cmd_stream(
				w, c, C.uint64_t(timeoutMS),
				unsafe.Pointer(uintptr(h)),
				C.fenc_go_line_cb(),
				&out,
			)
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

//export goOnLine
func goOnLine(line C.fenc_str, userData unsafe.Pointer) {
	if userData == nil {
		return
	}
	h := cgo.Handle(uintptr(userData))
	cb, ok := h.Value().(func(string))
	if !ok || cb == nil {
		return
	}
	cb(fencStrToGo(line))
}
