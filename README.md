# Folio

**Portable, cross-LLM Project memory over MCP — built on [Cortex](https://github.com/petal-labs/cortex).**

Most LLM products either lack the concept of Projects or silo them inside one vendor. Switching between Claude Code, Codex, Antigravity, or fresh chat threads turns you into copy-paste middleware.

Folio is a single-binary Go MCP server that turns Cortex namespaces into shared **Projects** behind **5 focused MCP tools**. Any connected agent can load a compact project brief, recall past decisions and notes, and publish updates that are immediately visible to every other agent.

---

## Features

- **5 focused MCP tools** — `project_list`, `project_brief`, `project_update`, `project_recall`, and `project_forget` (plus a live `project://{slug}/brief` MCP resource and `load_project` prompt)
- **Canonical state vs. supporting notes** — decisions, tasks, and pinned facts update in place with optimistic locking, version history (`folio history` / `include_history`), pinned items (`--pinned`), and near-duplicate key hints (`similar_existing_keys`)
- **Full project lifecycle & repo ergonomics** — auto-creating projects, O(1) `rename`, `archive`/`unarchive`, `delete --confirm`, live WAL-safe SQLite `backup`, repo-local `.folio` bindings (`folio bind`), bulk idempotent `folio ingest`, and cross-project `folio search` / `project_recall(project="*")`
- **Interactive terminal inspector (`folio tui`)** — browse projects, pin/supersede decisions, cycle task statuses, preview notes, and inspect cross-agent activity in a lightweight Bubble Tea UI
- **Zero API keys required to start** — local SQLite + FTS5 full-text search works out of the box; optionally configure embeddings, summarization, entity extraction, or PostgreSQL + pgvector
- **Production-ready MCP daemon** — Streamable HTTP (`/mcp`), SSE, and stdio transports via Cortex's [`pkg/mcpauth`](https://github.com/petal-labs/cortex), `/health` & `/ready` probes, `SIGHUP` live token hot-reload, and `launchd`/`systemd` templates in [`contrib/`](./contrib/README.md)

---

## Build & Install

Download a prebuilt binary for Linux, macOS, or Windows from [GitHub Releases](https://github.com/petal-labs/folio/releases), or build from source (requires Go 1.25+ and CGO for SQLite + FTS5):

```bash
git clone https://github.com/petal-labs/folio.git
cd folio
make build
# or: CGO_ENABLED=1 go build -tags sqlite_fts5 -o folio ./cmd/folio
```

---

## Quick Start

Running a single local Streamable HTTP daemon lets multiple agents (Claude Code, Codex, Antigravity, OpenCode, T3 Code) share one local SQLite database cleanly without cross-process lock contention.

### 1. Create a token for each agent

```bash
./folio token create --name claude-code --save
./folio token create --name codex --save
./folio token create --name antigravity --save
./folio token create --name opencode --save
./folio token create --name t3code --save

# Optionally restrict a token to specific projects:
./folio token create --name research-bot --projects tahiti,folio --save
```

Each command prints a **raw token** (`folio_...`) once and writes **only its SHA-256 hash** (`token_sha256`) under that `name` in `~/.folio/config.yaml`:

```yaml
auth:
  enabled: true
  tokens:
    enabled: true
    entries:
      - name: claude-code
        token_sha256: "<64-char-hex-hash>"
      - name: codex
        token_sha256: "<64-char-hex-hash>"
      - name: antigravity
        token_sha256: "<64-char-hex-hash>"
      - name: opencode
        token_sha256: "<64-char-hex-hash>"
      - name: t3code
        token_sha256: "<64-char-hex-hash>"
```

When a client sends `Authorization: Bearer folio_...`, Folio hashes the incoming token, matches it against `token_sha256` in `~/.folio/config.yaml`, and automatically attributes every update to that entry's `name` (`claude-code`, `codex`, `antigravity`, `opencode`, `t3code`)—even when the model omits the `agent` parameter.

### 2. Start Folio

No environment variables are needed on the server when using `--save`:

```bash
./folio serve
# Folio MCP server listening on http://127.0.0.1:9820/mcp (transport=http, auth=static-bearer)
```

> **Alternative (env-var auth):** If you prefer not to store hashes in `~/.folio/config.yaml`, you can run a single shared token via `export FOLIO_AUTH_TOKEN="$(./folio token create --raw)" && ./folio serve`, or use `token_env` instead of `token_sha256` in `auth.tokens.entries` (see [config.example.yaml](./config.example.yaml)).

---

## Connecting Clients

Pass each client its **raw token** (`folio_...`) printed by `folio token create` — **not** the SHA-256 hash.

### Claude Code

```bash
claude mcp add --transport http folio http://127.0.0.1:9820/mcp \
  --header "Authorization: Bearer folio_YOUR_CLAUDE_CODE_TOKEN"
```

### OpenAI Codex CLI (`~/.codex/config.toml`)

Codex reads bearer tokens from a local shell environment variable rather than inline in `config.toml`. Export the raw token generated for `codex` in your shell profile (`~/.zshrc` / `~/.bashrc`):

```bash
export FOLIO_TOKEN_CODEX="folio_YOUR_CODEX_TOKEN"
```

Then add Folio to `~/.codex/config.toml` (Folio still validates the incoming token against `token_sha256` in `~/.folio/config.yaml`):

```toml
[mcp_servers.folio]
url = "http://127.0.0.1:9820/mcp"
bearer_token_env_var = "FOLIO_TOKEN_CODEX"
```

### Antigravity

Add Folio to your MCP server configuration pointing at the Streamable HTTP endpoint:

```json
{
  "mcpServers": {
    "folio": {
      "url": "http://127.0.0.1:9820/mcp",
      "headers": {
        "Authorization": "Bearer folio_YOUR_ANTIGRAVITY_TOKEN"
      }
    }
  }
}
```

### OpenCode (`~/.config/opencode/opencode.json`)

Add Folio under the `mcp` key in your global `~/.config/opencode/opencode.json` (or a project-root `opencode.json`). Set `"oauth": false` so OpenCode authenticates with the static Bearer token instead of attempting OAuth discovery:

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "folio": {
      "type": "remote",
      "url": "http://127.0.0.1:9820/mcp",
      "oauth": false,
      "headers": {
        "Authorization": "Bearer folio_YOUR_OPENCODE_TOKEN"
      }
    }
  }
}
```

If you prefer keeping the token out of `opencode.json` (for example in a committed repo config), OpenCode supports `{env:VAR}` substitution (not `${VAR}`):

```json
"Authorization": "Bearer {env:FOLIO_TOKEN_OPENCODE}"
```

Restart OpenCode and verify the connection with `opencode mcp list`.

### T3 Code (`~/.t3/userdata/settings.json`)

T3 Code lets you configure Folio once and share it across supported providers (Claude, Codex, OpenCode, Antigravity, Grok Build, Kiro).

Export the raw token in your shell profile (`~/.zshrc` / `~/.bashrc`; on macOS and Linux, T3 Code loads login shell variables for the desktop app too):

```bash
export FOLIO_TOKEN_T3CODE="folio_YOUR_T3CODE_TOKEN"
```

Then add `folio` under `mcpServers` in `~/.t3/userdata/settings.json` (or ask a T3 Code agent in chat to configure the `folio` HTTP MCP server using `FOLIO_TOKEN_T3CODE`):

```json
{
  "mcpServers": {
    "folio": {
      "enabled": true,
      "transport": {
        "type": "http",
        "url": "http://127.0.0.1:9820/mcp",
        "headers": [
          {
            "name": "Authorization",
            "value": "Bearer ${FOLIO_TOKEN_T3CODE}",
            "sensitive": false
          }
        ]
      }
    }
  }
}
```

Start a new thread (or run **Restart agent session** from `Cmd/Ctrl+K`) to pick up the change.

> **Note on T3 Code MCP injection:** T3 Code injects its shared `mcpServers` *on top of* each provider's own MCP config (`~/.claude.json`, `~/.codex/config.toml`, `~/.config/opencode/opencode.json`, etc.). To avoid duplicate `folio` entries, configure Folio in **either** T3 Code **or** the individual agents' configs—not both. Configuring it centrally in T3 Code is the fastest setup (updates are attributed to `t3code` unless the model passes `agent` explicitly), while configuring each agent individually preserves distinct per-agent provenance (`claude-code`, `codex`, `opencode`, `antigravity`).

### Recommended Agent Instruction Snippet

Drop this into each client's system/user instructions (`CLAUDE.md`, `AGENTS.md`, or custom instructions):

```markdown
You have shared Project memory via the `folio` MCP server.
- At the start of work on a project, call `project_brief(project)`.
- Before assuming prior context or decisions, call `project_recall(project, query)`.
- Whenever a decision is made or changed, a task changes status, or you finish a session, call `project_update(project, kind, ...)`.
- Reuse existing canonical keys when updating decisions, tasks, or facts; use `kind="note"` for long writeups and `kind="handoff"` when wrapping up.
```

---

## MCP Surface

### Tools (5)

| Tool | Purpose |
|---|---|
| `project_list` | Discover projects (`slug`, `name`, `goal`, `status`, `updated_at`, `updated_by`) |
| `project_brief` | Fetch a compact, token-budgeted snapshot (goal, pinned & active decisions, open tasks, facts, recent cross-agent log, top entities, and rendered Markdown) |
| `project_update` | Record `goal`, `decision`, `task`, `fact`, `note`, or `handoff` (auto-creates projects; supports `pinned`, optimistic locking via `expected_version`, clean note replacement, and `similar_existing_keys` hints) |
| `project_recall` | Parallel search across canonical state, knowledge notes, activity log, and entities; pass `project="*"` (or omit `project`) for cross-project search and `include_history: true` to attach prior revisions |
| `project_forget` | Delete a stale `task`, `fact`, or `note`, or mark a `decision` as `superseded` (or `hard_delete: true`) |

### Resource & Prompt

- **Resource template:** `project://{slug}/brief` (`text/markdown`) — attach a live project brief directly in clients that support MCP resources.
- **Prompt:** `load_project(project)` — injects the live brief along with cross-agent update hygiene rules.

