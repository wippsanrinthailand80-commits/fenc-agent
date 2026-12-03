package main

// Sessions: persistent conversations scoped to <root>/.fenc/sessions.
// OpenCode-equivalent commands: /new, /sessions, /resume, /export.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type Session struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Created  string    `json:"created"`
	Modified string    `json:"modified"`
	Root     string    `json:"root"`
	Messages []Message `json:"messages"`
}

type SessionStore struct{ dir string }

func NewSessionStore(root string) *SessionStore {
	return &SessionStore{dir: filepath.Join(root, ".fenc", "sessions")}
}

func (s *SessionStore) path(id string) string { return filepath.Join(s.dir, id+".json") }

func (s *SessionStore) Create(root string) *Session {
	now := time.Now().UTC().Format(time.RFC3339)
	return &Session{
		ID: "s-" + fmt.Sprint(time.Now().UnixMilli()), Title: "(new)",
		Created: now, Modified: now, Root: root, Messages: []Message{},
	}
}

func (s *SessionStore) Save(sess *Session) error {
	if sess == nil {
		return fmt.Errorf("nil session")
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	sess.Modified = time.Now().UTC().Format(time.RFC3339)
	if len(sess.Messages) > 0 {
		for _, m := range sess.Messages {
			if m.Role == "user" && m.Content != "" {
				sess.Title = m.Content
				if len(sess.Title) > 48 {
					sess.Title = sess.Title[:48] + "…"
				}
				break
			}
		}
	}
	data, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.path(sess.ID), append(data, '\n'), 0o644)
}

func (s *SessionStore) Load(id string) (*Session, error) {
	if strings.ContainsAny(id, "/\\") || strings.HasPrefix(id, ".") {
		return nil, fmt.Errorf("invalid session id")
	}
	data, err := os.ReadFile(s.path(id))
	if err != nil {
		return nil, err
	}
	var sess Session
	if err := json.Unmarshal(data, &sess); err != nil {
		return nil, err
	}
	return &sess, nil
}

func (s *SessionStore) List() []Session {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil
	}
	out := []Session{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.dir, e.Name()))
		if err != nil {
			continue
		}
		var sess Session
		if json.Unmarshal(data, &sess) == nil {
			out = append(out, sess)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Modified > out[j].Modified })
	return out
}

func (s *SessionStore) Export(sess *Session, dest string) error {
	if sess == nil {
		return fmt.Errorf("no active session")
	}
	data, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(dest, append(data, '\n'), 0o644)
}
