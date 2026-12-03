package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkCaptureRestore(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := captureWorkOrNil(root)
	if before == nil || before.Files["a.txt"] != "original" {
		t.Fatalf("before=%+v", before)
	}

	// simulate edits: change a.txt, create b.txt
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	count, err := restoreWork(root, before)
	if err != nil || count < 2 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "a.txt")); string(got) != "original" {
		t.Fatalf("a.txt=%q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "b.txt")); !os.IsNotExist(err) {
		t.Fatal("created file not removed")
	}
}

func TestREPLUndoRestoresFiles(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "x.txt")
	if err := os.WriteFile(file, []byte("before"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap := captureWorkOrNil(root)
	if err := os.WriteFile(file, []byte("after"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	r := &repl{out: &out, errOut: &errOut, root: root,
		lines: &scriptLines{items: []string{}}, todos: NewTodoStore(root),
		sessions: NewSessionStore(root), session: NewSessionStore(root).Create(root),
		undoStack: []turnState{{messages: []Message{}, before: snap, after: captureWorkOrNil(root)}}}
	r.handle("/undo")
	if got, _ := os.ReadFile(file); string(got) != "before" {
		t.Fatalf("file after undo=%q", got)
	}
	if !strings.Contains(out.String(), "undone") || !strings.Contains(out.String(), "file(s) restored") {
		t.Fatalf("out=%q", out.String())
	}
}

func TestWorkSkipsNoiseDirs(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{".git", "target", "build", ".fenc"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, d, "secret.txt"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	state := captureWorkOrNil(root)
	if len(state.Files) != 0 {
		t.Fatalf("captured noise: %+v", state.Files)
	}
}
