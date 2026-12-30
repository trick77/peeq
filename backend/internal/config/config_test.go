package config

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/trick77/peeq/internal/rag"
)

// baseEnv sets the minimal environment for a successful Load, so a test can add
// only the variable it is exercising.
func baseEnv(t *testing.T) {
	t.Helper()
	t.Setenv("BACKEND_AUTH_MODE", "dev")
	t.Setenv("BACKEND_ADDR", "127.0.0.1:8080")
	t.Setenv("PUBLIC_FQDN", "")
}

// oidcEnv sets a complete oidc environment.
func oidcEnv(t *testing.T) {
	t.Helper()
	t.Setenv("BACKEND_AUTH_MODE", "oidc")
	t.Setenv("BACKEND_ADDR", ":8080")
	t.Setenv("BACKEND_OIDC_ISSUER", "https://issuer.example")
	t.Setenv("BACKEND_OIDC_CLIENT_ID", "client")
	t.Setenv("BACKEND_OIDC_CLIENT_SECRET", "secret")
	t.Setenv("BACKEND_OIDC_REDIRECT_URL", "https://peeq.example.com/api/auth/callback")
	t.Setenv("BACKEND_SESSION_SECRET", strings.Repeat("s", 32))
	t.Setenv("PUBLIC_FQDN", "peeq.example.com")
}

// TestLoad_defaults: no model id is ever defaulted (llm and rag refuse an
// unset model with the valid choices), anonymous YouTube is off, an unset MCP
// token leaves /mcp unmounted, and dev's public URL is the loopback listen
// address whatever PUBLIC_FQDN says (compose.dev.yaml loads the prod .env).
func TestLoad_defaults(t *testing.T) {
	baseEnv(t)
	t.Setenv("PUBLIC_FQDN", "https://not-validated-in-dev")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ChatModel != "" || cfg.GateModel != "" || cfg.DecisionModel != "" || cfg.EmbedModel != "" {
		t.Fatalf("a model was defaulted: %q %q %q %q", cfg.ChatModel, cfg.GateModel, cfg.DecisionModel, cfg.EmbedModel)
	}
	if cfg.AllowAnonymousYoutube || cfg.MCPToken != "" {
		t.Fatalf("anon=%v mcp=%q, want off/unset", cfg.AllowAnonymousYoutube, cfg.MCPToken)
	}
	if cfg.PublicURL != "http://127.0.0.1:8080" {
		t.Fatalf("PublicURL = %q, want http://127.0.0.1:8080", cfg.PublicURL)
	}
	if cfg.DefaultSubLang != "en" || cfg.SummarizeRequestDelay != 10*time.Second || cfg.SummarizeVideoDelay != 30*time.Second ||
		cfg.ChatStreamIdleTimeout != 90*time.Second || cfg.SessionTTL != 30*24*time.Hour ||
		cfg.SummaryChunkTokens != 0 || cfg.ChatCallTimeout != 15*time.Minute ||
		cfg.SearchMaxDistance != rag.DefaultMaxDistance {
		t.Fatalf("defaults wrong: %+v", cfg)
	}
	// The local default must not drift from the constant it mirrors; this test
	// is the only thing importing rag from config's module graph.
	if defaultSearchMaxDistance != rag.DefaultMaxDistance {
		t.Errorf("config default %v has drifted from rag.DefaultMaxDistance %v", defaultSearchMaxDistance, rag.DefaultMaxDistance)
	}
}

