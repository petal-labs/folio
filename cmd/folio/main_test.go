package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/petal-labs/cortex/v2/pkg/mcpauth"

	"github.com/petal-labs/folio/internal/project"
)

func runCLI(t *testing.T, cfgPath string, args ...string) (stdout string, stderr string, err error) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	cmd := newRootCmd()
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	fullArgs := append([]string{"--config", cfgPath}, args...)
	cmd.SetArgs(fullArgs)
	err = cmd.Execute()
	return outBuf.String(), errBuf.String(), err
}

func newTestConfigFile(t *testing.T) (cfgPath string, dataDir string) {
	t.Helper()
	dir := t.TempDir()
	dataDir = filepath.Join(dir, "data")
	cfgPath = filepath.Join(dir, "config.yaml")
	body := "cortex:\n  data_dir: " + dataDir + "\n"
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfgPath, dataDir
}

func TestCLIEndToEndProjectWorkflow(t *testing.T) {
	cfgPath, _ := newTestConfigFile(t)

	// list on empty store.
	out, _, err := runCLI(t, cfgPath, "list")
	if err != nil || !strings.Contains(out, "No projects yet") {
		t.Fatalf("empty list failed: err=%v out=%q", err, out)
	}

	// init project.
	out, _, err = runCLI(t, cfgPath, "init", "tahiti", "--name", "Tahiti", "--goal", "Build cloud sandboxes", "--tag", "infra,vm")
	if err != nil || !strings.Contains(out, `Created project "tahiti"`) {
		t.Fatalf("init failed: err=%v out=%q", err, out)
	}

	// update decision (pinned), task, fact, note, handoff.
	out, _, err = runCLI(t, cfgPath, "update", "tahiti", "Use SQLite WAL locally", "--kind", "decision", "--key", "storage", "--rationale", "Zero config", "--pinned", "--agent", "claude-code")
	if err != nil || !strings.Contains(out, `"key": "storage"`) {
		t.Fatalf("update decision failed: err=%v out=%q", err, out)
	}
	if _, _, err := runCLI(t, cfgPath, "update", "tahiti", "Use SQLite WAL + pgvector hosted", "--kind", "decision", "--key", "storage", "--agent", "codex"); err != nil {
		t.Fatalf("update decision v2 failed: %v", err)
	}
	if _, _, err := runCLI(t, cfgPath, "update", "tahiti", "Wire vsock proxy", "--kind", "task", "--key", "vsock", "--owner", "codex", "--status", "in_progress"); err != nil {
		t.Fatalf("update task failed: %v", err)
	}
	if _, _, err := runCLI(t, cfgPath, "update", "tahiti", "Port 9820 is default", "--kind", "fact", "--key", "port", "--category", "net"); err != nil {
		t.Fatalf("update fact failed: %v", err)
	}
	if _, _, err := runCLI(t, cfgPath, "update", "tahiti", "Detailed Firecracker design writeup.", "--kind", "note", "--key", "design", "--title", "Design Doc"); err != nil {
		t.Fatalf("update note failed: %v", err)
	}
	if _, _, err := runCLI(t, cfgPath, "update", "tahiti", "Ready for Codex to wire tests.", "--kind", "handoff", "--agent", "claude-code"); err != nil {
		t.Fatalf("update handoff failed: %v", err)
	}

	// list (table + json).
	out, _, err = runCLI(t, cfgPath, "list")
	if err != nil || !strings.Contains(out, "tahiti") {
		t.Fatalf("list failed: err=%v out=%q", err, out)
	}
	outJSON, _, err := runCLI(t, cfgPath, "list", "--json")
	if err != nil {
		t.Fatalf("list --json failed: %v", err)
	}
	var metas []project.ProjectMeta
	if err := json.Unmarshal([]byte(outJSON), &metas); err != nil || len(metas) != 1 {
		t.Fatalf("unexpected list json: err=%v out=%s", err, outJSON)
	}

	// brief (markdown + json).
	out, _, err = runCLI(t, cfgPath, "brief", "tahiti")
	if err != nil || !strings.Contains(out, "[pinned]") || !strings.Contains(out, "vsock") {
		t.Fatalf("brief failed: err=%v out=%q", err, out)
	}
	out, _, err = runCLI(t, cfgPath, "brief", "tahiti", "--json")
	if err != nil || !strings.Contains(out, `"markdown"`) {
		t.Fatalf("brief --json failed: err=%v out=%q", err, out)
	}

	// log, notes, history, recall, export.
	out, _, err = runCLI(t, cfgPath, "log", "tahiti", "--limit", "10")
	if err != nil || !strings.Contains(out, "Ready for Codex") {
		t.Fatalf("log failed: err=%v out=%q", err, out)
	}
	out, _, err = runCLI(t, cfgPath, "notes", "tahiti")
	if err != nil || !strings.Contains(out, "design") || !strings.Contains(out, "Design Doc") {
		t.Fatalf("notes failed: err=%v out=%q", err, out)
	}
	out, _, err = runCLI(t, cfgPath, "notes", "tahiti", "--json")
	if err != nil || !strings.Contains(out, `"document_id"`) {
		t.Fatalf("notes --json failed: err=%v out=%q", err, out)
	}
	out, _, err = runCLI(t, cfgPath, "history", "tahiti", "decision", "storage")
	if err != nil || !strings.Contains(out, "v2") {
		t.Fatalf("history failed: err=%v out=%q", err, out)
	}
	out, _, err = runCLI(t, cfgPath, "history", "tahiti", "decision", "storage", "--json")
	if err != nil || !strings.Contains(out, `"version": 2`) {
		t.Fatalf("history --json failed: err=%v out=%q", err, out)
	}
	out, _, err = runCLI(t, cfgPath, "recall", "tahiti", "pgvector", "--include-history")
	if err != nil || !strings.Contains(out, `"history"`) {
		t.Fatalf("recall failed: err=%v out=%q", err, out)
	}
	out, _, err = runCLI(t, cfgPath, "export", "tahiti")
	if err != nil || !strings.Contains(out, "Tahiti") {
		t.Fatalf("export failed: err=%v out=%q", err, out)
	}

	// forget note & decision.
	out, _, err = runCLI(t, cfgPath, "forget", "tahiti", "note", "design", "--reason", "obsolete")
	if err != nil || !strings.Contains(out, `deleted note "design"`) {
		t.Fatalf("forget note failed: err=%v out=%q", err, out)
	}
	out, _, err = runCLI(t, cfgPath, "forget", "tahiti", "decision", "storage", "--reason", "replaced")
	if err != nil || !strings.Contains(out, `superseded decision "storage"`) {
		t.Fatalf("forget decision failed: err=%v out=%q", err, out)
	}

	// rename (requires --slug or --name).
	if _, _, err := runCLI(t, cfgPath, "rename", "tahiti"); err == nil {
		t.Fatal("expected error when neither --slug nor --name is provided to rename")
	}
	out, _, err = runCLI(t, cfgPath, "rename", "tahiti", "--slug", "tahiti-v2", "--name", "Tahiti V2")
	if err != nil || !strings.Contains(out, `slug="tahiti-v2"`) {
		t.Fatalf("rename failed: err=%v out=%q", err, out)
	}

	// archive / unarchive.
	out, _, err = runCLI(t, cfgPath, "archive", "tahiti-v2")
	if err != nil || !strings.Contains(out, "Archived") {
		t.Fatalf("archive failed: err=%v out=%q", err, out)
	}
	out, _, err = runCLI(t, cfgPath, "unarchive", "tahiti-v2")
	if err != nil || !strings.Contains(out, "Unarchived") {
		t.Fatalf("unarchive failed: err=%v out=%q", err, out)
	}

	// backup (and overwrite guard).
	backupPath := filepath.Join(t.TempDir(), "snap.db")
	out, _, err = runCLI(t, cfgPath, "backup", "--output", backupPath)
	if err != nil || !strings.Contains(out, backupPath) {
		t.Fatalf("backup failed: err=%v out=%q", err, out)
	}
	if _, _, err := runCLI(t, cfgPath, "backup", "--output", backupPath); err == nil {
		t.Fatal("expected error when backup file exists without --force")
	}
	if _, _, err := runCLI(t, cfgPath, "backup", "--output", backupPath, "--force"); err != nil {
		t.Fatalf("backup --force failed: %v", err)
	}

	// delete requires --confirm.
	if _, _, err := runCLI(t, cfgPath, "delete", "tahiti-v2"); err == nil {
		t.Fatal("expected error when deleting without --confirm")
	}
	out, _, err = runCLI(t, cfgPath, "delete", "tahiti-v2", "--confirm")
	if err != nil || !strings.Contains(out, `Deleted project "tahiti-v2"`) {
		t.Fatalf("delete --confirm failed: err=%v out=%q", err, out)
	}
}

