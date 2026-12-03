package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProbeLocalOllamaAndLMStudio(t *testing.T) {
	ollama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			t.Errorf("ollama path=%s", r.URL.Path)
		}
		fmt.Fprint(w, `{"models":[{"name":"llama3.1:latest"},{"name":"qwen2.5"}]}`)
	}))
	defer ollama.Close()

	lms := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("lm path=%s", r.URL.Path)
		}
		fmt.Fprint(w, `{"data":[{"id":"local-model"}]}`)
	}))
	defer lms.Close()

	ok, models, err := probeLocal(context.Background(), LocalServer{Name: "ollama", Kind: "ollama", BaseURL: ollama.URL})
	if err != nil || !ok || len(models) != 2 || models[0] != "llama3.1:latest" {
		t.Fatalf("ollama ok=%v models=%v err=%v", ok, models, err)
	}
	ok, models, err = probeLocal(context.Background(), LocalServer{Name: "lmstudio", Kind: "lmstudio", BaseURL: lms.URL})
	if err != nil || !ok || len(models) != 1 || models[0] != "local-model" {
		t.Fatalf("lm ok=%v models=%v err=%v", ok, models, err)
	}
}

func TestLocalConfigAndLLMFromEnv(t *testing.T) {
	root := t.TempDir()
	cfg := LocalConfig{Provider: "ollama", BaseURL: "http://127.0.0.1:9/v1", Model: "llama3.1"}
	if err := saveLocalConfig(root, cfg); err != nil {
		t.Fatal(err)
	}
	got, err := loadLocalConfig(root)
	if err != nil || got.Model != cfg.Model || got.BaseURL != cfg.BaseURL {
		t.Fatalf("got=%+v err=%v", got, err)
	}

	t.Setenv("FENC_ROOT", root)
	t.Setenv("FENC_PROVIDER", "local")
	llm, err := llmFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if llm.Provider != "local" || llm.Model != "llama3.1" || llm.APIKey != "" || !strings.Contains(llm.BaseURL, "127.0.0.1:9") {
		t.Fatalf("llm=%+v", llm)
	}
}

func TestCLIUsesLocalModel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/v1/models") {
			fmt.Fprint(w, `{"data":[{"id":"mock-local"}]}`)
		}
	}))
	defer srv.Close()

	root := t.TempDir()
	t.Setenv("FENC_ROOT", root)
	t.Setenv("FENC_LLM_BASE_URL", srv.URL)

	var out, errOut strings.Builder
	if code := run([]string{"local", "use", "mock-local"}, &out, &errOut, strings.NewReader("")); code != 0 {
		t.Fatalf("code=%d err=%s", code, errOut.String())
	}
	cfg, err := loadLocalConfig(root)
	if err != nil || cfg.Model != "mock-local" || !strings.HasSuffix(cfg.BaseURL, "/v1") {
		t.Fatalf("cfg=%+v err=%v out=%s", cfg, err, out.String())
	}
	if _, err := os.Stat(filepath.Join(root, ".fenc", "local.json")); err != nil {
		t.Fatal(err)
	}
}