func TestLoad_parsesSetValues(t *testing.T) {
	baseEnv(t)
	for k, v := range map[string]string{
		"BACKEND_CHAT_MODEL":               "chat-m",
		"BACKEND_GATE_MODEL":               "gate-m",
		"BACKEND_DECISION_MODEL":           "decision-m",
		"BACKEND_EMBED_MODEL":              "embed-m",
		"BACKEND_SUMMARIZE_REQUEST_DELAY":  "250ms",
		"BACKEND_SUMMARIZE_VIDEO_DELAY":    "0s",
		"BACKEND_CHAT_STREAM_IDLE_TIMEOUT": "45s",
		"BACKEND_SESSION_TTL":              "7d",
		"BACKEND_SUMMARIZE_SUMMARY_TOKENS": "12000",
		"BACKEND_CHAT_CALL_TIMEOUT":        "20m",
		// A NEGATIVE value disables the cutoff; zero must not (it is what an
		// unset field holds).
		"BACKEND_SEARCH_MAX_DISTANCE":     "-1",
		"BACKEND_MCP_TOKEN":               "  abc123  ",
		"BACKEND_ALLOW_ANONYMOUS_YOUTUBE": "true",
	} {
		t.Setenv(k, v)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ChatModel != "chat-m" || cfg.GateModel != "gate-m" || cfg.DecisionModel != "decision-m" || cfg.EmbedModel != "embed-m" {
		t.Fatalf("models = %q %q %q %q", cfg.ChatModel, cfg.GateModel, cfg.DecisionModel, cfg.EmbedModel)
	}
	if cfg.SummarizeRequestDelay != 250*time.Millisecond || cfg.SummarizeVideoDelay != 0 ||
		cfg.ChatStreamIdleTimeout != 45*time.Second || cfg.SessionTTL != 7*24*time.Hour ||
		cfg.SummaryChunkTokens != 12000 || cfg.ChatCallTimeout != 20*time.Minute ||
		cfg.SearchMaxDistance >= 0 || cfg.MCPToken != "abc123" || !cfg.AllowAnonymousYoutube {
		t.Fatalf("parsed = %+v", cfg)
	}

	// oidc with a public FQDN: the public URL is https on that host.
	oidcEnv(t)
	t.Setenv("BACKEND_ALLOW_ANONYMOUS_YOUTUBE", "")
	if cfg, err = Load(); err != nil || cfg.PublicURL != "https://peeq.example.com" {
		t.Fatalf("oidc PublicURL = %q, %v", cfg.PublicURL, err)
	}
}

// TestLoad_rejects: boot refuses, naming the variable, rather than running
// with a setting that fails silently later.
func TestLoad_rejects(t *testing.T) {
	for _, tc := range []struct {
		name string
		oidc bool
		env  map[string]string
		want string
	}{
		{"dev auth off loopback", false, map[string]string{"BACKEND_ADDR": "0.0.0.0:8080"}, "loopback"},
		// Anonymous YouTube calls are a dev-only escape hatch.
		{"anonymous youtube with oidc", true, map[string]string{"BACKEND_ALLOW_ANONYMOUS_YOUTUBE": "true"}, "BACKEND_ALLOW_ANONYMOUS_YOUTUBE"},
		{"oidc without a session secret", true, map[string]string{"BACKEND_SESSION_SECRET": ""}, "BACKEND_SESSION_SECRET is required"},
		{"short session secret", false, map[string]string{"BACKEND_SESSION_SECRET": "short"}, "BACKEND_SESSION_SECRET"},
		{"zero session ttl", false, map[string]string{"BACKEND_SESSION_TTL": "0d"}, "BACKEND_SESSION_TTL"},
		// Without a public URL the session cookie loses Secure and links go relative.
		{"oidc without PUBLIC_FQDN", true, map[string]string{"PUBLIC_FQDN": ""}, "PUBLIC_FQDN"},
		{"PUBLIC_FQDN with a scheme", true, map[string]string{"PUBLIC_FQDN": "https://peeq.example.com"}, "PUBLIC_FQDN"},
		// Traefik's Host rule gets the raw value: whitespace must fail, not be trimmed.
		{"PUBLIC_FQDN with whitespace", true, map[string]string{"PUBLIC_FQDN": "peeq.example.com "}, "PUBLIC_FQDN"},
		{"unparseable duration", false, map[string]string{"BACKEND_CHAT_STREAM_IDLE_TIMEOUT": "ninety"}, "BACKEND_CHAT_STREAM_IDLE_TIMEOUT"},
		{"negative duration", false, map[string]string{"BACKEND_SUMMARIZE_REQUEST_DELAY": "-1s"}, "BACKEND_SUMMARIZE_REQUEST_DELAY"},
		{"non-integer token budget", false, map[string]string{"BACKEND_SUMMARIZE_SUMMARY_TOKENS": "x"}, "BACKEND_SUMMARIZE_SUMMARY_TOKENS"},
		// A NaN bound makes every distance comparison false: the semantic lane
		// would return nothing forever with no error anywhere.
		{"NaN search distance", false, map[string]string{"BACKEND_SEARCH_MAX_DISTANCE": "NaN"}, "BACKEND_SEARCH_MAX_DISTANCE"},
		// httpx.Bearer refuses inner whitespace: /mcp would mount and 401 every call.
		{"mcp token with inner whitespace", false, map[string]string{"BACKEND_MCP_TOKEN": "abc 123"}, "BACKEND_MCP_TOKEN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.oidc {
				oidcEnv(t)
			} else {
				baseEnv(t)
			}
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one naming %s", err, tc.want)
			}
		})
	}
}

