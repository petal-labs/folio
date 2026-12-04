# Folio

**Portable, cross-LLM Project memory over MCP — built on [Cortex](https://github.com/petal-labs/cortex).**

Most LLM products either lack the concept of Projects or silo them inside one vendor. Switching between Claude Code, Codex, Antigravity, or fresh chat threads turns you into copy-paste middleware.

Folio is a single-binary Go MCP server that turns Cortex namespaces into shared **Projects** behind **5 focused MCP tools**. Any connected agent can load a compact project brief, recall past decisions and notes, and publish updates that are immediately visible to every other agent.

---

## Features

- **5 focused MCP tools** — `project_list`, `project_brief`, `project_update`, `project_recall`, and `project_forget` (plus a live `project://{slug}/brief` MCP resource and `load_project` prompt)
- **Canonical state vs. supporting notes** — decisions, tasks, and pinned facts update in place (with optimistic locking and version history) instead of turning semantic search into a contradictory swamp
- **Auto-creating projects & O(1) renames** — agents can create projects on first write, and `folio rename` updates a project's slug or display name without migrating underlying Cortex data
- **Zero API keys required to start** — local SQLite + FTS5 full-text search works out of the box; optionally configure embeddings, summarization, entity extraction, or PostgreSQL + pgvector
- **Streamable HTTP, stdio, and SSE** — powered by Cortex's public [`pkg/mcpauth`](https://github.com/petal-labs/cortex) for static Bearer token auth (with per-agent provenance and optional project scoping) and drop-in OAuth 2.1 when needed

---

## Build & Install

Requires Go 1.25+ and CGO enabled (for SQLite + FTS5):

```bash
git clone https://github.com/petal-labs/folio.git
cd folio
make build
# or: CGO_ENABLED=1 go build -tags sqlite_fts5 -o folio ./cmd/folio
```

---

## Quick Start (Local Daemon + Static Bearer Token)

Running a single local Streamable HTTP daemon lets multiple agents (Claude Code, Codex, Antigravity) share one local SQLite database cleanly without cross-process lock contention:

```bash
export FOLIO_AUTH_TOKEN="$(./folio token create --raw)"
./folio serve
# Folio MCP server listening on http://127.0.0.1:9820/mcp (transport=http, auth=static-bearer)
```

### Per-Agent Named Tokens (Recommended for Automatic Provenance)

Generate a dedicated token for each agent and save its SHA-256 digest directly into `~/.folio/config.yaml` (the raw token is printed once and never written to disk). Folio automatically attributes every update to the token's `name` (`claude-code`, `codex`, `antigravity`) even when the model omits the `agent` parameter:

```bash
./folio token create --name claude-code --save
./folio token create --name codex --save
./folio token create --name antigravity --save

# Optionally scope a token to specific projects:
./folio token create --name research-bot --projects tahiti,folio --save
```

Or configure tokens manually in `~/.folio/config.yaml` via `token_env` or `token_sha256`:

```yaml
cortex:
  data_dir: ~/.folio/data

server:
  transport: http
  host: 127.0.0.1
  port: 9820
  endpoint: /mcp

auth:
  enabled: true
  tokens:
    enabled: true
    env_var: FOLIO_AUTH_TOKEN   # optional root token
    entries:
      - name: claude-code
        token_env: FOLIO_TOKEN_CLAUDE
      - name: codex
        token_env: FOLIO_TOKEN_CODEX
      - name: antigravity
        token_env: FOLIO_TOKEN_ANTIGRAVITY
      # Optional: restrict a token to specific projects:
      # - name: research-bot
      #   token_sha256: "<output of folio token hash>"
      #   namespaces: ["tahiti", "folio"]
```

---

## Connecting Clients

### Claude Code

```bash
claude mcp add --transport http folio http://127.0.0.1:9820/mcp \
  --header "Authorization: Bearer ${FOLIO_TOKEN_CLAUDE}"
```

### OpenAI Codex CLI (`~/.codex/config.toml`)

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
        "Authorization": "Bearer YOUR_ANTIGRAVITY_TOKEN"
      }
    }
  }
}
```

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
| `project_brief` | Fetch a compact, token-budgeted snapshot (goal, active decisions, open tasks, pinned facts, recent cross-agent log, top entities, and rendered Markdown) |
| `project_update` | Record `goal`, `decision`, `task`, `fact`, `note`, or `handoff` (auto-creates unknown projects; supports optimistic locking via `expected_version`) |
| `project_recall` | Parallel search across canonical state, knowledge notes, activity log, and entities — separating authoritative truth from supporting history |
| `project_forget` | Delete a stale `task`/`fact` or mark a `decision` as `superseded` (preserving history while keeping `project_brief` crisp) |

### Resource & Prompt

- **Resource template:** `project://{slug}/brief` (`text/markdown`) — attach a live project brief directly in clients that support MCP resources.
- **Prompt:** `load_project(project)` — injects the live brief along with cross-agent update hygiene rules.

---

## CLI Reference

Inspect, edit, rename, or export projects directly from your terminal:

```bash
folio init tahiti --name "Tahiti" --goal "Sandboxed guest runtime for agents"
folio list
folio brief tahiti
folio log tahiti --limit 20
folio update tahiti "Use Streamable HTTP" --kind decision --key transport --rationale "Works across local & remote clients"
folio recall tahiti "transport"
folio forget tahiti task old-task --reason "No longer needed"
folio rename tahiti --slug tahiti-v2 --name "Tahiti v2"
folio export tahiti-v2 > PROJECT.md
folio token create --name claude-code --save
folio token hash "my-raw-secret"
```

---

## Optional: Upgrades When Ready

- **Hybrid semantic search:** Add `cortex.embedding` (`openai`, `voyageai`, or local `ollama`) in `~/.folio/config.yaml` and `project_recall` automatically switches from FTS5 `text` search to `hybrid` (vector + full-text RRF).
- **Hosted / multi-machine sharing:** Set `cortex.database_url` to a PostgreSQL + `pgvector` URL, bind `--host 0.0.0.0`, and enable TLS or place behind Caddy/Tailscale.
- **OAuth 2.1 (for web LLM connectors):** Enable `auth.oauth2` in `~/.folio/config.yaml` (full RFC 9728 / JWKS / introspection support via Cortex's `pkg/mcpauth`).

---

## License

MIT