func TestCLIBindingIngestAndCrossProjectSearch(t *testing.T) {
	cfgPath, _ := newTestConfigFile(t)

	repoDir := t.TempDir()
	docsDir := filepath.Join(repoDir, "docs")
	if err := os.MkdirAll(docsDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docsDir, "guide.md"), []byte("# Guide\n\nFolio shares memory across Claude Code and Codex.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, _, err := runCLI(t, cfgPath, "init", "bound-proj", "--goal", "Shared repo project"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCLI(t, cfgPath, "init", "other-proj", "--goal", "Another project"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCLI(t, cfgPath, "update", "other-proj", "Codex works great with HTTP MCP", "--kind", "fact", "--key", "codex-http"); err != nil {
		t.Fatal(err)
	}

	// Bind repoDir to bound-proj and chdir into docsDir.
	out, _, err := runCLI(t, cfgPath, "bind", "bound-proj", "--dir", repoDir)
	if err != nil || !strings.Contains(out, `project "bound-proj"`) {
		t.Fatalf("bind failed: err=%v out=%q", err, out)
	}

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(docsDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	// Omitting slug resolves bound-proj via .folio!
	out, _, err = runCLI(t, cfgPath, "brief")
	if err != nil || !strings.Contains(out, "Shared repo project") {
		t.Fatalf("bound brief failed: err=%v out=%q", err, out)
	}
	if _, _, err := runCLI(t, cfgPath, "update", "Use .folio bindings", "--kind", "decision", "--key", "bindings"); err != nil {
		t.Fatalf("bound update failed: %v", err)
	}
	out, _, err = runCLI(t, cfgPath, "history", "decision", "bindings")
	if err != nil || !strings.Contains(out, "v1") {
		t.Fatalf("bound history failed: err=%v out=%q", err, out)
	}

	// Bound ingest of current directory.
	out, _, err = runCLI(t, cfgPath, "ingest", ".", "--pattern", "*.md", "--recursive")
	if err != nil || !strings.Contains(out, "1 new") {
		t.Fatalf("bound ingest failed: err=%v out=%q", err, out)
	}

	// Cross-project search finds matches across both bound-proj (notes) and other-proj (state).
	out, _, err = runCLI(t, cfgPath, "search", "Codex")
	if err != nil || !strings.Contains(out, "bound-proj") || !strings.Contains(out, "other-proj") {
		t.Fatalf("cross-project search failed: err=%v out=%q", err, out)
	}
	outJSON, _, err := runCLI(t, cfgPath, "search", "Codex", "--json")
	if err != nil || !strings.Contains(outJSON, `"project": "*"`) {
		t.Fatalf("cross-project search --json failed: err=%v out=%q", err, outJSON)
	}
}

func TestCLITokenCommands(t *testing.T) {
	cfgPath, _ := newTestConfigFile(t)

	// token create --raw (no save).
	raw, _, err := runCLI(t, cfgPath, "token", "create", "--raw")
	if err != nil {
		t.Fatalf("token create --raw failed: %v", err)
	}
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "folio_") {
		t.Fatalf("unexpected raw token: %q", raw)
	}

	// token hash and hidden token-hash produce identical SHA-256.
	h1, _, err := runCLI(t, cfgPath, "token", "hash", raw)
	if err != nil {
		t.Fatal(err)
	}
	h2, _, err := runCLI(t, cfgPath, "token-hash", raw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(h1) != mcpauth.HashToken(raw) || strings.TrimSpace(h1) != strings.TrimSpace(h2) {
		t.Fatalf("token hash mismatch: h1=%q h2=%q", h1, h2)
	}

	// token create --save requires --name.
	if _, _, err := runCLI(t, cfgPath, "token", "create", "--save"); err == nil {
		t.Fatal("expected error for --save without --name")
	}

	// Save two tokens and list them (table + json).
	if _, _, err := runCLI(t, cfgPath, "token", "create", "--name", "claude-code", "--projects", "tahiti,folio", "--save"); err != nil {
		t.Fatalf("token create --save claude-code failed: %v", err)
	}
	if _, _, err := runCLI(t, cfgPath, "token", "create", "--name", "codex", "--save", "--raw"); err != nil {
		t.Fatalf("token create --save --raw codex failed: %v", err)
	}

	out, _, err := runCLI(t, cfgPath, "token", "list")
	if err != nil || !strings.Contains(out, "claude-code") || !strings.Contains(out, "codex") {
		t.Fatalf("token list failed: err=%v out=%q", err, out)
	}
	outJSON, _, err := runCLI(t, cfgPath, "token", "list", "--json")
	if err != nil || !strings.Contains(outJSON, `"claude-code"`) {
		t.Fatalf("token list --json failed: err=%v out=%q", err, outJSON)
	}

	// Revoke claude-code and verify only codex remains.
	out, _, err = runCLI(t, cfgPath, "token", "revoke", "claude-code")
	if err != nil || !strings.Contains(out, `Revoked token entry "claude-code"`) {
		t.Fatalf("token revoke failed: err=%v out=%q", err, out)
	}
	out, _, err = runCLI(t, cfgPath, "token", "list")
	if err != nil || strings.Contains(out, "claude-code") || !strings.Contains(out, "codex") {
		t.Fatalf("unexpected token list after revoke: err=%v out=%q", err, out)
	}

	if got := describeAuth(nil, false); !strings.Contains(got, "disabled") {
		t.Fatalf("unexpected describeAuth(nil, false): %q", got)
	}
}
