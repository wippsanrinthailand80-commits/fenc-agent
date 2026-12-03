package bridge

import "testing"

func TestExecCmdStreamRealTimeLines(t *testing.T) {
	var streamed []string
	out, err := ExecCmdStream(".", "printf 'one\\ntwo\\nthree\\n'", 5_000, func(line string) {
		streamed = append(streamed, line)
	})
	if err != nil {
		t.Fatalf("ExecCmdStream: %v", err)
	}
	if len(streamed) != 3 || streamed[0] != "one" || streamed[1] != "two" || streamed[2] != "three" {
		t.Fatalf("streamed=%v", streamed)
	}
	if out.ExitCode != 0 {
		t.Fatalf("exit=%d stderr=%s", out.ExitCode, out.Stderr)
	}
	if out.Stdout != "one\ntwo\nthree\n" {
		t.Fatalf("captured stdout=%q", out.Stdout)
	}
}
