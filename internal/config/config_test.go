package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// clearLLMEnv normalizes all env vars this package reads, so tests don't leak
// state from the developer's shell (empty string counts as "not set" here).
func clearLLMEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"MINISCA_CONFIG",
		"MINISCA_BASE_URL",
		"MINISCA_API_KEY",
		"MINISCA_MODEL",
		"MINISCA_MODEL_PLAN",
		"MINISCA_MODEL_INVESTIGATE",
		"MINISCA_MODEL_VERIFY",
		"MINISCA_MODEL_ARBITRATE",
		"MINISCA_TIMEOUT_SECONDS",
		"MINISCA_PG_DSN",
	} {
		t.Setenv(k, "")
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestPath(t *testing.T) {
	t.Run("env MINISCA_CONFIG wins verbatim", func(t *testing.T) {
		clearLLMEnv(t)
		want := filepath.Join(t.TempDir(), "elsewhere.json")
		t.Setenv("MINISCA_CONFIG", want)
		if got := Path(); got != want {
			t.Errorf("Path() = %q, want %q", got, want)
		}
	})

	t.Run("defaults to relative config.json", func(t *testing.T) {
		clearLLMEnv(t)
		if got := Path(); got != "config.json" {
			t.Errorf("Path() = %q, want %q", got, "config.json")
		}
	})
}

func TestLoad(t *testing.T) {
	t.Run("parses llm and database sections", func(t *testing.T) {
		clearLLMEnv(t)
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		writeFile(t, cfgPath, `{
			"llm": {
				"base_url": "https://api.example.com",
				"api_key": "sk-test",
				"model": "glm-4.6",
				"timeout_seconds": 30
			},
			"database": {
				"dsn": "postgres://minisca:pw@localhost:5432/minisca?sslmode=disable"
			}
		}`)
		t.Setenv("MINISCA_CONFIG", cfgPath)

		c, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if c.LLM.BaseURL != "https://api.example.com" {
			t.Errorf("BaseURL = %q, want %q", c.LLM.BaseURL, "https://api.example.com")
		}
		if c.LLM.APIKey != "sk-test" {
			t.Errorf("APIKey = %q, want %q", c.LLM.APIKey, "sk-test")
		}
		if c.LLM.Model != "glm-4.6" {
			t.Errorf("Model = %q, want %q", c.LLM.Model, "glm-4.6")
		}
		if c.LLM.Timeout != 30 {
			t.Errorf("Timeout = %d, want 30", c.LLM.Timeout)
		}
		wantDSN := "postgres://minisca:pw@localhost:5432/minisca?sslmode=disable"
		if c.Database.DSN != wantDSN {
			t.Errorf("DSN = %q, want %q", c.Database.DSN, wantDSN)
		}
	})

	t.Run("missing file yields zero config, not an error", func(t *testing.T) {
		clearLLMEnv(t)
		t.Setenv("MINISCA_CONFIG", filepath.Join(t.TempDir(), "nope.json"))
		c, err := Load()
		if err != nil {
			t.Fatalf("Load() error = %v, want nil (env-only mode)", err)
		}
		if !reflect.DeepEqual(c, Config{}) {
			t.Errorf("Load() = %+v, want zero Config", c)
		}
	})

	t.Run("malformed json errors", func(t *testing.T) {
		clearLLMEnv(t)
		cfgPath := filepath.Join(t.TempDir(), "config.json")
		writeFile(t, cfgPath, `{"llm": "oops"`)
		t.Setenv("MINISCA_CONFIG", cfgPath)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "parse config") {
			t.Errorf("Load() error = %v, want it to mention 'parse config'", err)
		}
	})
}

// TestEnvOnlyMode is the CI contract: no config.json anywhere, everything
// comes from MINISCA_* env vars. Load must not error.
func TestEnvOnlyMode(t *testing.T) {
	clearLLMEnv(t)
	t.Chdir(t.TempDir()) // no config.json here
	t.Setenv("MINISCA_BASE_URL", "https://env.example.com")
	t.Setenv("MINISCA_API_KEY", "env-key")
	t.Setenv("MINISCA_MODEL", "env-model")

	c, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v, want nil in env-only mode", err)
	}
	llm, err := c.ResolveLLM()
	if err != nil {
		t.Fatalf("ResolveLLM() error = %v", err)
	}
	want := LLMConfig{BaseURL: "https://env.example.com", APIKey: "env-key", Model: "env-model", Timeout: DefaultLLMTimeoutSeconds}
	if !reflect.DeepEqual(llm, want) {
		t.Errorf("ResolveLLM() = %+v, want %+v", llm, want)
	}
}