// Every fault in one boot, not one restart per typo: kit's env.Reader joins
// them, peeq's own checks (Fail) included.
func TestLoad_reportsEveryFault(t *testing.T) {
	baseEnv(t)
	t.Setenv("BACKEND_SUMMARIZE_SUMMARY_TOKENS", "0")
	t.Setenv("BACKEND_ASK_CALL_TIMEOUT", "-5s")
	t.Setenv("BACKEND_AUTH_MODE", "saml")
	_, err := Load()
	if err == nil {
		t.Fatal("want an error")
	}
	for _, name := range []string{"BACKEND_SUMMARIZE_SUMMARY_TOKENS", "BACKEND_ASK_CALL_TIMEOUT", "BACKEND_AUTH_MODE"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("err = %v, want it to name %s", err, name)
		}
	}
}

// composeFiles are every compose file in the repo root.
var composeFiles = []string{"compose.yaml", "compose.dev.yaml"}

// Compose reads .env for ${} interpolation only; a variable reaches the
// container only through env_file or an environment entry. Forwarding them one
// by one cost a diagnosis cycle (BACKEND_SEARCH_MAX_DISTANCE set in .env, read
// by nobody). So every service loads .env whole, optional so a stack without
// one still parses.
func TestComposeLoadsDotEnvIntoPeeq(t *testing.T) {
	for _, file := range composeFiles {
		t.Run(file, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "..", "..", file))
			if err != nil {
				t.Fatalf("read %s: %v", file, err)
			}
			var doc struct {
				Services map[string]struct {
					EnvFile []struct {
						Path     string `yaml:"path"`
						Required *bool  `yaml:"required"`
					} `yaml:"env_file"`
				} `yaml:"services"`
			}
			if err := yaml.Unmarshal(raw, &doc); err != nil {
				t.Fatalf("parse %s: %v", file, err)
			}
			peeq, ok := doc.Services["peeq"]
			if !ok {
				t.Fatalf("%s has no peeq service", file)
			}
			for _, ef := range peeq.EnvFile {
				if ef.Path == ".env" && ef.Required != nil && !*ef.Required {
					return
				}
			}
			t.Fatalf("%s: peeq does not load .env via env_file {path: .env, required: false}", file)
		})
	}
}

// Compose warns "variable is not set" for every bare "${VAR}" it cannot
// resolve, on every command. With .env loaded whole, every interpolation left
// in the environment block carries a default.
func TestComposeInterpolationsCarryADefault(t *testing.T) {
	bare := regexp.MustCompile(`\$\{[A-Z0-9_]+\}`)
	for _, file := range composeFiles {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", file))
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		for _, m := range bare.FindAllString(string(raw), -1) {
			t.Errorf("%s interpolates %s with no default; drop it (env_file carries .env) or write ${NAME:-default}", file, m)
		}
	}
}
