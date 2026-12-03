package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestSafeResolveConfinesToRoot(t *testing.T) {
	root := t.TempDir()
	good, err := safeResolve(root, "sub/file.txt")
	if err != nil || !strings.HasPrefix(good, root) {
		t.Fatalf("good=%q err=%v", good, err)
	}
	for _, bad := range []string{"../secret", "/etc/passwd", "a/../../b", ""} {
		if _, err := safeResolve(root, bad); err == nil {
			t.Fatalf("path %q escaped root", bad)
		}
	}
}

func TestLocalReadWriteList(t *testing.T) {
	root := t.TempDir()
	if out := dispatchLocalTool(root, "write_file", `{"path":"sub/a.txt","content":"hello"}`); !strings.Contains(out, "wrote 5 bytes") {
		t.Fatalf("write=%q", out)
	}
	if out := dispatchLocalTool(root, "read_file", `{"path":"sub/a.txt"}`); out != "hello" {
		t.Fatalf("read=%q", out)
	}
	if out := dispatchLocalTool(root, "list_files", `{"path":".","filter":"a.txt"}`); !strings.Contains(out, "a.txt") {
		t.Fatalf("list=%q", out)
	}
	if out := dispatchLocalTool(root, "read_file", `{"path":"../../etc/passwd"}`); !strings.Contains(out, "escapes") {
		t.Fatalf("traversal=%q", out)
	}
}

func TestLocalWebFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("fetched-ok"))
	}))
	defer srv.Close()
	out := dispatchLocalTool(t.TempDir(), "web_fetch", `{"url":"`+srv.URL+`"}`)
	if !strings.Contains(out, "fetched-ok") || !strings.Contains(out, "HTTP 200") {
		t.Fatalf("fetch=%q", out)
	}
	if out := dispatchLocalTool(t.TempDir(), "web_fetch", `{"url":"file:///etc/passwd"}`); !strings.Contains(out, "only http") {
		t.Fatalf("scheme=%q", out)
	}
}

func TestWriteFileIsRisky(t *testing.T) {
	if !isRisky("write_file") || !isRisky("apply_patch") || !isRisky("exec_cmd") || isRisky("read_file") {
		t.Fatal("confirmation policy wrong")
	}
	_ = filepath.Separator
}