func TestResolveLLM(t *testing.T) {
	tests := []struct {
		name    string
		file    LLMConfig
		env     map[string]string
		want    LLMConfig
		wantErr string
	}{
		{
			name: "file values used as-is",
			file: LLMConfig{BaseURL: "https://a", APIKey: "k", Model: "m", Timeout: 45},
			want: LLMConfig{BaseURL: "https://a", APIKey: "k", Model: "m", Timeout: 45},
		},
		{
			name: "env overrides file per field, not all-or-nothing",
			file: LLMConfig{BaseURL: "https://file", APIKey: "file-key", Model: "file-model"},
			env:  map[string]string{"MINISCA_MODEL": "env-model"},
			want: LLMConfig{BaseURL: "https://file", APIKey: "file-key", Model: "env-model", Timeout: DefaultLLMTimeoutSeconds},
		},
		{
			name: "env-only config works",
			env: map[string]string{
				"MINISCA_BASE_URL":        "https://env",
				"MINISCA_API_KEY":         "env-key",
				"MINISCA_MODEL":           "env-model",
				"MINISCA_TIMEOUT_SECONDS": "120",
			},
			want: LLMConfig{BaseURL: "https://env", APIKey: "env-key", Model: "env-model", Timeout: 120},
		},
		{
			name: "zero timeout defaults",
			file: LLMConfig{BaseURL: "https://a", APIKey: "k", Model: "m"},
			want: LLMConfig{BaseURL: "https://a", APIKey: "k", Model: "m", Timeout: DefaultLLMTimeoutSeconds},
		},
		{
			name: "negative file timeout defaults",
			file: LLMConfig{BaseURL: "https://a", APIKey: "k", Model: "m", Timeout: -5},
			want: LLMConfig{BaseURL: "https://a", APIKey: "k", Model: "m", Timeout: DefaultLLMTimeoutSeconds},
		},
		{
			name: "zero env timeout disables per-request timeout",
			file: LLMConfig{BaseURL: "https://a", APIKey: "k", Model: "m", Timeout: 45},
			env:  map[string]string{"MINISCA_TIMEOUT_SECONDS": "0"},
			want: LLMConfig{BaseURL: "https://a", APIKey: "k", Model: "m", Timeout: 0},
		},
		{
			name:    "garbage env timeout errors",
			file:    LLMConfig{BaseURL: "https://a", APIKey: "k", Model: "m"},
			env:     map[string]string{"MINISCA_TIMEOUT_SECONDS": "soon"},
			wantErr: "MINISCA_TIMEOUT_SECONDS",
		},
		{
			name:    "missing fields listed in error",
			file:    LLMConfig{BaseURL: "https://a"},
			wantErr: "api_key",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearLLMEnv(t)
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			got, err := (Config{LLM: tt.file}).ResolveLLM()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ResolveLLM() error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveLLM() error = %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ResolveLLM() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestResolveLLMModelRoutes(t *testing.T) {
	clearLLMEnv(t)
	t.Setenv("MINISCA_MODEL_VERIFY", "fast-verify-model")
	cfg := Config{
		LLM: LLMConfig{
			BaseURL: "https://api.example.com/v1",
			APIKey:  "sk-test",
			Model:   "flagship-model",
			ModelRoutes: map[string]string{
				"plan":      "fast-plan-model",
				"arbitrate": "reasoning-model",
			},
		},
	}
	got, err := cfg.ResolveLLM()
	if err != nil {
		t.Fatalf("ResolveLLM() error = %v", err)
	}
	if got.ModelForPurpose("plan") != "fast-plan-model" {
		t.Fatalf("plan route = %q, want fast-plan-model", got.ModelForPurpose("plan"))
	}
	if got.ModelForPurpose("verify") != "fast-verify-model" {
		t.Fatalf("verify route = %q, want fast-verify-model", got.ModelForPurpose("verify"))
	}
	if got.ModelForPurpose("arbitrate") != "reasoning-model" {
		t.Fatalf("arbitrate route = %q, want reasoning-model", got.ModelForPurpose("arbitrate"))
	}
	if got.ModelForPurpose("investigate") != "flagship-model" {
		t.Fatalf("investigate fallback = %q, want flagship-model", got.ModelForPurpose("investigate"))
	}
}

func TestResolveDSN(t *testing.T) {
	tests := []struct {
		name string
		file DatabaseConfig
		env  string
		want string
	}{
		{"env dsn wins", DatabaseConfig{DSN: "file-dsn"}, "env-dsn", "env-dsn"},
		{"file dsn used", DatabaseConfig{DSN: "file-dsn"}, "", "file-dsn"},
		{"empty when neither set", DatabaseConfig{}, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearLLMEnv(t)
			if tt.env != "" {
				t.Setenv("MINISCA_PG_DSN", tt.env)
			}
			if got := (Config{Database: tt.file}).ResolveDSN(); got != tt.want {
				t.Errorf("ResolveDSN() = %q, want %q", got, tt.want)
			}
		})
	}
}
func TestResolveRedisAddr(t *testing.T) {
	t.Setenv("MINISCA_REDIS_ADDR", "")
	cfg := Config{Redis: RedisConfig{Addr: "localhost:6379"}}
	if got, err := cfg.ResolveRedisAddr(); err != nil || got != "localhost:6379" {
		t.Fatalf("读取 Redis 文件配置：%q, %v", got, err)
	}
	t.Setenv("MINISCA_REDIS_ADDR", "[::1]:6391")
	if got, err := cfg.ResolveRedisAddr(); err != nil || got != "[::1]:6391" {
		t.Fatalf("读取 Redis 环境变量：%q, %v", got, err)
	}
	t.Setenv("MINISCA_REDIS_ADDR", "localhost:65536")
	if _, err := cfg.ResolveRedisAddr(); err == nil {
		t.Fatal("应拒绝无效端口")
	}
}
