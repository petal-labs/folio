package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultConfigValid(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("DefaultConfig should be valid, got: %v", err)
	}
	if cfg.Auth.Realm != DefaultRealm {
		t.Fatalf("expected realm %q, got %q", DefaultRealm, cfg.Auth.Realm)
	}
	if cfg.Auth.Tokens.EnvVar != DefaultTokenEnvVar {
		t.Fatalf("expected token env var %q, got %q", DefaultTokenEnvVar, cfg.Auth.Tokens.EnvVar)
	}
	if cfg.ListenAddr() != "127.0.0.1:9820" {
		t.Fatalf("unexpected listen addr: %q", cfg.ListenAddr())
	}
}

func TestLoadYAMLAndEnvOverrides(t *testing.T) {
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "folio.yaml")
	yamlBody := `
cortex:
  data_dir: /tmp/custom-folio-data
server:
  transport: http
  host: 0.0.0.0
  port: 9911
auth:
  enabled: true
  tokens:
    enabled: true
    entries:
      - name: claude-code
        token_env: CLAUDE_FOLIO_TOKEN
        namespaces: ["tahiti", "folio"]
`
	if err := os.WriteFile(cfgFile, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("FOLIO_DATA_DIR", filepath.Join(dir, "override-data"))

	cfg, err := Load(cfgFile)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.ListenAddr() != "0.0.0.0:9911" {
		t.Fatalf("expected 0.0.0.0:9911, got %q", cfg.ListenAddr())
	}
	if !strings.HasSuffix(cfg.Cortex.DataDir, "override-data") {
		t.Fatalf("expected FOLIO_DATA_DIR override, got %q", cfg.Cortex.DataDir)
	}
	if !cfg.Auth.Tokens.Enabled || len(cfg.Auth.Tokens.Entries) != 1 {
		t.Fatalf("expected 1 static token entry, got %+v", cfg.Auth.Tokens)
	}
	if cfg.Auth.Tokens.Entries[0].Name != "claude-code" {
		t.Fatalf("unexpected token entry name: %q", cfg.Auth.Tokens.Entries[0].Name)
	}
}

func TestValidateRejectsBadConfig(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Server.Transport = "grpc"
	cfg.Server.Port = 70000
	cfg.Server.TLSCert = "/tmp/cert.pem"
	cfg.Cortex.Embedding.Provider = "openai"
	cfg.Cortex.Embedding.Dimensions = 0

	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected validation error, got nil")
	}
	msg := err.Error()
	for _, want := range []string{"server.transport", "server.port", "server.tls_cert", "cortex.embedding.dimensions"} {
		if !strings.Contains(msg, want) {
			t.Errorf("expected error to mention %q, got:\n%s", want, msg)
		}
	}
}
