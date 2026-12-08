// Package config loads minisca configuration from config.json with
// per-field environment variable overrides (MINISCA_*).
package config

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strconv"
	"strings"
)

// DefaultLLMTimeoutSeconds is 0 (no per-request timeout limit by default).
const DefaultLLMTimeoutSeconds = 0

// LLMConfig holds settings for the LLM API client.
type LLMConfig struct {
	BaseURL     string            `json:"base_url"`
	APIKey      string            `json:"api_key"`
	Model       string            `json:"model"`
	Timeout     int               `json:"timeout_seconds"`
	ModelRoutes map[string]string `json:"model_routes,omitempty"`
}

// ModelForPurpose returns the role-specific model override when configured,
// falling back to the default Model.
func (c LLMConfig) ModelForPurpose(purpose string) string {
	key := strings.ToLower(strings.TrimSpace(purpose))
	if key != "" && len(c.ModelRoutes) > 0 {
		if routed := strings.TrimSpace(c.ModelRoutes[key]); routed != "" {
			return routed
		}
	}
	return strings.TrimSpace(c.Model)
}

// DatabaseConfig holds Postgres connection settings.
type DatabaseConfig struct {
	DSN string `json:"dsn"`
}

type RedisConfig struct {
	Addr string `json:"addr"`
}

type Config struct {
	LLM      LLMConfig      `json:"llm"`
	Database DatabaseConfig `json:"database"`
	Redis    RedisConfig    `json:"redis"`
}

// Path returns the config file path: env MINISCA_CONFIG (explicit override),
// else ./config.json in the current working directory.
func Path() string {
	if v := env("MINISCA_CONFIG"); v != "" {
		return v
	}
	return "config.json"
}

// Load reads and parses the config file. A missing file is NOT an error — it
// yields a zero Config so pure env-var mode (MINISCA_*) works without a file.
// An existing-but-unreadable or malformed file IS an error: that's a real
// typo, fail loud. Missing required fields are caught by ResolveLLM, not here.
func Load() (Config, error) {
	p := Path()
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read config %s: %w", p, err)
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", p, err)
	}
	return c, nil
}

// ResolveLLM applies per-field env overrides on top of the file config,
// defaults the timeout, and validates required fields. Env wins per field,
// not all-or-nothing: a single MINISCA_MODEL only overrides the model.
//
// Env vars: MINISCA_BASE_URL, MINISCA_API_KEY, MINISCA_MODEL,
// MINISCA_TIMEOUT_SECONDS.
func (c Config) ResolveLLM() (LLMConfig, error) {
	llm := c.LLM
	if v := env("MINISCA_BASE_URL"); v != "" {
		llm.BaseURL = v
	}
	if v := env("MINISCA_API_KEY"); v != "" {
		llm.APIKey = v
	}
	if v := env("MINISCA_MODEL"); v != "" {
		llm.Model = v
	}
	if v := env("MINISCA_TIMEOUT_SECONDS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return LLMConfig{}, fmt.Errorf("MINISCA_TIMEOUT_SECONDS must be a non-negative integer, got %q", v)
		}
		llm.Timeout = n
	}
	if llm.Timeout < 0 {
		llm.Timeout = DefaultLLMTimeoutSeconds
	}
	routes := make(map[string]string, len(llm.ModelRoutes))
	for k, v := range llm.ModelRoutes {
		nk := strings.ToLower(strings.TrimSpace(k))
		nv := strings.TrimSpace(v)
		if nk != "" && nv != "" {
			routes[nk] = nv
		}
	}
	for purpose, envName := range map[string]string{
		"plan":        "MINISCA_MODEL_PLAN",
		"investigate": "MINISCA_MODEL_INVESTIGATE",
		"verify":      "MINISCA_MODEL_VERIFY",
		"arbitrate":   "MINISCA_MODEL_ARBITRATE",
	} {
		if v := env(envName); v != "" {
			routes[purpose] = v
		}
	}
	if len(routes) > 0 {
		llm.ModelRoutes = routes
	} else {
		llm.ModelRoutes = nil
	}

	type field struct{ name, envName, val string }
	var missing []string
	for _, f := range []field{
		{"base_url", "MINISCA_BASE_URL", llm.BaseURL},
		{"api_key", "MINISCA_API_KEY", llm.APIKey},
		{"model", "MINISCA_MODEL", llm.Model},
	} {
		if f.val == "" {
			missing = append(missing, f.name+" (or "+f.envName+")")
		}
	}
	if len(missing) > 0 {
		return LLMConfig{}, fmt.Errorf("llm config incomplete: missing %s", strings.Join(missing, ", "))
	}
	return llm, nil
}

// ResolveDSN returns the Postgres DSN. Precedence: env MINISCA_PG_DSN, then
// the config file's database.dsn, then "" (pgx/libpq env defaults apply).
func (c Config) ResolveDSN() string {
	if v := env("MINISCA_PG_DSN"); v != "" {
		return v
	}
	return c.Database.DSN
}

func (c Config) ResolveRedisAddr() (string, error) {
	addr := cmp.Or(env("MINISCA_REDIS_ADDR"), strings.TrimSpace(c.Redis.Addr))
	host, port, err := net.SplitHostPort(addr)
	n, portErr := strconv.Atoi(port)
	if err != nil || host == "" || portErr != nil || n < 1 || n > 65535 {
		return "", errors.New("redis.addr or MINISCA_REDIS_ADDR must specify host:port")
	}
	return addr, nil
}

// env returns a trimmed env var; empty string means "not set".
func env(key string) string {
	return strings.TrimSpace(os.Getenv(key))
}
