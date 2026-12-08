# CLI Reference

Every Folio capability is available directly from the terminal via the `folio` binary. All commands accept the global flag `-c, --config <path>` (default: `$FOLIO_CONFIG` or `~/.folio/config.yaml`).

> **Tip — Repo-local `.folio` bindings:** Run `folio bind <slug>` inside a repository to create a `.folio` file. Once bound, commands marked with `[slug]` automatically default to that project when `<slug>` is omitted. See [Project Lifecycle & Operations](./project-lifecycle.md#repo-local-folio-bindings).

---

## Command Summary

| Command | Summary |
|---|---|
| `folio serve` | Start the MCP server (Streamable HTTP, stdio, or SSE) |
| `folio init <slug>` | Explicitly create and register a new project |
| `folio bind <slug>` | Write a repo-local `.folio` default project file |
| `folio list` | List registered projects (`active`, `archived`, or `all`) |
| `folio brief [slug]` | Print a project's token-budgeted Markdown (or JSON) brief |
| `folio update [slug] <content>` | Record a `goal`, `decision`, `task`, `fact`, `note`, or `handoff` |
| `folio recall [slug] <query>` | Search canonical state, notes, activity, and entities in one project |
| `folio search <query>` | Search across **all** projects |
| `folio notes [slug]` | List stored long-form notes in a project |
| `folio history [slug] <kind> [key]` | View version history of a canonical item |
| `folio log [slug]` | Show recent cross-agent activity entries |
| `folio forget [slug] <kind> <key>` | Delete a task/fact/note or supersede a decision |
| `folio ingest [slug] <file-or-dir>` | Bulk-ingest Markdown/text files idempotently into notes |
| `folio rename <slug>` | Rename a project's slug and/or display name in O(1) |
| `folio archive [slug]` | Archive a project (hides it from default active lists) |
| `folio unarchive [slug]` | Restore an archived project to active status |
| `folio delete <slug> --confirm` | Permanently delete a project and all underlying data |
| `folio backup [output-path]` | Create a consistent live WAL-safe SQLite snapshot |
| `folio export [slug]` | Export a full Markdown snapshot of a project to stdout |
| `folio tui [slug]` | Launch the interactive terminal memory inspector |
| `folio token create` | Generate a random Bearer token and optionally save its SHA-256 hash |
| `folio token list` | List configured static Bearer token entries (redacted) |
| `folio token revoke <name>` | Remove a named static Bearer token entry from config |
| `folio token hash <raw-token>` | Compute a SHA-256 hex digest for manual config entries |

---

## Server

### `folio serve`

Start the Folio MCP server.

```bash
folio serve [flags]
```

| Flag | Default | Description |
|---|---|---|
| `--transport` | `http` | MCP transport: `http` (Streamable HTTP), `stdio`, or `sse` |
| `--host` | `127.0.0.1` | Bind host for HTTP/SSE transport |
| `--port` | `9820` | Listen port for HTTP/SSE transport |
| `--endpoint` | `/mcp` | HTTP path for Streamable HTTP transport |
| `--stateless` | `false` | Run Streamable HTTP without server-side session state |
| `--tls-cert` | `""` | Path to TLS certificate file for HTTPS |
| `--tls-key` | `""` | Path to TLS private key file for HTTPS |

HTTP mode also exposes unauthenticated `GET /health` and `GET /ready` endpoints, and reloads authentication configuration live on `SIGHUP`. See [Project Lifecycle & Operations](./project-lifecycle.md#daemon--operations).

---

## Project Management & Lifecycle

### `folio init <slug>`

Create and register a new project explicitly (projects are also auto-created on first `update` or `ingest`).

```bash
folio init tahiti --name "Tahiti" --goal "Sandboxed guest runtime for agents" --tag infra,vm
```

| Flag | Default | Description |
|---|---|---|
| `--name` | `<slug>` | Display name |
| `--goal` | `""` | Initial project goal |
| `--tag` | `[]` | Comma-separated or repeated tags |
| `--agent` | `cli` | Attribution label |

### `folio bind <slug>`

Bind the current directory (or `--dir`) to a default Folio project by writing `.folio`.

```bash
folio bind tahiti
folio bind tahiti --dir ~/src/tahiti
```

| Flag | Default | Description |
|---|---|---|
| `--dir` | current working directory | Directory in which to write `.folio` |

### `folio list`

List registered projects sorted by last updated time.

```bash
folio list
folio list --status archived
folio list --status all --json
```

| Flag | Default | Description |
|---|---|---|
| `--status` | `active` | Filter by status: `active`, `archived`, or `all` |
| `--json` | `false` | Output JSON |

### `folio rename <slug>`

Rename a project's slug and/or display name in O(1) without moving underlying Cortex data. At least one of `--slug` or `--name` is required.

```bash
folio rename tahiti --slug tahiti-v2 --name "Tahiti v2"
```

| Flag | Default | Description |
|---|---|---|
| `--slug` | `""` | New project slug |
| `--name` | `""` | New display name |
| `--agent` | `cli` | Attribution label |

### `folio archive [slug]` / `folio unarchive [slug]`

Hide a completed or paused project from default active lists, or restore it later.

```bash
folio archive tahiti
folio unarchive tahiti
```

| Flag | Default | Description |
|---|---|---|
| `--agent` | `cli` | Attribution label |

### `folio delete <slug> --confirm`

Permanently remove a project's registry entry and all underlying Cortex context keys, knowledge collections, conversation threads, and entities. Requires `--confirm` as a safety guard.

```bash
folio delete old-prototype --confirm
folio delete old-prototype --confirm --json
```

| Flag | Default | Description |
|---|---|---|
| `--confirm` | `false` | **Required** safety confirmation |
| `--json` | `false` | Output JSON deletion counts |

### `folio backup [output-path]`

Create a consistent, point-in-time WAL-safe SQLite snapshot via `VACUUM INTO` (safe to run while `folio serve` is active).

```bash
folio backup
folio backup --output ~/backups/folio.db
folio backup -o ~/backups/folio.db --force
```

| Flag | Default | Description |
|---|---|---|
| `-o, --output` | `folio-backup-YYYYMMDD-HHMMSS.db` | Destination path for the SQLite snapshot |
| `--force` | `false` | Overwrite destination file if it already exists |

### `folio export [slug]`

Export a full Markdown snapshot of a project (including completed tasks and recent activity) to stdout.

```bash
folio export tahiti > PROJECT.md
```

---

## Memory Reading, Updating & Searching

### `folio brief [slug]`

Print a project's live brief (goal, pinned & active decisions, open tasks, facts, recent cross-agent activity, and entities).

```bash
folio brief tahiti
folio brief --include-done --recent 20 --json
```

| Flag | Default | Description |
|---|---|---|
| `--recent` | `10` | Number of recent activity entries to include (max 30) |
| `--include-done` | `false` | Include completed tasks |
| `--json` | `false` | Output JSON |

### `folio update [slug] <content>`

Record or update shared project state.

```bash
folio update tahiti "Use SQLite WAL locally" \
  --kind decision \
  --key storage-backend \
  --rationale "Zero external dependencies" \
  --pinned \
  --agent cli

# Using a repo-local .folio binding (slug omitted):
folio update "Wire vsock proxy" --kind task --key vsock-proxy --status in_progress --owner codex
```

| Flag | Default | Description |
|---|---|---|
| `--kind` | `note` | `goal`, `decision`, `task`, `fact`, `note`, or `handoff` |
| `--key` | auto-derived | Stable canonical key slug (reusing updates in place) |
| `--rationale` | `""` | Decision rationale (`kind=decision`) |
| `--status` | kind default | Task (`open`, `in_progress`, `done`, `blocked`), decision (`active`, `superseded`), or goal (`active`, `archived`) |
| `--title` | `""` | Display name (`goal`), document title (`note`), or concise title (`task`) |
| `--owner` | `""` | Task owner (`kind=task`) |
| `--category` | `""` | Fact category (`kind=fact`) |
| `--pinned` | `false` | Pin this decision, task, or fact at the top of `project_brief` |
| `--agent` | `cli` | Attribution label |

### `folio recall [slug] <query>`

Federated search across one project's canonical state, notes, activity log, and entities.

```bash
folio recall tahiti "storage"
folio recall tahiti "storage" --source state,notes --include-history --limit 10
```

| Flag | Default | Description |
|---|---|---|
| `--limit` | `8` | Maximum results per category (max 25) |
| `--source` | all | Comma-separated subset of `state`, `notes`, `activity`, `entities` |
| `--include-history` | `false` | Attach version history to matching canonical state items |

### `folio search <query>`

Search across **all** projects matching `--status` and tag every hit with its originating project slug.

```bash
folio search "Bearer token"
folio search "SQLite" --status all --source state,notes --json
```

| Flag | Default | Description |
|---|---|---|
| `--limit` | `8` | Maximum results per category (max 25) |
| `--source` | all | Comma-separated subset of `state`, `notes`, `activity`, `entities` |
| `--status` | `active` | Project status filter: `active`, `archived`, or `all` |
| `--include-history` | `false` | Attach version history to matching canonical state items |
| `--json` | `false` | Output JSON |

### `folio notes [slug]`

List all stored notes in a project with key, version, timestamp, author, and title.

```bash
folio notes tahiti
folio notes --json
```

| Flag | Default | Description |
|---|---|---|
| `--json` | `false` | Output JSON |

### `folio history [slug] <kind> [key]`

View the version history (previous values, operations, timestamps, and agents) of a canonical item (`goal`, `decision`, `task`, `fact`, or `note`).

```bash
folio history tahiti decision storage-backend
folio history tahiti goal --limit 10 --json

# With .folio binding:
folio history decision storage-backend
```

| Flag | Default | Description |
|---|---|---|
| `--limit` | `20` | Maximum versions to display |
| `--json` | `false` | Output JSON |

### `folio log [slug]`

Show recent cross-agent activity for a project.

```bash
folio log tahiti --limit 30
```

| Flag | Default | Description |
|---|---|---|
| `--limit` | `20` | Maximum entries to display |

### `folio forget [slug] <kind> <key>`

Delete a `task`, `fact`, or `note`, or mark a `decision` as `superseded` (unless `--hard-delete` is set).

```bash
folio forget tahiti decision old-choice --reason "Replaced by storage-backend"
folio forget tahiti note stale-spec
folio forget tahiti decision mistake --hard-delete
```

| Flag | Default | Description |
|---|---|---|
| `--reason` | `""` | Optional reason recorded in the project activity log |
| `--hard-delete` | `false` | Permanently delete a decision instead of marking it `superseded` |
| `--agent` | `cli` | Attribution label |

### `folio ingest [slug] <file-or-dir>`

Bulk-ingest UTF-8 text and Markdown files into a project's searchable notes store. Uses SHA-256 content hashes so unchanged files are skipped on re-runs and modified files are cleanly replaced.

```bash
folio ingest tahiti docs/architecture.md
folio ingest tahiti ./docs --pattern "*.md,*.txt" --recursive
folio ingest ./docs --pattern "*.md" -r --json
```

| Flag | Default | Description |
|---|---|---|
| `--pattern` | all text files | Comma-separated filename glob patterns when walking a directory (e.g. `"*.md,*.txt"`) |
| `-r, --recursive` | `false` | Walk subdirectories recursively (skips hidden directories, `node_modules`, `vendor`, `dist`, `build`, `target`, `__pycache__`) |
| `--agent` | `cli` | Attribution label |
| `--json` | `false` | Output JSON summary |

---

## Interactive Inspector

### `folio tui [slug]`

Launch the terminal UI for inspecting and curating projects, decisions, tasks, facts, notes, and cross-agent activity. If `[slug]` is omitted, Folio uses `.folio` if present or opens the Projects tab.

See [Memory Model & Curation Guide](./memory-and-curation.md#interactive-tui-folio-tui) for full keybindings.

---

## Token Management

### `folio token create`

Generate a cryptographically random Bearer token (`folio_...`) and its SHA-256 hash.

```bash
folio token create --name claude-code --save
folio token create --name research-bot --projects tahiti,folio --save
export FOLIO_AUTH_TOKEN="$(folio token create --raw)"
```

| Flag | Default | Description |
|---|---|---|
| `--name` | `""` | Caller/agent label (required with `--save`) |
| `--projects` | unscoped (`*`) | Comma-separated list of allowed project slugs |
| `--bytes` | `32` | Random byte length before base64url encoding (min 16) |
| `--save` | `false` | Atomically save the SHA-256 hash entry to config (`0600`, never writes raw token) |
| `--raw` | `false` | Print only the raw token to stdout |

### `folio token list`

List configured static Bearer token entries (showing name, source/hash prefix, and project scope — never raw secrets).

```bash
folio token list
folio token list --json
```

### `folio token revoke <name>`

Atomically remove a named static Bearer token entry from Folio's config file. Send `SIGHUP` to a running `folio serve` process to apply immediately.

```bash
folio token revoke research-bot
kill -HUP $(pgrep folio)
```

### `folio token hash <raw-token>`

Compute the SHA-256 hex digest of an existing secret for manual `token_sha256` entries.