---

## CLI & TUI Quick Reference

Inspect, curate, ingest, search, or back up projects directly from your terminal (see [docs/cli-reference.md](./docs/cli-reference.md) for every flag and option):

```bash
# Project setup & repo-local .folio binding (lets you omit <slug> inside a repo)
folio init tahiti --name "Tahiti" --goal "Sandboxed guest runtime for agents"
folio bind tahiti
folio list --status all

# Memory inspection, updates, history & cross-project search
folio brief tahiti
folio update tahiti "Use Streamable HTTP" --kind decision --key transport --pinned --rationale "Works across local & remote clients"
folio recall tahiti "transport" --include-history
folio search "Streamable HTTP"
folio notes tahiti
folio history tahiti decision transport
folio log tahiti --limit 20
folio forget tahiti task old-task --reason "No longer needed"

# Bulk document ingestion & interactive TUI inspector
folio ingest tahiti ./docs --pattern "*.md" --recursive
folio tui tahiti

# Project lifecycle & operations
folio rename tahiti --slug tahiti-v2 --name "Tahiti v2"
folio archive tahiti-v2
folio unarchive tahiti-v2
folio backup --output ~/backups/folio.db
folio export tahiti-v2 > PROJECT.md
folio delete old-prototype --confirm

# Token management (send SIGHUP to reload a running `folio serve` live)
folio token create --name claude-code --save
folio token list
folio token revoke old-agent
folio token hash "my-raw-secret"
```

