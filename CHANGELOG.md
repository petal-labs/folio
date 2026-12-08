# Changelog

All notable changes to Folio are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- `folio token create` and `folio token hash` CLI commands with `--save`, `--projects`, and `--raw` flags.
- Client connection guides in `README.md` for Claude Code, OpenAI Codex CLI, Antigravity, OpenCode, and T3 Code.
- Cross-platform GitHub Actions release workflow (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`).
- `gofmt` check and `golangci-lint` CI job with `.golangci.yml`.
- Background daemon templates for macOS (`launchd`) and Linux (`systemd --user`) under `contrib/`.

## [0.1.0] - 2026-12-03

### Added
- Initial release of Folio built on Cortex v2.2.0 (`pkg/cortex` and `pkg/mcpauth`).
- 5-tool MCP surface: `project_list`, `project_brief`, `project_update`, `project_recall`, `project_forget`.
- Live `project://{slug}/brief` MCP resource template and `load_project` prompt.
- Auto-creating projects and O(1) project renaming via decoupled registry namespace mapping.
- Zero-API-key local SQLite mode with automatic lexical fallback, upgrading to hybrid search when embeddings are configured.
- Streamable HTTP (`/mcp`), SSE, and stdio transports with static Bearer token and OAuth 2.1 support.
