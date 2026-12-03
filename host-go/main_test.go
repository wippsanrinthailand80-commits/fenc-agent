package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLI_VersionHelpUnknown(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"version"}, &out, &errOut, strings.NewReader("")); code != 0 {
		t.Fatalf("version code=%d", code)
	}
	if !strings.Contains(out.String(), "fenc 0.2.0") {
		t.Fatalf("version out=%q", out.String())
	}

	out.Reset()
	if code := run([]string{"help"}, &out, &errOut, strings.NewReader("")); code != 0 || !strings.Contains(out.String(), "fenc search") {
		t.Fatalf("help code=%d out=%q", code, out.String())
	}

	out.Reset()
	errOut.Reset()
	if code := run([]string{"bogus"}, &out, &errOut, strings.NewReader("")); code != 2 || !strings.Contains(errOut.String(), "unknown command") {
		t.Fatalf("bogus code=%d err=%q", code, errOut.String())
	}
}

func TestCLI_ExecAndSearch(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("FENC_ROOT", tmp)
	if err := os.WriteFile(filepath.Join(tmp, "a.txt"), []byte("needle here\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := run([]string{"exec", "printf cli-ok", "5000"}, &out, &errOut, strings.NewReader("")); code != 0 {
		t.Fatalf("exec code=%d err=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "cli-ok") {
		t.Fatalf("exec out=%q", out.String())
	}

	out.Reset()
	if code := run([]string{"search", "needle"}, &out, &errOut, strings.NewReader("")); code != 0 {
		t.Fatalf("search code=%d err=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "a.txt:1:") {
		t.Fatalf("search out=%q", out.String())
	}
}

func TestCLI_StreamAndInstall(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("FENC_ROOT", tmp)

	var out, errOut bytes.Buffer
	if code := run([]string{"stream", `printf 'a\nb\n'`, "5000"}, &out, &errOut, strings.NewReader("")); code != 0 {
		t.Fatalf("stream code=%d err=%q", code, errOut.String())
	}
	if !strings.HasPrefix(out.String(), "a\nb") {
		t.Fatalf("stream out=%q", out.String())
	}

	// install: copy the real running test binary (os.Executable) as `fenc`
	dir := filepath.Join(t.TempDir(), "bin")
	out.Reset()
	if code := run([]string{"install", dir}, &out, &errOut, strings.NewReader("")); code != 0 {
		t.Fatalf("install code=%d err=%q", code, errOut.String())
	}
	info, err := os.Stat(filepath.Join(dir, "fenc"))
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("installed binary missing/not executable: %v", err)
	}
}
