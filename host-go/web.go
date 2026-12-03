package main

// Web UI for the FenC coding agent. Serves a zero-dependency single-page app
// plus a small JSON/SSE API built on the same Agent, sessions, tools, skills,
// and local-AI support as the terminal shell.

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

//go:embed web/*
var webFS embed.FS

type WebServer struct {
	root   string
	llm    *LLMClient
	skills []Skill
	todos  *TodoStore
	sess   *SessionStore
}

func NewWebServer(root string) *WebServer {
	llm, _ := llmFromEnv()
	return &WebServer{
		root:   root,
		llm:    llm,
		skills: loadSkills(root),
		todos:  NewTodoStore(root),
		sess:   NewSessionStore(root),
	}
}

func (s *WebServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.asset)
	mux.HandleFunc("/api/status", s.status)
	mux.HandleFunc("/api/sessions", s.sessions)
	mux.HandleFunc("/api/session", s.sessionGet)
	mux.HandleFunc("/api/models", s.models)
	mux.HandleFunc("/api/model", s.setModel)
	mux.HandleFunc("/api/chat", s.chat)
	return mux
}

func ServeWeb(port int, root string) error {
	s := NewWebServer(root)
	addr := "127.0.0.1:" + strconv.Itoa(port)
	fmt.Printf("FenC web UI  →  http://%s\n", addr)
	srv := &http.Server{Addr: addr, Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	return srv.ListenAndServe()
}

func (s *WebServer) asset(w http.ResponseWriter, r *http.Request) {
	name := "web/index.html"
	switch r.URL.Path {
	case "/app.js":
		name = "web/app.js"
	case "/style.css":
		name = "web/style.css"
	}
	data, err := webFS.ReadFile(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ctype := "text/html; charset=utf-8"
	if strings.HasSuffix(name, ".js") {
		ctype = "application/javascript; charset=utf-8"
	} else if strings.HasSuffix(name, ".css") {
		ctype = "text/css; charset=utf-8"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(data)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *WebServer) status(w http.ResponseWriter, r *http.Request) {
	provider, model := "none", ""
	if s.llm != nil {
		provider, model = s.llm.Provider, s.llm.Model
	}
	if cfg, err := loadLocalConfig(s.root); err == nil {
		provider = "local (" + cfg.Provider + ")"
	}
	names := make([]string, 0, len(s.skills))
	for _, sk := range s.skills {
		names = append(names, sk.Name)
	}
	toolNames := []string{}
	for _, t := range fencTools() {
		toolNames = append(toolNames, t.Function.Name)
	}
	for _, t := range startingTools() {
		toolNames = append(toolNames, t.Function.Name)
	}
	toolNames = append(toolNames, "update_todos")
	if len(s.skills) > 0 {
		toolNames = append(toolNames, "load_skill")
	}
	writeJSON(w, map[string]any{
		"version": version, "provider": provider, "model": model,
		"tools": len(toolNames), "tool_names": toolNames,
		"skills": names, "todos": len(s.todos.List()),
		"sessions": len(s.sess.List()), "root": s.root,
	})
}

func (s *WebServer) sessions(w http.ResponseWriter, r *http.Request) {
	type item struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		Modified string `json:"modified"`
		Messages int    `json:"messages"`
	}
	out := []item{}
	for _, sess := range s.sess.List() {
		out = append(out, item{sess.ID, sess.Title, sess.Modified, len(sess.Messages)})
	}
	writeJSON(w, out)
}

func (s *WebServer) sessionGet(w http.ResponseWriter, r *http.Request) {
	sess, err := s.sess.Load(r.URL.Query().Get("id"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	writeJSON(w, sess)
}

func (s *WebServer) models(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("provider")
	if name == "" && s.llm != nil {
		name = s.llm.Provider
	}
	for _, srv := range localServers(s.root) {
		if srv.Name != name {
			continue
		}
		_, models, err := probeLocal(r.Context(), srv)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(w, map[string]any{"provider": name, "models": models, "local": true})
		return
	}
	p, ok := findProvider(name)
	if !ok {
		http.Error(w, "unknown provider", http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"provider": name, "models": p.Models, "local": false})
}

// setModel switches the server-side LLM provider/model for subsequent chats.
func (s *WebServer) setModel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req) != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	p, ok := findProvider(req.Provider)
	if !ok {
		http.Error(w, "unknown provider", http.StatusBadRequest)
		return
	}
	key := keyOverride()
	if key == "" && p.EnvKey != "" {
		key = os.Getenv(p.EnvKey)
	}
	if key == "" && p.EnvKey == "GEMINI_API_KEY" {
		key = os.Getenv("GOOGLE_API_KEY")
	}
	base, model := p.BaseURL, req.Model
	if p.Name == "local" {
		cfg, err := loadLocalConfig(s.root)
		if err != nil {
			http.Error(w, "no local model selected", http.StatusBadRequest)
			return
		}
		base, model = cfg.BaseURL, req.Model
		if model == "" || model == cfg.Model {
			model = cfg.Model
		}
	}
	if baseOverride() != "" {
		base = baseOverride()
	}
	if key == "" && !p.NoKey {
		http.Error(w, "no API key for "+p.Name, http.StatusBadRequest)
		return
	}
	if model == "" {
		model = p.DefaultModel
	}
	s.llm = &LLMClient{Provider: p.Name, Protocol: p.Protocol, BaseURL: base, APIKey: key, Model: model}
	s.status(w, r)
}

// chat streams SSE events: token, step, error, done.
func (s *WebServer) chat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Prompt     string `json:"prompt"`
		SessionID  string `json:"session_id"`
		AllowRisky bool   `json:"allow_risky"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil || strings.TrimSpace(req.Prompt) == "" {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if s.llm == nil || s.llm.BaseURL == "" {
		http.Error(w, "LLM not configured — set FENC_PROVIDER / API key, or fenc local use <model>", http.StatusServiceUnavailable)
		return
	}

	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	send := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
		fl.Flush()
	}

	sess, err := func() (*Session, error) {
		if req.SessionID != "" {
			return s.sess.Load(req.SessionID)
		}
		return s.sess.Create(s.root), nil
	}()
	if err != nil {
		send(map[string]any{"type": "error", "message": err.Error()})
		return
	}

	// clone per request so concurrent chats do not share OnDelta state
	llm := *s.llm
	llm.OnDelta = func(tok string) { send(map[string]any{"type": "token", "text": tok}) }
	ag := &Agent{
		LLM:        &llm,
		Root:       s.root,
		WorkDir:    s.root,
		MaxIter:    12,
		LocalTools: true,
		Skills:     s.skills,
		Todos:      s.todos,
		History:    sess.Messages,
		Confirm: func(tool, args string) bool {
			if req.AllowRisky {
				return true
			}
			send(map[string]any{"type": "step", "tool": tool, "blocked": true,
				"detail": "risky tool blocked — enable 'Allow risky tools' in the header"})
			return false
		},
		OnStep: func(step string) { send(map[string]any{"type": "step", "detail": step}) },
	}

	answer, err := ag.Run(r.Context(), req.Prompt)
	if err != nil {
		send(map[string]any{"type": "error", "message": err.Error()})
		return
	}
	sess.Messages = append(sess.Messages,
		Message{Role: "user", Content: req.Prompt},
		Message{Role: "assistant", Content: answer})
	if err := s.sess.Save(sess); err != nil {
		send(map[string]any{"type": "error", "message": "session not saved: " + err.Error()})
		return
	}
	send(map[string]any{"type": "done", "answer": answer, "session_id": sess.ID})
}
