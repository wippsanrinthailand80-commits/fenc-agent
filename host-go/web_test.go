package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebStaticAndStatusAPI(t *testing.T) {
	root := t.TempDir()
	srv := httptest.NewServer(NewWebServer(root).Handler())
	defer srv.Close()

	res, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body := make([]byte, 4096)
	n, _ := res.Body.Read(body)
	if !strings.Contains(string(body[:n]), "fenc") {
		t.Fatalf("index missing brand: %q", string(body[:n]))
	}

	res2, err := http.Get(srv.URL + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	defer res2.Body.Close()
	var status map[string]any
	if json.NewDecoder(res2.Body).Decode(&status) != nil {
		t.Fatal("bad status json")
	}
	if status["version"] != version || status["tools"].(float64) < 9 || len(status["skills"].([]any)) < 4 {
		t.Fatalf("status=%+v", status)
	}
}

func TestWebSessionsAndModelsAPI(t *testing.T) {
	root := t.TempDir()
	srv := httptest.NewServer(NewWebServer(root).Handler())
	defer srv.Close()

	res, _ := http.Get(srv.URL + "/api/sessions")
	defer res.Body.Close()
	var list []any
	if json.NewDecoder(res.Body).Decode(&list) != nil || len(list) != 0 {
		t.Fatalf("sessions=%v", list)
	}

	res2, _ := http.Get(srv.URL + "/api/models?provider=openai")
	defer res2.Body.Close()
	var data struct {
		Models []string `json:"models"`
	}
	if json.NewDecoder(res2.Body).Decode(&data) != nil || len(data.Models) == 0 {
		t.Fatalf("models=%+v", data)
	}
}

func TestWebChatSSE(t *testing.T) {
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"web \"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer llmSrv.Close()

	root := t.TempDir()
	srv := NewWebServer(root)
	srv.llm = &LLMClient{Provider: "openai", Protocol: "openai", BaseURL: llmSrv.URL, APIKey: "x", Model: "m", HTTPClient: llmSrv.Client()}
	httpSrv := httptest.NewServer(srv.Handler())
	defer httpSrv.Close()

	body := `{"prompt":"hello","allow_risky":false}`
	res, err := http.Post(httpSrv.URL+"/api/chat", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("ctype=%s", res.Header.Get("Content-Type"))
	}

	sc := bufio.NewScanner(res.Body)
	var types []string
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev) == nil {
			types = append(types, fmt.Sprint(ev["type"]))
		}
	}
	joined := strings.Join(types, ",")
	if !strings.Contains(joined, "token") || !strings.Contains(joined, "done") {
		t.Fatalf("events=%s", joined)
	}
}
