package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const strongTestSecret = "unit-test-secret-0123456789-abcdefghij"

func authSecretTestConfig(requiresAuth bool, secret string) *Config {
	cfg := &Config{
		Server: ServerConfig{Port: 8080},
		Auth:   AuthConfig{JWTSecret: secret},
		Routes: []RouteConfig{{
			ID:           "svc",
			PathPrefix:   "/api",
			RequiresAuth: requiresAuth,
			Upstreams:    []UpstreamConfig{{URL: "http://localhost:8081", Weight: 1}},
		}},
	}
	applyDynamicDefaults(cfg)
	return cfg
}

func TestValidateConfigJWTSecret(t *testing.T) {
	tests := []struct {
		name         string
		requiresAuth bool
		secret       string
		wantErr      string
	}{
		{"no auth route, no secret", false, "", ""},
		{"auth route, empty secret", true, "", "at least 32"},
		{"auth route, short secret", true, "too-short", "at least 32"},
		{"auth route, public example secret", true, "super-secret-key-janusgate-32bytes!!", "publicly known"},
		{"auth route, public former default", true, "janusgate-default-secret-key-change-in-production", "publicly known"},
		{"auth route, strong secret", true, strongTestSecret, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateConfig(authSecretTestConfig(tt.requiresAuth, tt.secret))

			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("expected no error, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected an error containing %q, got nil", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("expected an error containing %q, got %v", tt.wantErr, err)
			}
		})
	}
}

func TestParseConfigReadsJWTSecretFromEnv(t *testing.T) {
	const body = `server:
  port: 8080
routes:
  - id: "svc"
    path_prefix: "/api"
    requires_auth: true
    upstreams:
      - url: "http://localhost:8081"
`
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("secret comes from the environment", func(t *testing.T) {
		t.Setenv("JANUS_AUTH_JWT_SECRET", strongTestSecret)

		cfg, _, err := parseConfig(path)
		if err != nil {
			t.Fatalf("parseConfig failed: %v", err)
		}
		if cfg.Auth.JWTSecret != strongTestSecret {
			t.Fatalf("secret was not read from JANUS_AUTH_JWT_SECRET")
		}
	})

	t.Run("a missing secret is rejected", func(t *testing.T) {
		t.Setenv("JANUS_AUTH_JWT_SECRET", "")

		if _, _, err := parseConfig(path); err == nil {
			t.Fatal("expected an error when no secret is configured")
		}
	})
}
