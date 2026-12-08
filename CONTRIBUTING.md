# Contributing to Folio

Thank you for contributing to Folio!

## Prerequisites

- Go 1.25+
- A C compiler (`gcc` / `clang`) for CGO (`mattn/go-sqlite3` and `sqlite-vec`)
- Optional: `golangci-lint` v2 for local linting

## Development Workflow

1. Create a feature branch from an up-to-date `main`:
   ```bash
   git checkout -b feat/short-slug
   ```
2. Always compile and test with CGO enabled and the `sqlite_fts5` build tag:
   ```bash
   make fmt
   make vet
   make test-race
   make build
   ```
3. Run the linter if installed:
   ```bash
   make lint
   ```
4. Use semantic commit messages (e.g., `feat(memory): ...`, `fix(cli): ...`, `docs(readme): ...`).
5. Open a pull request against `main` referencing any related issues (`Closes #<number>`).

## Design Principles

- **Keep the MCP surface tiny:** Folio's core value is exposing **5 obvious tools** instead of dozens of low-level memory primitives. Prefer enriching existing tools (e.g., flags/hints on `project_update`, `project_recall`, `project_brief`) over adding new MCP tools.
- **Use Cortex's public SDK only:** Import `github.com/petal-labs/cortex/v2/pkg/cortex`, `pkg/mcpauth`, and `pkg/types`—never copy or rely on Cortex internals.
- **Zero-API-key baseline:** Features must degrade gracefully in local SQLite mode without requiring an embedding or LLM API key.
