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

func TestListAndRevokeStaticTokenEntry(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")

	_, hash1, err := GenerateToken(32)
	if err != nil {
		t.Fatal(err)
	}
	_, hash2, err := GenerateToken(32)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SaveStaticTokenEntry(cfgPath, mcpauth.StaticTokenEntry{
		Name:        "claude-code",
		TokenSHA256: hash1,
		Namespaces:  []string{"folio"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveStaticTokenEntry(cfgPath, mcpauth.StaticTokenEntry{
		Name:        "codex",
		TokenSHA256: hash2,
	}); err != nil {
		t.Fatal(err)
	}

	_, entries, err := ListStaticTokenEntries(cfgPath)
	if err != nil {
		t.Fatalf("ListStaticTokenEntries failed: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}

	if _, err := RevokeStaticTokenEntry(cfgPath, "CLAUDE-CODE"); err != nil {
		t.Fatalf("RevokeStaticTokenEntry failed: %v", err)
	}
	_, entries, err = ListStaticTokenEntries(cfgPath)
	if err != nil {
		t.Fatalf("ListStaticTokenEntries after revoke failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "codex" {
		t.Fatalf("expected only codex remaining, got %+v", entries)
	}

	if _, err := RevokeStaticTokenEntry(cfgPath, "nonexistent"); err == nil {
		t.Fatal("expected error revoking nonexistent token")
	}
}

func TestProjectBindingDiscovery(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	nested := filepath.Join(repo, "pkg", "sub")
	if err := os.MkdirAll(nested, 0o750); err != nil {
		t.Fatal(err)
	}
	// Create .git marker at repo root and a parent .folio above repo that should NOT leak in.
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, BindingFileName), []byte("parent-project\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// No .folio inside repo -> must stop at .git and return empty.
	slug, path, err := FindProjectBinding(nested)
	if err != nil {
		t.Fatalf("FindProjectBinding failed: %v", err)
	}
	if slug != "" || path != "" {
		t.Fatalf("expected empty binding across .git boundary, got slug=%q path=%q", slug, path)
	}

	// Write YAML binding at repo root via WriteProjectBinding.
	written, err := WriteProjectBinding(repo, "tahiti")
	if err != nil {
		t.Fatalf("WriteProjectBinding failed: %v", err)
	}
	slug, path, err = FindProjectBinding(nested)
	if err != nil {
		t.Fatalf("FindProjectBinding failed: %v", err)
	}
	if slug != "tahiti" || path != written {
		t.Fatalf("expected slug=tahiti path=%q, got slug=%q path=%q", written, slug, path)
	}

	// Plain-text binding with comments should also parse cleanly.
	plainDir := t.TempDir()
	plainPath := filepath.Join(plainDir, BindingFileName)
	if err := os.WriteFile(plainPath, []byte("# repo binding\n\nmy-project\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ParseProjectBinding(plainPath)
	if err != nil || got != "my-project" {
		t.Fatalf("expected my-project, got %q (err=%v)", got, err)
	}
}

func TestBackupSQLite(t *testing.T) {
	dataDir := t.TempDir()
	cfg := DefaultConfig()
	cfg.Cortex.DataDir = dataDir

	// Open Cortex once so cortex.db is initialized with schema + WAL mode.
	client, err := cfg.OpenCortex(t.Context(), true)
	if err != nil {
		t.Fatalf("OpenCortex failed: %v", err)
	}
	if _, err := client.Context().Set(t.Context(), "test-ns", "k1", map[string]any{"hello": "world"}, nil); err != nil {
		_ = client.Close()
		t.Fatalf("Context.Set failed: %v", err)
	}

	// Take a live backup while Cortex still holds the DB open!
	outDir := t.TempDir()
	outPath := filepath.Join(outDir, "cortex.db")
	backedUp, err := cfg.BackupSQLite(t.Context(), outPath, false)
	if err != nil {
		_ = client.Close()
		t.Fatalf("BackupSQLite failed: %v", err)
	}
	if backedUp != outPath {
		t.Fatalf("expected %q, got %q", outPath, backedUp)
	}
	_ = client.Close()

	// Overwrite protection check.
	if _, err := cfg.BackupSQLite(t.Context(), outPath, false); err == nil {
		t.Fatal("expected error when backup destination already exists without overwrite")
	}

	// Verify backed-up DB can be opened by Cortex and contains our data.
	restoreCfg := DefaultConfig()
	restoreCfg.Cortex.DataDir = outDir
	restoredClient, err := restoreCfg.OpenCortex(t.Context(), true)
	if err != nil {
		t.Fatalf("OpenCortex on backup failed: %v", err)
	}
	defer func() { _ = restoredClient.Close() }()

	res, err := restoredClient.Context().Get(t.Context(), "test-ns", "k1", nil)
	if err != nil || !res.Exists {
		t.Fatalf("expected k1 in restored backup, got exists=%v err=%v", res != nil && res.Exists, err)
	}

	// PostgreSQL config should return a helpful error.
	pgCfg := DefaultConfig()
	pgCfg.Cortex.DatabaseURL = "postgres://localhost/folio"
	if _, err := pgCfg.BackupSQLite(t.Context(), filepath.Join(t.TempDir(), "pg.db"), true); err == nil {
		t.Fatal("expected error when backing up PostgreSQL config")
	}
}

func TestLoadInlineYAMLAndPrecedence(t *testing.T) {
	t.Setenv("FOLIO_CONFIG", "")
	t.Setenv("FOLIO_DATABASE_URL", "postgres://user:pass@pg.internal:5432/folio?sslmode=require")
	t.Setenv("FOLIO_CONFIG_YAML", `
server:
  transport: http
  host: 0.0.0.0
  port: 9820
  stateless: true
auth:
  enabled: true
  tokens:
    enabled: true
    entries:
      - name: claude-code
        token_sha256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
`)

	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load from FOLIO_CONFIG_YAML failed: %v", err)
	}
	if cfg.ListenAddr() != "0.0.0.0:9820" || !cfg.Server.Stateless {
		t.Fatalf("unexpected server config: %+v", cfg.Server)
	}
	if cfg.Cortex.DatabaseURL != "postgres://user:pass@pg.internal:5432/folio?sslmode=require" {
		t.Fatalf("expected FOLIO_DATABASE_URL override, got %q", cfg.Cortex.DatabaseURL)
	}
	if len(cfg.Auth.Tokens.Entries) != 1 || cfg.Auth.Tokens.Entries[0].Name != "claude-code" {
		t.Fatalf("unexpected token entries: %+v", cfg.Auth.Tokens.Entries)
	}

	// Explicit config file path must take precedence over FOLIO_CONFIG_YAML.
	cfgFile := filepath.Join(t.TempDir(), "explicit.yaml")
	if err := os.WriteFile(cfgFile, []byte("server:\n  port: 9999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fromFile, err := Load(cfgFile)
	if err != nil {
		t.Fatalf("Load with explicit path failed: %v", err)
	}
	if fromFile.Server.Port != 9999 {
		t.Fatalf("expected explicit file port 9999, got %d", fromFile.Server.Port)
	}

	// Unknown fields in FOLIO_CONFIG_YAML must be rejected.
	t.Setenv("FOLIO_CONFIG_YAML", "server:\n  bogus_field: true\n")
	if _, err := Load(""); err == nil {
		t.Fatal("expected error for unknown field in FOLIO_CONFIG_YAML")
	}
}
