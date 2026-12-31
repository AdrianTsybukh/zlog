package ai

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	defaultLang            = "en"
	defaultTimeoutSec      = 30
	defaultContextBefore   = 15
	defaultContextAfter    = 3
	defaultMaxPayloadBytes = 8192
	defaultMaxLineChars    = 1200

	defaultCustomModel = "llama3.2"
	defaultOllamaURL   = "http://127.0.0.1:11434/v1"
	defaultOllamaModel = "qwen2.5-coder:7b"
)

// Config is the top-level JSON configuration structure stored at ~/.config/zlog/config.json.
type Config struct {
	AI AIConfig `json:"ai"`
}

// AIConfig configures the OpenAI-compatible log explanation engine.
type AIConfig struct {
	Lang            string           `json:"lang"`
	TimeoutSec      int              `json:"timeout_sec"`
	ContextBefore   int              `json:"context_before"`
	ContextAfter    int              `json:"context_after"`
	MaxPayloadBytes int              `json:"max_payload_bytes"`
	MaxLineChars    int              `json:"max_line_chars"`
	Providers       []ProviderConfig `json:"providers"`
}

// ProviderConfig describes a single OpenAI-compatible chat completions endpoint.
type ProviderConfig struct {
	Name      string `json:"name"`
	BaseURL   string `json:"base_url"`
	APIKeyEnv string `json:"api_key_env,omitempty"`
	APIKey    string `json:"api_key,omitempty"`
	Model     string `json:"model"`
	// Local is always derived/validated via IsLocalURL(BaseURL) so external hosts
	// can never be mislabeled as local in user config files.
	Local bool `json:"local"`
}

// EffectiveAPIKey resolves the provider's API key from APIKeyEnv first, falling
// back to the inline APIKey field when the environment variable is unset.
func (p ProviderConfig) EffectiveAPIKey() string {
	if p.APIKeyEnv != "" {
		if val := strings.TrimSpace(os.Getenv(p.APIKeyEnv)); val != "" {
			return val
		}
	}
	return strings.TrimSpace(p.APIKey)
}

// IsLocalURL reports whether rawURL targets localhost or a loopback IP address.
// Any parse error, non-HTTP(S) scheme, or non-loopback host returns false so
// external endpoints are never misclassified as local.
func IsLocalURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	host := u.Hostname()
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return addr.Unmap().IsLoopback()
}

// DefaultConfig returns a Config populated with default limits and auto-detected
// providers from environment variables (or ollama-local as fallback).
func DefaultConfig() Config {
	cfg := Config{
		AI: AIConfig{
			Lang:            defaultLang,
			TimeoutSec:      defaultTimeoutSec,
			ContextBefore:   defaultContextBefore,
			ContextAfter:    defaultContextAfter,
			MaxPayloadBytes: defaultMaxPayloadBytes,
			MaxLineChars:    defaultMaxLineChars,
			Providers:       envProviders(),
		},
	}
	normalizeConfig(&cfg)
	return cfg
}

// LoadConfig loads AI configuration with the following precedence:
//  1. explicitPath (must exist and parse cleanly when non-empty)
//  2. default user config file (<UserConfigDir>/zlog/config.json) if present
//  3. environment-derived providers (ZLOG_AI_URL, free-tier API keys, or ollama-local)
func LoadConfig(explicitPath string) (Config, error) {
	if explicitPath != "" {
		cfg, err := readConfigFile(explicitPath)
		if err != nil {
			return Config{}, err
		}
		normalizeConfig(&cfg)
		return cfg, nil
	}

	if path, err := defaultConfigPath(); err == nil {
		cfg, err := readConfigFile(path)
		if err == nil {
			normalizeConfig(&cfg)
			return cfg, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return Config{}, err
		}
	}

	return DefaultConfig(), nil
}

func defaultConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "zlog", "config.json"), nil
}

func readConfigFile(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read AI config %q: %w", path, err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse AI config %q: %w", path, err)
	}
	return cfg, nil
}

func envProviders() []ProviderConfig {
	if customURL := strings.TrimSpace(os.Getenv("ZLOG_AI_URL")); customURL != "" {
		model := strings.TrimSpace(os.Getenv("ZLOG_AI_MODEL"))
		if model == "" {
			model = defaultCustomModel
		}
		return []ProviderConfig{
			{
				Name:      "custom",
				BaseURL:   customURL,
				APIKeyEnv: "ZLOG_AI_KEY",
				Model:     model,
				Local:     IsLocalURL(customURL),
			},
		}
	}

	var providers []ProviderConfig
	if strings.TrimSpace(os.Getenv("GROQ_API_KEY")) != "" {
		providers = append(providers, ProviderConfig{
			Name:      "groq-free",
			BaseURL:   "https://api.groq.com/openai/v1",
			APIKeyEnv: "GROQ_API_KEY",
			Model:     "llama-3.3-70b-versatile",
			Local:     false,
		})
	}
	if strings.TrimSpace(os.Getenv("GEMINI_API_KEY")) != "" {
		providers = append(providers, ProviderConfig{
			Name:      "gemini-free",
			BaseURL:   "https://generativelanguage.googleapis.com/v1beta/openai",
			APIKeyEnv: "GEMINI_API_KEY",
			Model:     "gemini-3.5-flash-lite",
			Local:     false,
		})
	}
	if strings.TrimSpace(os.Getenv("OPENROUTER_API_KEY")) != "" {
		providers = append(providers, ProviderConfig{
			Name:      "openrouter-free",
			BaseURL:   "https://openrouter.ai/api/v1",
			APIKeyEnv: "OPENROUTER_API_KEY",
			Model:     "meta-llama/llama-3.3-70b-instruct:free",
			Local:     false,
		})
	}

	if len(providers) > 0 {
		return providers
	}

	return []ProviderConfig{
		{
			Name:    "ollama-local",
			BaseURL: defaultOllamaURL,
			Model:   defaultOllamaModel,
			Local:   true,
		},
	}
}

func normalizeConfig(cfg *Config) {
	if strings.TrimSpace(cfg.AI.Lang) == "" {
		cfg.AI.Lang = defaultLang
	}
	if cfg.AI.TimeoutSec <= 0 {
		cfg.AI.TimeoutSec = defaultTimeoutSec
	}
	if cfg.AI.ContextBefore <= 0 {
		cfg.AI.ContextBefore = defaultContextBefore
	}
	if cfg.AI.ContextAfter <= 0 {
		cfg.AI.ContextAfter = defaultContextAfter
	}
	if cfg.AI.MaxPayloadBytes <= 0 {
		cfg.AI.MaxPayloadBytes = defaultMaxPayloadBytes
	}
	if cfg.AI.MaxLineChars <= 0 {
		cfg.AI.MaxLineChars = defaultMaxLineChars
	}
	if len(cfg.AI.Providers) == 0 {
		cfg.AI.Providers = envProviders()
	}
	for i := range cfg.AI.Providers {
		// Always derive Local from BaseURL to enforce the trust boundary even if
		// a hand-edited config mistakenly sets "local": true on a cloud endpoint.
		cfg.AI.Providers[i].Local = IsLocalURL(cfg.AI.Providers[i].BaseURL)
		if strings.TrimSpace(cfg.AI.Providers[i].Name) == "" {
			cfg.AI.Providers[i].Name = fmt.Sprintf("provider-%d", i+1)
		}
	}
}
