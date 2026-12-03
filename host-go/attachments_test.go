package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExpandAttachments(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	content := "l1\nl2\nl3\nl4\nl5\n"
	if err := os.WriteFile(filepath.Join(root, "src", "a.go"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	effective, files := expandAttachments(root, "explain @src/a.go#2-4 please")
	if len(files) != 1 || files[0] != filepath.ToSlash(filepath.Join("src", "a.go")) {
		t.Fatalf("files=%v", files)
	}
	if !strings.Contains(effective, "l2\nl3\nl4") || strings.Contains(effective, "l5") {
		t.Fatalf("effective=%q", effective)
	}
	if !strings.Contains(effective, "(attached:") {
		t.Fatalf("token not replaced: %q", effective)
	}

	// non-existent file is left untouched
	out, files := expandAttachments(root, "see @nope.go")
	if len(files) != 0 || out != "see @nope.go" {
		t.Fatalf("out=%q files=%v", out, files)
	}
	// traversal blocked
	out, files = expandAttachments(root, "see @../../etc/passwd")
	if len(files) != 0 || out != "see @../../etc/passwd" {
		t.Fatalf("traversal out=%q files=%v", out, files)
	}
}
