package main

// Provider registry: named presets with base URL, key env var, wire protocol,
// and model catalog. `FENC_PROVIDER` selects one; `FENC_LLM_BASE_URL` /
// `FENC_LLM_API_KEY` / `FENC_MODEL` override preset values.

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

type ProviderPreset struct {
	Name         string
	DisplayName  string
	BaseURL      string
	EnvKey       string // env var holding API key (empty = no key needed)
	Protocol     string // openai | anthropic | gemini
	DefaultModel string
	Models       []string
	NoKey        bool // local servers (Ollama / LM Studio) need no key
}

func providerRegistry() []ProviderPreset {
	return []ProviderPreset{
		{"openai", "OpenAI", "https://api.openai.com/v1", "OPENAI_API_KEY", "openai", "gpt-4o-mini",
			[]string{"gpt-4o", "gpt-4o-mini", "o3-mini", "o4-mini"}, false},
		{"anthropic", "Anthropic", "https://api.anthropic.com/v1", "ANTHROPIC_API_KEY", "anthropic", "claude-sonnet-4-5",
			[]string{"claude-sonnet-4-5", "claude-opus-4-1", "claude-3-7-sonnet-latest"}, false},
		{"gemini", "Google Gemini", "https://generativelanguage.googleapis.com/v1beta", "GEMINI_API_KEY", "gemini", "gemini-2.5-flash",
			[]string{"gemini-2.5-flash", "gemini-2.5-pro", "gemini-2.0-flash"}, false},
		{"openrouter", "OpenRouter", "https://openrouter.ai/api/v1", "OPENROUTER_API_KEY", "openai", "openai/gpt-4o-mini",
			[]string{"openai/gpt-4o", "anthropic/claude-sonnet-4.5", "google/gemini-2.5-flash"}, false},
		{"groq", "Groq", "https://api.groq.com/openai/v1", "GROQ_API_KEY", "openai", "llama-3.3-70b-versatile",
			[]string{"llama-3.3-70b-versatile", "openai/gpt-oss-120b"}, false},
		{"deepseek", "DeepSeek", "https://api.deepseek.com/v1", "DEEPSEEK_API_KEY", "openai", "deepseek-chat",
			[]string{"deepseek-chat", "deepseek-reasoner"}, false},
		{"mistral", "Mistral", "https://api.mistral.ai/v1", "MISTRAL_API_KEY", "openai", "mistral-small-latest",
			[]string{"mistral-small-latest", "mistral-large-latest"}, false},
		{"together", "Together AI", "https://api.together.xyz/v1", "TOGETHER_API_KEY", "openai", "meta-llama/Llama-3.3-70B-Instruct-Turbo",
			[]string{"meta-llama/Llama-3.3-70B-Instruct-Turbo"}, false},
		{"ollama", "Ollama (local)", "http://localhost:11434/v1", "", "openai", "llama3.1",
			[]string{"llama3.1", "qwen2.5-coder", "deepseek-r1"}, true},
		{"lmstudio", "LM Studio (local)", "http://localhost:1234/v1", "", "openai", "local-model",
			[]string{"local-model"}, true},
		{"local", "Local AI (selected)", "", "", "openai", "", []string{}, true},
	}
}

func findProvider(name string) (ProviderPreset, bool) {
	if name == "" {
		return ProviderPreset{}, false
	}
	want := strings.ToLower(strings.TrimSpace(name))
	for _, p := range providerRegistry() {
		if p.Name == want {
			return p, true
		}
	}
	return ProviderPreset{}, false
}

// detectProvider chooses a provider from FENC_PROVIDER, else the first
// provider whose API-key env var is set, else openai (so local overrides work).
func detectProvider() ProviderPreset {
	if p, ok := findProvider(os.Getenv("FENC_PROVIDER")); ok {
		return p
	}
	for _, p := range providerRegistry() {
		if p.EnvKey != "" && os.Getenv(p.EnvKey) != "" {
			return p
		}
	}
	if cfg, err := loadLocalConfig(envOr("FENC_ROOT", ".")); err == nil && cfg.BaseURL != "" {
		if p, ok := findProvider("local"); ok {
			return p
		}
	}
	if baseOverride() != "" || os.Getenv("OPENAI_BASE_URL") != "" {
		return providerRegistry()[0] // openai protocol with a custom base URL
	}
	return providerRegistry()[0]
}

// keyOverride / baseOverride accept both the long names and short aliases.
// FENC_LLM_API_KEY / FENC_APIKEY and FENC_LLM_BASE_URL / FENC_BASEURL are
// provider-agnostic overrides; provider-specific env vars are the fallback.
func keyOverride() string {
	if v := os.Getenv("FENC_LLM_API_KEY"); v != "" {
		return v
	}
	return os.Getenv("FENC_APIKEY")
}

func baseOverride() string {
	if v := os.Getenv("FENC_LLM_BASE_URL"); v != "" {
		return v
	}
	return os.Getenv("FENC_BASEURL")
}

// llmFromEnv builds an LLMClient from env vars. Transient keys only.
func llmFromEnv() (*LLMClient, error) {
	p := detectProvider()
	base := baseOverride()
	if base == "" && p.Protocol != "gemini" {
		base = os.Getenv("OPENAI_BASE_URL")
	}
	if base == "" {
		base = p.BaseURL
	}
	key := keyOverride()
	if key == "" && p.EnvKey != "" {
		key = os.Getenv(p.EnvKey)
	}
	if key == "" && p.EnvKey == "GEMINI_API_KEY" {
		key = os.Getenv("GOOGLE_API_KEY")
	}
	if key == "" && !p.NoKey {
		return nil, fmt.Errorf("provider %s needs an API key: set %s (or FENC_APIKEY / FENC_LLM_API_KEY)", p.Name, p.EnvKey)
	}
	model := os.Getenv("FENC_MODEL")
	if model == "" {
		model = p.DefaultModel
	}
	// `local` is configured from .fenc/local.json (written by `fenc local use`).
	if p.Name == "local" {
		cfg, err := loadLocalConfig(envOr("FENC_ROOT", "."))
		if err != nil || cfg.BaseURL == "" || cfg.Model == "" {
			return nil, fmt.Errorf("no local model selected — run: fenc local use <model>")
		}
		base, model = cfg.BaseURL, cfg.Model
	}
	return &LLMClient{
		Provider: p.Name,
		Protocol: p.Protocol,
		BaseURL:  base,
		APIKey:   key,
		Model:    model,
	}, nil
}

func providerNames() []string {
	ps := providerRegistry()
	names := make([]string, 0, len(ps))
	for _, p := range ps {
		names = append(names, p.Name)
	}
	sort.Strings(names)
	return names
}
