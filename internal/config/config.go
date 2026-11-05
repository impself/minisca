// Package config loads minisca configuration from config.json with
// per-field environment variable overrides (MINISCA_*).
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// DefaultLLMTimeoutSeconds is applied when no positive timeout is configured.
const DefaultLLMTimeoutSeconds = 60

// LLMConfig holds settings for the LLM API client.
type LLMConfig struct {
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key"`
	Model   string `json:"model"`
	Timeout int    `json:"timeout_seconds"`
}

// DatabaseConfig holds Postgres connection settings.
type DatabaseConfig struct {
	DSN string `json:"dsn"`
}

type Config struct {
	LLM      LLMConfig      `json:"llm"`
	Database DatabaseConfig `json:"database"`
}

func BaseDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	dir := filepath.Dir(exe)
	if isGoRunDir(dir) {
		return "." // throwaway `go run` binary → use CWD
	}
	return dir
}

// isGoRunDir reports whether dir is where `go run` parked its executable: under
// the system temp dir (cache miss), or anywhere inside a Go build cache
// (…/go-build/…, the cache-hit case — NOT under os.TempDir(), which is why the
// old temp-only check failed intermittently). In both cases the binary is
// throwaway, so config/data must resolve against the CWD.
func isGoRunDir(dir string) bool {
	if tmp := os.TempDir(); tmp != "" {
		if rel, err := filepath.Rel(tmp, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	for _, seg := range strings.Split(filepath.ToSlash(dir), "/") {
		if seg == "go-build" {
			return true
		}
	}
	return false
}

// Path returns the config file path. Resolution order:
//  1. env MINISCA_CONFIG (explicit override)
//  2. ./config.json in the current working directory (running from the project
//     dir — robust no matter where `go run` placed the temp/cached binary)
//  3. config.json next to the executable (a distributed binary keeps it beside)
//
// The first existing file wins. If none exist, the CWD path is returned so the
// "not found" message points at the project dir the user most likely expected.
func Path() string {
	if v := strings.TrimSpace(os.Getenv("MINISCA_CONFIG")); v != "" {
		return v
	}
	var candidates []string
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(cwd, "config.json"))
	}
	candidates = append(candidates, filepath.Join(BaseDir(), "config.json"))
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return candidates[0]
}

// Load reads and parses the config file. Missing or malformed files are
// errors — fail loud, silent zero configs hide typos.
func Load() (Config, error) {
	p := Path()
	b, err := os.ReadFile(p)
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
		if err != nil || n <= 0 {
			return LLMConfig{}, fmt.Errorf("MINISCA_TIMEOUT_SECONDS must be a positive integer, got %q", v)
		}
		llm.Timeout = n
	}
	if llm.Timeout <= 0 {
		llm.Timeout = DefaultLLMTimeoutSeconds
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

// env returns a trimmed env var; empty string means "not set".
func env(key string) string {
	return strings.TrimSpace(os.Getenv(key))
}
