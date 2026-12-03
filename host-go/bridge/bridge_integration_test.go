package bridge

import (
	"testing"
)

// TestSandboxCAbiRoundTrip proves the FenC-generated C11 ABI actually links
// and a call crosses the C boundary into the Zig shared library without a
// crash. Phase-0 stub `SandboxRunner_exec_cmd` returns -1 (not implemented);
// Phase 2 will make it return 0 + real output. Either way the ABI is proven.
func TestSandboxCAbiRoundTrip(t *testing.T) {
	// empty cmd -> negative error, no crash across C ABI
	if rc := Phase0ABIProbe(); rc == 0 {
		t.Fatalf("empty command should not succeed, got rc=%d", rc)
	}
	// real command through the C ABI -> exit 0
	out, err := ExecCmd(".", "true", 5_000)
	if err != nil {
		t.Fatalf("ExecCmd(true): %v", err)
	}
	if out.ExitCode != 0 {
		t.Fatalf("ExecCmd(true) exit=%d stderr=%s", out.ExitCode, out.Stderr)
	}
}
