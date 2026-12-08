package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/petal-labs/cortex/v2/pkg/mcpauth"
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

func TestGenerateTokenAndSaveStaticTokenEntry(t *testing.T) {
	raw, hash, err := GenerateToken(32)
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}
	if !strings.HasPrefix(raw, DefaultTokenPrefix) {
		t.Fatalf("expected prefix %q, got %q", DefaultTokenPrefix, raw)
	}
	if len(hash) != 64 {
		t.Fatalf("expected 64-char sha256 hex digest, got %d (%q)", len(hash), hash)
	}

	if _, _, err := GenerateToken(8); err == nil {
		t.Fatal("expected error for too-short token length")
	}

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	savedPath, err := SaveStaticTokenEntry(cfgPath, mcpauth.StaticTokenEntry{
		Name:        "claude-code",
		TokenSHA256: hash,
		Namespaces:  []string{"tahiti", "folio"},
	})
	if err != nil {
		t.Fatalf("SaveStaticTokenEntry failed: %v", err)
	}
	if savedPath != cfgPath {
		t.Fatalf("expected savedPath %q, got %q", cfgPath, savedPath)
	}

	// Ensure raw plaintext token was never written to disk.
	diskBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(diskBytes), raw) {
		t.Fatal("raw plaintext token must never be written to config file")
	}

	// Reload and verify auth is enabled and token authenticates cleanly.
	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load after SaveStaticTokenEntry failed: %v", err)
	}
	if !loaded.Auth.Enabled || !loaded.Auth.Tokens.Enabled {
		t.Fatalf("expected auth and tokens enabled, got %+v", loaded.Auth)
	}
	auth, active, err := mcpauth.New(&loaded.Auth)
	if err != nil || !active {
		t.Fatalf("mcpauth.New failed: active=%v err=%v", active, err)
	}
	principal, err := auth.Authenticate(t.Context(), raw)
	if err != nil {
		t.Fatalf("Authenticate failed with generated token: %v", err)
	}
	if principal.Subject != "claude-code" || !principal.AllowsNamespace("tahiti") || principal.AllowsNamespace("other") {
		t.Fatalf("unexpected principal: %+v", principal)
	}

	// Duplicate name should be rejected.
	if _, err := SaveStaticTokenEntry(cfgPath, mcpauth.StaticTokenEntry{
		Name:        "claude-code",
		TokenSHA256: hash,
	}); err == nil {
		t.Fatal("expected error on duplicate token name")
	}
}

func TestLoadRejectsUnknownYAMLField(t *testing.T) {
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(cfgFile, []byte("cortex:\n  dataDir: /tmp/typo\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := Load(cfgFile)
	if err == nil {
		t.Fatal("expected error for unknown YAML field dataDir, got nil")
	}
	if !strings.Contains(err.Error(), "dataDir") {
		t.Fatalf("expected error to mention dataDir, got: %v", err)
	}
}

func TestLoadEmptyYAMLFileUsesDefaults(t *testing.T) {
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "empty.yaml")
	if err := os.WriteFile(cfgFile, []byte("# comment only\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgFile)
	if err != nil {
		t.Fatalf("Load on empty/comment-only YAML failed: %v", err)
	}
	if cfg.ListenAddr() != "127.0.0.1:9820" {
		t.Fatalf("expected default listen addr, got %q", cfg.ListenAddr())
	}
}