---

## Documentation

- **[CLI Reference](./docs/cli-reference.md)** — Complete command-by-command reference, flags, JSON output modes, and `.folio` binding behavior.
- **[Project Lifecycle & Operations](./docs/project-lifecycle.md)** — Creating, renaming, archiving, deleting, WAL-safe SQLite backups, repo-local `.folio` bindings, bulk `folio ingest`, `/health` & `/ready` probes, and `SIGHUP` token rotation.
- **[Memory Model, Search & Curation](./docs/memory-and-curation.md)** — Canonical state vs. notes vs. activity logs, pinned items, near-duplicate key hints, version history, cross-project search, and the interactive `folio tui` keybindings.
- **[Running as a Background Service](./contrib/README.md)** — macOS `launchd` and Linux `systemd --user` templates.
- **[Contributing](./CONTRIBUTING.md)** · **[Security](./SECURITY.md)** · **[Changelog](./CHANGELOG.md)**

---

## Optional: Upgrades When Ready

- **Hybrid semantic search:** Add `cortex.embedding` (`openai`, `voyageai`, or local `ollama`) in `~/.folio/config.yaml` and `project_recall` automatically switches from FTS5 `text` search to `hybrid` (vector + full-text RRF).
- **Hosted / multi-machine sharing:** Set `cortex.database_url` to a PostgreSQL + `pgvector` URL, bind `--host 0.0.0.0`, and enable TLS or place behind Caddy/Tailscale.
- **OAuth 2.1 (for web LLM connectors):** Enable `auth.oauth2` in `~/.folio/config.yaml` (full RFC 9728 / JWKS / introspection support via Cortex's `pkg/mcpauth`).

---

## License

MIT
