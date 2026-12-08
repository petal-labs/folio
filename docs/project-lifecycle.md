# Project Lifecycle & Operations

This guide covers managing Folio projects end-to-end — from creation and repository bindings to archival, deletion, live backups, token rotation, and running Folio as a background service.

---

## Project Lifecycle

### 1. Creating Projects (`init` vs. auto-create)

You can create projects explicitly from the CLI:

```bash
folio init tahiti --name "Tahiti" --goal "Sandboxed guest runtime for agents" --tag infra,vm
```

Or let any connected MCP client create a project automatically on its first `project_update` call (concurrent auto-creates are serialized safely so the project is only initialized once).

### 2. O(1) Renames (`folio rename`)

Folio decouples a project's human-facing `slug` and display `name` (stored in `_folio_registry`) from its immutable underlying Cortex namespace. Renaming a project updates only the registry pointer and metadata — no decisions, tasks, notes, or logs need to be copied or migrated:

```bash
folio rename tahiti --slug tahiti-v2 --name "Tahiti v2"
```

### 3. Archiving & Unarchiving (`archive` / `unarchive`)

Archive finished or paused projects to keep `folio list`, `project_list`, and cross-project searches focused on active work without deleting history:

```bash
folio archive tahiti-v2
folio list --status archived
folio unarchive tahiti-v2
```

Archived projects remain readable via `folio brief <slug>`, `folio export <slug>`, and `folio search --status all`.

### 4. Permanent Deletion (`folio delete --confirm`)

When you truly want to wipe a project, `folio delete` removes its registry entry along with all underlying Cortex context keys, knowledge collections/documents, conversation threads, and extracted entities:

```bash
folio delete old-prototype --confirm
```

The `--confirm` flag is mandatory to prevent accidental deletion.

### 5. Live WAL-Safe Backups (`folio backup`)

In local SQLite mode (default `~/.folio/data/cortex.db`), `folio backup` executes SQLite's `VACUUM INTO` into an atomic temporary file and moves it into place with `0600` permissions:

```bash
# Default timestamped filename in current directory
folio backup

# Explicit destination (add --force to overwrite an existing file)
folio backup --output ~/backups/folio-$(date +%Y%m%d).db
```

Because `VACUUM INTO` takes a consistent transactional snapshot, **`folio backup` is safe to run while `folio serve` is actively serving agents**. To restore, stop `folio serve` and copy the snapshot back to `~/.folio/data/cortex.db` (removing any stale `-wal`/`-shm` files).

> For hosted PostgreSQL (`cortex.database_url`), use standard `pg_dump`.

---

## Repo-Local `.folio` Bindings

Typing the project slug on every CLI command gets repetitive when you spend all day inside a repository. Run `folio bind <slug>` at your repo root to create a `.folio` file:

```bash
cd ~/src/tahiti
folio bind tahiti
```

This writes `.folio`:

```yaml
project: tahiti
```

(Plain-text single-line `.folio` files with optional `#` comments are also supported.)

From any subdirectory inside the repository, Folio walks upward looking for `.folio` — stopping at the enclosing `.git` root so unrelated parent directories never leak in. Whenever `.folio` is found, you can omit `<slug>`:

```bash
folio brief
folio update "Use vsock for host IPC" --kind decision --key ipc-transport
folio recall "vsock"
folio notes
folio history decision ipc-transport
folio ingest ./docs --pattern "*.md" --recursive
folio export > PROJECT.md
folio tui
```

Passing an explicit `<slug>` always overrides `.folio`.

---

## Bulk Document Ingestion (`folio ingest`)

Seed a project's knowledge base with existing architecture docs, ADRs, or specs without writing a script:

```bash
# Single file
folio ingest tahiti docs/architecture.md

# Recursive directory walk filtered by glob patterns
folio ingest tahiti ./docs --pattern "*.md,*.txt" --recursive
```

How `folio ingest` stays clean and fast:
- **Deterministic keys:** Each file's relative path is normalized into a canonical note key (e.g. `docs/adr/001-storage.md` → `adr-001-storage`).
- **Idempotent hashing:** SHA-256 content hashes are recorded on each note index entry. Re-running `folio ingest` skips unchanged files and updates only modified files (cleanly deleting replaced documents so stale chunks never accumulate).
- **Safe filtering:** Hidden files/directories (`.git`, `.env`, etc.), `node_modules`, `vendor`, `dist`, `build`, `target`, `__pycache__`, binary/non-UTF-8 files, empty files, and files over 2 MiB are skipped automatically.
- **Zero-API-key recall:** Ingested documents are indexed for immediate retrieval via `folio recall`, `folio search`, and `project_recall` even without an embedding provider configured.

---

## Daemon & Operations

### Running in the Background (`launchd` & `systemd`)

Ready-to-use service templates for keeping `folio serve` running across logins/reboots live under [`contrib/`](../contrib/README.md):
- **macOS:** [`contrib/launchd/io.petallabs.folio.plist`](../contrib/launchd/io.petallabs.folio.plist)
- **Linux:** [`contrib/systemd/folio.service`](../contrib/systemd/folio.service)

### Health & Readiness Probes

When running over HTTP or SSE, Folio exposes two unauthenticated probe endpoints on the same listen address:

- `GET /health` — Liveness probe (`200 OK`, `{"status":"ok"}`).
- `GET /ready` — Readiness probe verifying the underlying Cortex storage backend responds within a 2-second timeout (`200 OK` or `503 Service Unavailable`).

### Token Rotation & `SIGHUP` Hot Reload

You can add or revoke static Bearer tokens without restarting `folio serve` or dropping active sessions:

```bash
# Add a new agent token
folio token create --name cursor --save

# Inspect configured tokens (never prints raw secrets)
folio token list

# Revoke a token
folio token revoke old-agent

# Reload authentication config live
kill -HUP $(pgrep folio)
```

If the config file contains a syntax error or unknown YAML field (`KnownFields(true)`), `SIGHUP` logs the error to stderr via `slog` and safely keeps the previous authenticator active.
