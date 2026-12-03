package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSessionStoreCreateSaveListLoadExport(t *testing.T) {
	tmp := t.TempDir()
	store := NewSessionStore(tmp)
	s := store.Create(tmp)
	s.Messages = []Message{
		{Role: "user", Content: "fix the bug"},
		{Role: "assistant", Content: "fixed"},
	}
	if err := store.Save(s); err != nil {
		t.Fatal(err)
	}
	if s.Title != "fix the bug" {
		t.Fatalf("title=%q", s.Title)
	}

	list := store.List()
	if len(list) != 1 || list[0].ID != s.ID {
		t.Fatalf("list=%+v", list)
	}
	loaded, err := store.Load(s.ID)
	if err != nil || len(loaded.Messages) != 2 || loaded.Messages[1].Content != "fixed" {
		t.Fatalf("loaded=%+v err=%v", loaded, err)
	}
	if _, err := store.Load("../bad"); err == nil {
		t.Fatal("path traversal accepted")
	}

	dest := filepath.Join(tmp, "exported.json")
	if err := store.Export(loaded, dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatal(err)
	}
}
