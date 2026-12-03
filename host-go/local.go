package main

// Local AI: live discovery + selection of Ollama, LM Studio, or any custom
// OpenAI-compatible local endpoint. No API key is required or stored.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type LocalServer struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"` // ollama | lmstudio | openai
	BaseURL string `json:"base_url"`
}

type LocalConfig struct {
	Provider string `json:"provider"`
	BaseURL  string `json:"base_url"`
	Model    string `json:"model"`
}

func localConfigPath(root string) string { return filepath.Join(root, ".fenc", "local.json") }

func loadLocalConfig(root string) (*LocalConfig, error) {
	data, err := os.ReadFile(localConfigPath(root))
	if err != nil {
		return nil, err
	}
	var cfg LocalConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	if cfg.BaseURL == "" || cfg.Model == "" {
		return nil, fmt.Errorf("incomplete local config")
	}
	return &cfg, nil
}

func saveLocalConfig(root string, cfg LocalConfig) error {
	if err := os.MkdirAll(filepath.Dir(localConfigPath(root)), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(localConfigPath(root), append(data, '\n'), 0o644)
}

func localServers(root string) []LocalServer {
	servers := []LocalServer{
		{Name: "ollama", Kind: "ollama", BaseURL: "http://localhost:11434"},
		{Name: "lmstudio", Kind: "lmstudio", BaseURL: "http://localhost:1234"},
	}
	if cfg, err := loadLocalConfig(root); err == nil && cfg.BaseURL != "" {
		servers = append(servers, LocalServer{Name: cfg.Provider, Kind: "openai", BaseURL: cfg.BaseURL})
	}
	if v := baseOverride(); v != "" {
		servers = append(servers, LocalServer{Name: "custom", Kind: "openai", BaseURL: v})
	}
	return servers
}

// probeLocal returns reachable + model names for a local server.
func probeLocal(ctx context.Context, s LocalServer) (bool, []string, error) {
	c := &http.Client{Timeout: 3 * time.Second}
	var url string
	switch s.Kind {
	case "ollama":
		url = strings.TrimRight(s.BaseURL, "/") + "/api/tags"
	case "lmstudio", "openai":
		url = strings.TrimRight(s.BaseURL, "/") + "/v1/models"
	default:
		return false, nil, fmt.Errorf("unknown local server kind %q", s.Kind)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false, nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return false, nil, nil // offline is not an error here
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return false, nil, err
	}
	var result struct {
		Models []struct {
			Name    string `json:"name"`
			ID      string `json:"id"`
			Details struct {
				ParameterSize string `json:"parameter_size"`
			} `json:"details"`
		} `json:"models"` // Ollama
		Data []struct {
			ID string `json:"id"`
		} `json:"data"` // OpenAI-compatible / LM Studio
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return false, nil, err
	}
	models := []string{}
	seen := map[string]bool{}
	for _, m := range result.Models {
		name := m.Name
		if name == "" {
			name = m.ID
		}
		if name != "" && !seen[name] {
			seen[name] = true
			models = append(models, name)
		}
	}
	for _, m := range result.Data {
		if m.ID != "" && !seen[m.ID] {
			seen[m.ID] = true
			models = append(models, m.ID)
		}
	}
	return true, models, nil
}

func localStatus(ctx context.Context, root string) string {
	var b strings.Builder
	for _, s := range localServers(root) {
		ok, models, err := probeLocal(ctx, s)
		switch {
		case err != nil:
			fmt.Fprintf(&b, "  %s  %s%s%s  %v\n", s.Name, red, "error", reset, err)
		case !ok:
			fmt.Fprintf(&b, "  %s  %soffline%s  %s\n", s.Name, dim, reset, s.BaseURL)
		default:
			fmt.Fprintf(&b, "  %s  %sonline%s   %s  %s\n", s.Name, green, reset, s.BaseURL, strings.Join(models, ", "))
		}
	}
	if b.Len() == 0 {
		return "  " + dim + "(no local servers)" + reset + "\n"
	}
	return b.String()
}
