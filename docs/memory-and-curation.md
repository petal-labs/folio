# Memory Model, Search & Curation

Folio gives every connected agent a shared, structured view of a project — separating **authoritative current state** from **long-form notes** and **chronological activity**.

---

## How Folio Structures Project Memory

| Layer | Examples | Mutability | Where It Appears |
|---|---|---|---|
| **Canonical State** | `goal`, `decision`, `task`, `fact` | Updated in place by stable `key`, with optimistic concurrency (`expected_version`) and full version history | `project_brief`, `project_recall` (`canonical_state`), `folio history`, `folio tui` |
| **Long-Form Notes** | Specs, ADRs, research writeups, ingested docs (`kind="note"`) | Indexed by canonical `key`; updating replaces the previous document cleanly | `project_recall` (`notes`), `folio notes`, `folio tui` |
| **Activity Log** | Automatic audit entries + explicit session `handoff` summaries | Append-only per-project log with agent provenance | `project_brief` (recent N), `folio log`, `project_recall` (`activity`), `folio tui` |
| **Entities** | People, services, components (when entity extraction is enabled) | Automatically maintained by Cortex | `project_brief`, `project_recall` (`entities`) |

---

## Memory Hygiene & Curation Features

### Near-Duplicate Key Collision Hints

When an agent creates a *new* canonical `decision`, `task`, or `fact` key that closely resembles an existing active key (via token Jaccard similarity and prefix overlap), `project_update` returns a `similar_existing_keys` hint list containing the matching keys, summaries, versions, and authors — helping agents merge or update existing keys instead of fracturing state across synonyms like `storage-backend` vs. `storage-engine`.

### Pinned Items

`project_brief` caps each section (decisions, tasks, facts) at 25 items to keep session openers token-budgeted. Marking critical invariants with `pinned: true` (or `--pinned` on `folio update`, or pressing `p` in `folio tui`):
- Sorts pinned entries to the top of `project_brief` before truncation so they are never pushed out as a project grows.
- Renders a `[pinned]` badge in brief Markdown.
- Automatically preserves `pinned: true` across subsequent updates to the same key unless explicitly set to `false`.

### Full Note Lifecycle

Long-form notes support full CRUD by canonical key:
- **Create / Replace:** `project_update(kind="note", key="arch-spec", title="...", content="...")` ingests the new document and automatically deletes the replaced document so stale chunks never pollute recall.
- **List:** `folio notes [slug]` lists stored notes with keys, versions, timestamps, authors, and titles.
- **Forget:** `project_forget(project, kind="note", key="arch-spec")` or `folio forget <slug> note arch-spec` deletes both the Cortex document and its index entry.

### Version History (`folio history` & `include_history`)

Every update to a project's `goal`, `decision`, `task`, `fact`, or `note` preserves prior revisions in Cortex's context history:

```bash
# Inspect full version history from the CLI
folio history tahiti decision storage-backend

# Attach version history to matching canonical hits during recall
folio recall tahiti "storage" --include-history
```

Over MCP, agents can pass `include_history: true` to `project_recall` to inspect how and why a decision evolved across agents.

### Cross-Project Search (`folio search` & `project_recall`)

Search across every active project in one call without switching contexts:

```bash
# CLI cross-project search
folio search "Bearer token"
folio search "pgvector" --status all --source state,notes
```

Over MCP, agents can pass `project: "*"` (or omit `project`) to `project_recall(query=...)`. Every returned hit includes a `project` field identifying its source project. If the caller is authenticated with a project-scoped Bearer token (`--projects tahiti,folio`), cross-project search strictly filters results to only that token's authorized projects.

---

## Interactive TUI (`folio tui`)

For fast human review and curation without typing repetitive CLI flags, launch the Bubble Tea inspector:

```bash
# Open a specific project (or omit slug to use .folio / pick from the Projects tab)
folio tui tahiti
```

### Views (Tabs)

1. **`1:Projects`** — Browse active and archived projects, press `Enter` to inspect a project, or `a` to archive/unarchive.
2. **`2:Decisions`** — Inspect the project goal and active canonical decisions with rationale, version, and author; pin or supersede inline.
3. **`3:Tasks`** — Track tasks across `open`, `in_progress`, `blocked`, and `done`; cycle statuses, pin, or delete inline.
4. **`4:Facts/Notes`** — Browse facts and stored notes with a live note-body preview pane when a note is selected.
5. **`5:Activity`** — Review the cross-agent chronological log (`[claude-code]`, `[codex]`, `[opencode]`, `[t3code]`, `[cli]`, `[tui]`).

### Keybindings

| Key | Scope | Action |
|---|---|---|
| `1`–`5` | Global | Jump directly to a tab |
| `Tab` / `Shift+Tab` | Global | Next / previous tab |
| `↑`/`k` and `↓`/`j` | Global | Move selection up / down |
| `r` | Global | Reload live data from storage |
| `q` / `Ctrl+C` | Global | Quit |
| `Enter` | Projects | Open selected project in Decisions view |
| `a` | Projects | Toggle archive / unarchive on selected project |
| `p` | Decisions, Tasks, Facts | Toggle `[pinned]` status |
| `Space` / `t` | Tasks | Cycle task status (`open` → `in_progress` → `done` → `open`) |
| `x` / `d` | Decisions, Tasks, Facts/Notes | Supersede decision or delete task/fact/note |
