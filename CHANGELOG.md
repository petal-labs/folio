# Changelog

All notable changes to Folio are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- Dedicated guides under `docs/`: [CLI Reference](./docs/cli-reference.md), [Project Lifecycle & Operations](./docs/project-lifecycle.md), and [Memory Model, Search & Curation](./docs/memory-and-curation.md).

## [0.1.0] - 2026-12-08

### Added
- **Core MCP server** built on Cortex v2.2.0 (`pkg/cortex` and `pkg/mcpauth`) exposing 5 focused tools (`project_list`, `project_brief`, `project_update`, `project_recall`, `project_forget`), the live `project://{slug}/brief` resource template, and the `load_project` prompt.
- **Zero-API-key local SQLite mode** with automatic lexical recall fallback, upgrading to hybrid vector + full-text search when embeddings are configured.
- **Cross-agent memory & curation:**
  - Near-duplicate key collision hints (`similar_existing_keys`) on new canonical keys.
  - Full note lifecycle (`update` with clean document replacement, `folio notes`, `project_forget(kind="note")`).
  - Pinned decisions, tasks, and facts (`--pinned` / `pinned: true`) sorted first in `project_brief`.
  - Version history inspection (`folio history` and `include_history` on `project_recall`).
  - Cross-project federated search (`folio search` and `project_recall(project="*")` with strict token namespace scoping).
- **CLI & TUI ergonomics:**
  - Interactive Bubble Tea memory inspector (`folio tui [slug]`).
  - Repo-local `.folio` default project bindings (`folio bind <slug>`).
  - Bulk idempotent document/directory ingestion (`folio ingest`).
  - Project lifecycle commands: `folio init`, `folio rename` (O(1)), `folio archive`, `folio unarchive`, `folio delete --confirm`, `folio backup` (WAL-safe live SQLite `VACUUM INTO`), and `folio export`.
  - Token management CLI: `folio token create` (`--save`, `--projects`, `--raw`), `folio token list`, `folio token revoke`, and `folio token hash`.
- **Reliability & operations:**
  - Structured `slog` logging, strict YAML parsing (`KnownFields(true)`), registry concurrency locking, unauthenticated `/health` and `/ready` HTTP probes, and `SIGHUP` live auth hot-reload.
  - Background service templates for macOS (`launchd`) and Linux (`systemd --user`) under `contrib/`.
  - `gofmt` + `golangci-lint` CI workflow and cross-platform CGO release workflow (`linux`, `darwin`, `windows`).
  - Client setup guides in `README.md` for Claude Code, OpenAI Codex CLI, Antigravity, OpenCode, and T3 Code.
