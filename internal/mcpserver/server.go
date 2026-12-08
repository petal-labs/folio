// Package mcpserver exposes Folio's 5-tool Project memory surface over MCP
// (stdio, Streamable HTTP, and SSE) with authentication via Cortex's pkg/mcpauth.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/petal-labs/cortex/v2/pkg/mcpauth"

	"github.com/petal-labs/folio/internal/project"
)

// Config configures the Folio MCP server.
type Config struct {
	Name    string
	Version string
	Logger  *slog.Logger
}

// Server wraps an mcp-go MCPServer with Folio's 5 Project tools,
// live brief resource template, and load_project prompt.
type Server struct {
	mcp    *server.MCPServer
	engine *project.Engine
	logger *slog.Logger
}

// New creates a Folio MCP server exposing exactly 5 tools:
// project_list, project_brief, project_update, project_recall, and project_forget.
func New(cfg Config, engine *project.Engine) (*Server, error) {
	if engine == nil {
		return nil, fmt.Errorf("project engine is required")
	}
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		name = "folio"
	}
	version := strings.TrimSpace(cfg.Version)
	if version == "" {
		version = "dev"
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	s := &Server{
		engine: engine,
		logger: logger,
		mcp: server.NewMCPServer(
			name,
			version,
			server.WithToolCapabilities(false),
			server.WithResourceCapabilities(false, false),
			server.WithPromptCapabilities(false),
			server.WithRecovery(),
			server.WithResourceRecovery(),
		),
	}

	s.registerTools()
	s.registerResources()
	s.registerPrompts()

	return s, nil
}

// MCPServer returns the underlying mcp-go server (e.g., for testing or custom wiring).
func (s *Server) MCPServer() *server.MCPServer {
	return s.mcp
}

// ServeStdio serves MCP over stdin/stdout.
func (s *Server) ServeStdio() error {
	return server.ServeStdio(s.mcp)
}

// NewRemoteServer wraps the MCP server in Cortex's secured Streamable HTTP / SSE server.
func (s *Server) NewRemoteServer(cfg *mcpauth.RemoteConfig) (*mcpauth.RemoteServer, error) {
	return mcpauth.NewRemoteServer(s.mcp, cfg)
}

func (s *Server) registerTools() {
	// 1. project_list
	s.mcp.AddTool(
		mcp.NewTool("project_list",
			mcp.WithDescription("List shared projects in Folio so you can discover existing project slugs, goals, and recent activity."),
			mcp.WithString("status",
				mcp.Description("Filter by project status (default: active)"),
				mcp.Enum("active", "archived", "all"),
			),
		),
		s.handleProjectList,
	)

	// 2. project_brief
	s.mcp.AddTool(
		mcp.NewTool("project_brief",
			mcp.WithDescription("Load a compact, token-budgeted snapshot of a project (goal, active canonical decisions, open tasks, pinned facts, recent cross-agent activity, and key entities). Call this at the start of a session."),
			mcp.WithString("project",
				mcp.Required(),
				mcp.Description("Project slug (e.g., tahiti, folio)"),
			),
			mcp.WithNumber("recent_limit",
				mcp.Description("Number of recent cross-agent activity entries to include (default: 10, max: 30)"),
			),
			mcp.WithBoolean("include_done_tasks",
				mcp.Description("Include completed tasks in the brief (default: false)"),
			),
			mcp.WithBoolean("include_entities",
				mcp.Description("Include top extracted entities in the brief (default: true)"),
			),
		),
		s.handleProjectBrief,
	)

	// 3. project_update
	s.mcp.AddTool(
		mcp.NewTool("project_update",
			mcp.WithDescription("Record or update shared project state visible to all agents. Auto-creates the project if it does not yet exist. Update existing keys for decisions, tasks, and facts instead of creating duplicates; use kind=\"note\" for long writeups and kind=\"handoff\" when wrapping up a session."),
			mcp.WithString("project",
				mcp.Required(),
				mcp.Description("Project slug (auto-created if new)"),
			),
			mcp.WithString("kind",
				mcp.Required(),
				mcp.Description("Type of update to record"),
				mcp.Enum("goal", "decision", "task", "fact", "note", "handoff"),
			),
			mcp.WithString("content",
				mcp.Required(),
				mcp.Description("Concise statement, task title/details, fact content, long note body, or session handoff summary"),
			),
			mcp.WithString("key",
				mcp.Description("Stable canonical key slug (e.g., storage-backend, auth-flow). Reusing an existing key updates it in place while preserving version history. Auto-derived from content if omitted."),
			),
			mcp.WithString("rationale",
				mcp.Description("Why this decision was made (used when kind=\"decision\")"),
			),
			mcp.WithString("status",
				mcp.Description("Status value: for task (open, in_progress, done, blocked), decision (active, superseded), or goal (active, archived)"),
			),
			mcp.WithString("title",
				mcp.Description("Optional display title (project display name for kind=\"goal\", document title for kind=\"note\", or concise title for kind=\"task\")"),
			),
			mcp.WithString("owner",
				mcp.Description("Optional task owner (used when kind=\"task\")"),
			),
			mcp.WithString("category",
				mcp.Description("Optional category label (used when kind=\"fact\")"),
			),
			mcp.WithBoolean("pinned",
				mcp.Description("Pin this decision, task, or fact so it always appears at the top of project_brief even as the project grows"),
			),
			mcp.WithString("agent",
				mcp.Description("Optional calling agent/client identifier (e.g., claude-code, codex, antigravity). Auto-detected from token or MCP client info when omitted."),
			),
			mcp.WithNumber("expected_version",
				mcp.Description("Optional optimistic concurrency version check for canonical updates. If another agent updated the key first, the conflict response includes the latest value."),
			),
		),
		s.handleProjectUpdate,
	)

	// 4. project_recall
	s.mcp.AddTool(
		mcp.NewTool("project_recall",
			mcp.WithDescription("Search across a project's canonical state (decisions, tasks, facts), long-form notes, cross-agent activity log, and entities in a single call. Pass project=\"*\" or omit project to search across all accessible active projects. Authoritative canonical state is returned separately from historical notes and logs."),
			mcp.WithString("project",
				mcp.Description("Project slug, or \"*\" (or omit) to search across all accessible active projects"),
			),
			mcp.WithString("query",
				mcp.Required(),
				mcp.Description("Search query"),
			),
			mcp.WithNumber("limit",
				mcp.Description("Maximum results per category (default: 8, max: 25)"),
			),
			mcp.WithArray("sources",
				mcp.Description("Optional subset of sources to search: state, notes, activity, entities (defaults to all)"),
				mcp.WithStringEnumItems([]string{"state", "notes", "activity", "entities"}),
			),
			mcp.WithBoolean("include_history",
				mcp.Description("Attach version history (previous values and agents) to matching canonical state entries (default: false)"),
			),
		),
		s.handleProjectRecall,
	)

	// 5. project_forget
	s.mcp.AddTool(
		mcp.NewTool("project_forget",
			mcp.WithDescription("Remove a stale task, fact, or note, or mark an outdated decision as superseded so the project brief stays concise and accurate."),
			mcp.WithString("project",
				mcp.Required(),
				mcp.Description("Project slug"),
			),
			mcp.WithString("kind",
				mcp.Required(),
				mcp.Description("Item category to forget"),
				mcp.Enum("decision", "task", "fact", "note"),
			),
			mcp.WithString("key",
				mcp.Required(),
				mcp.Description("Canonical item key to remove or supersede"),
			),
			mcp.WithString("reason",
				mcp.Description("Optional reason logged to the project's activity history"),
			),
			mcp.WithBoolean("hard_delete",
				mcp.Description("For decisions, permanently delete instead of marking superseded (default: false)"),
			),
			mcp.WithString("agent",
				mcp.Description("Optional calling agent identifier (auto-detected when omitted)"),
			),
		),
		s.handleProjectForget,
	)
}

func (s *Server) registerResources() {
	tmpl := mcp.NewResourceTemplate(
		"project://{slug}/brief",
		"Project Brief",
		mcp.WithTemplateDescription("Live Markdown brief for a Folio project (goal, canonical decisions, open tasks, pinned facts, recent cross-agent activity)."),
		mcp.WithTemplateMIMEType("text/markdown"),
	)
	s.mcp.AddResourceTemplate(tmpl, s.handleBriefResource)
}

func (s *Server) registerPrompts() {
	p := mcp.NewPrompt(
		"load_project",
		mcp.WithPromptDescription("Load a Folio project's live brief and cross-agent update instructions into the current chat."),
		mcp.WithArgument("project",
			mcp.ArgumentDescription("Project slug to load"),
			mcp.RequiredArgument(),
		),
	)
	s.mcp.AddPrompt(p, s.handleLoadProjectPrompt)
}

func (s *Server) handleProjectList(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args := req.GetArguments()
	status, err := optString(args, "status", "active")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	projects, err := s.engine.List(ctx, &project.ListOpts{Status: status})
	if err != nil {
		return s.toolError("project_list", err), nil
	}

	// Enforce caller-scoped namespace restrictions if present on Principal.
	if principal, ok := mcpauth.PrincipalFromContext(ctx); ok && principal.NamespaceScoped {
		filtered := make([]project.ProjectMeta, 0, len(projects))
		for _, p := range projects {
			if principalAllowsProject(principal, p.Slug, p.Namespace) {
				filtered = append(filtered, p)
			}
		}
		projects = filtered
	}

	return jsonToolResult(map[string]any{
		"projects": projects,
		"total":    len(projects),
	})
}

func (s *Server) handleProjectBrief(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	slug, err := req.RequireString("project")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.authorizeProject(ctx, slug); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	args := req.GetArguments()
	recentLimit, err := optInt(args, "recent_limit", project.DefaultRecentLimit)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	includeDone, err := optBool(args, "include_done_tasks", false)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	includeEntities, err := optBool(args, "include_entities", true)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	brief, err := s.engine.Brief(ctx, slug, &project.BriefOpts{
		RecentLimit:      recentLimit,
		IncludeDoneTasks: includeDone,
		IncludeEntities:  includeEntities,
	})
	if err != nil {
		return s.toolError("project_brief", err), nil
	}

	return jsonToolResult(brief)
}

func (s *Server) handleProjectUpdate(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	slug, err := req.RequireString("project")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.authorizeProject(ctx, slug); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	kind, err := req.RequireString("kind")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	content, err := req.RequireString("content")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	args := req.GetArguments()
	key, err := optString(args, "key", "")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	rationale, err := optString(args, "rationale", "")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	status, err := optString(args, "status", "")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	title, err := optString(args, "title", "")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	owner, err := optString(args, "owner", "")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	category, err := optString(args, "category", "")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	pinned, err := optBoolPtr(args, "pinned")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	explicitAgent, err := optString(args, "agent", "")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	expectedVer, err := optInt64Ptr(args, "expected_version")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	res, err := s.engine.Update(ctx, project.UpdateInput{
		Project:         slug,
		Kind:            project.UpdateKind(kind),
		Content:         content,
		Key:             key,
		Rationale:       rationale,
		Status:          status,
		Title:           title,
		Owner:           owner,
		Category:        category,
		Pinned:          pinned,
		Agent:           resolveAgent(ctx, explicitAgent),
		ExpectedVersion: expectedVer,
	})
	if err != nil {
		var conflict *project.VersionConflictError
		if errors.As(err, &conflict) {
			b, _ := json.Marshal(map[string]any{
				"error":           "version_conflict",
				"message":         conflict.Error(),
				"key":             conflict.Key,
				"expected":        conflict.Expected,
				"current_version": conflict.CurrentVersion,
				"current_agent":   conflict.CurrentAgent,
				"current_value":   conflict.CurrentValue,
			})
			return mcp.NewToolResultError(string(b)), nil
		}
		return s.toolError("project_update", err), nil
	}

	return jsonToolResult(res)
}

func (s *Server) handleProjectRecall(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	query, err := req.RequireString("query")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	args := req.GetArguments()
	slug, err := optString(args, "project", "*")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	slug = strings.TrimSpace(slug)
	if slug == "" {
		slug = "*"
	}

	limit, err := optInt(args, "limit", project.DefaultRecallLimit)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	sources, err := optStringSlice(args, "sources")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	includeHistory, err := optBool(args, "include_history", false)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	if slug == "*" {
		var allowFn func(string, string) bool
		if principal, ok := mcpauth.PrincipalFromContext(ctx); ok && principal.NamespaceScoped {
			allowFn = func(pSlug, ns string) bool {
				return principalAllowsProject(principal, pSlug, ns)
			}
		}
		res, err := s.engine.SearchAll(ctx, query, &project.SearchAllOpts{
			RecallOpts: project.RecallOpts{
				Limit:          limit,
				Sources:        sources,
				IncludeHistory: includeHistory,
			},
			Status:          "active",
			AllowedProjects: allowFn,
		})
		if err != nil {
			return s.toolError("project_recall", err), nil
		}
		return jsonToolResult(res)
	}

	if err := s.authorizeProject(ctx, slug); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	res, err := s.engine.Recall(ctx, slug, query, &project.RecallOpts{
		Limit:          limit,
		Sources:        sources,
		IncludeHistory: includeHistory,
	})
	if err != nil {
		return s.toolError("project_recall", err), nil
	}

	return jsonToolResult(res)
}

func (s *Server) handleProjectForget(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	slug, err := req.RequireString("project")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := s.authorizeProject(ctx, slug); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	kind, err := req.RequireString("kind")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	key, err := req.RequireString("key")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	args := req.GetArguments()
	reason, err := optString(args, "reason", "")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	hardDelete, err := optBool(args, "hard_delete", false)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	explicitAgent, err := optString(args, "agent", "")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	res, err := s.engine.Forget(ctx, project.ForgetInput{
		Project:    slug,
		Kind:       project.UpdateKind(kind),
		Key:        key,
		Reason:     reason,
		HardDelete: hardDelete,
		Agent:      resolveAgent(ctx, explicitAgent),
	})
	if err != nil {
		return s.toolError("project_forget", err), nil
	}

	return jsonToolResult(res)
}

func (s *Server) handleBriefResource(ctx context.Context, req mcp.ReadResourceRequest) ([]mcp.ResourceContents, error) {
	slug, err := parseBriefResourceURI(req.Params.URI)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeProject(ctx, slug); err != nil {
		return nil, err
	}

	brief, err := s.engine.Brief(ctx, slug, &project.BriefOpts{
		RecentLimit:     project.DefaultRecentLimit,
		IncludeEntities: true,
	})
	if err != nil {
		return nil, err
	}

	return []mcp.ResourceContents{
		mcp.TextResourceContents{
			URI:      req.Params.URI,
			MIMEType: "text/markdown",
			Text:     brief.Markdown,
		},
	}, nil
}

func (s *Server) handleLoadProjectPrompt(ctx context.Context, req mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	slug := strings.TrimSpace(req.Params.Arguments["project"])
	if slug == "" {
		return nil, fmt.Errorf("project argument is required")
	}
	if err := s.authorizeProject(ctx, slug); err != nil {
		return nil, err
	}

	brief, err := s.engine.Brief(ctx, slug, &project.BriefOpts{
		RecentLimit:     project.DefaultRecentLimit,
		IncludeEntities: true,
	})
	if err != nil {
		return nil, err
	}

	instructions := fmt.Sprintf(`%s
---
Shared Folio instructions for project %q:
- Before assuming prior context, call project_recall(project=%q, query=...).
- When decisions are made or changed, tasks change status, or you finish a session, call project_update(project=%q, ...).
- Reuse existing canonical keys when updating decisions, tasks, or facts; use kind="note" for long writeups and kind="handoff" when wrapping up.`,
		brief.Markdown, brief.Project.Slug, brief.Project.Slug, brief.Project.Slug)

	return &mcp.GetPromptResult{
		Description: fmt.Sprintf("Live Folio project brief for %s", brief.Project.Name),
		Messages: []mcp.PromptMessage{
			{
				Role: mcp.RoleUser,
				Content: mcp.TextContent{
					Type: "text",
					Text: instructions,
				},
			},
		},
	}, nil
}

func (s *Server) authorizeProject(ctx context.Context, rawSlug string) error {
	principal, ok := mcpauth.PrincipalFromContext(ctx)
	if !ok || !principal.NamespaceScoped {
		return nil
	}
	slug, err := project.NormalizeSlug(rawSlug)
	if err != nil {
		return err
	}
	ns := slug
	if meta, err := s.engine.Resolve(ctx, slug); err == nil && meta != nil {
		ns = meta.Namespace
	}
	if !principalAllowsProject(principal, slug, ns) {
		return fmt.Errorf("forbidden: caller %q does not have access to project %q", principal.Subject, slug)
	}
	return nil
}

func principalAllowsProject(p *mcpauth.Principal, slug, namespace string) bool {
	if p == nil || !p.NamespaceScoped {
		return true
	}
	return p.AllowsNamespace(slug) || p.AllowsNamespace(namespace)
}

// resolveAgent determines provenance automatically in priority order:
// 1. Explicit agent parameter
// 2. Named static token or OAuth2 Principal.Subject (ignoring generic env:* root tokens)
// 3. MCP ClientInfo.Name from the initialize handshake
// 4. "unknown"
func resolveAgent(ctx context.Context, explicit string) string {
	if a := strings.TrimSpace(explicit); a != "" {
		return a
	}
	if p, ok := mcpauth.PrincipalFromContext(ctx); ok {
		sub := strings.TrimSpace(p.Subject)
		if sub != "" && !strings.HasPrefix(sub, "env:") {
			return sub
		}
	}
	if sess := server.ClientSessionFromContext(ctx); sess != nil {
		if withInfo, ok := sess.(server.SessionWithClientInfo); ok {
			if name := strings.TrimSpace(withInfo.GetClientInfo().Name); name != "" {
				return name
			}
		}
	}
	return "unknown"
}

func parseBriefResourceURI(rawURI string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURI))
	if err != nil || u.Scheme != "project" || u.Host == "" || strings.Trim(u.Path, "/") != "brief" {
		return "", fmt.Errorf("invalid project brief URI %q (expected project://{slug}/brief)", rawURI)
	}
	return project.NormalizeSlug(u.Host)
}

func jsonToolResult(v any) (*mcp.CallToolResult, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return mcp.NewToolResultError("failed to encode response"), nil
	}
	return mcp.NewToolResultText(string(b)), nil
}

func (s *Server) toolError(tool string, err error) *mcp.CallToolResult {
	switch {
	case errors.Is(err, project.ErrNotFound),
		errors.Is(err, project.ErrAlreadyExists),
		errors.Is(err, project.ErrInvalidInput),
		errors.Is(err, project.ErrVersionConflict):
		return mcp.NewToolResultError(err.Error())
	default:
		s.logger.Error("mcp tool internal error", "tool", tool, "err", err)
		return mcp.NewToolResultError("internal server error")
	}
}

func optString(args map[string]any, name, def string) (string, error) {
	raw, exists := args[name]
	if !exists || raw == nil {
		return def, nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("parameter %q must be a string", name)
	}
	return s, nil
}

func optBool(args map[string]any, name string, def bool) (bool, error) {
	raw, exists := args[name]
	if !exists || raw == nil {
		return def, nil
	}
	b, ok := raw.(bool)
	if !ok {
		return false, fmt.Errorf("parameter %q must be a boolean", name)
	}
	return b, nil
}

func optBoolPtr(args map[string]any, name string) (*bool, error) {
	raw, exists := args[name]
	if !exists || raw == nil {
		return nil, nil
	}
	b, ok := raw.(bool)
	if !ok {
		return nil, fmt.Errorf("parameter %q must be a boolean", name)
	}
	return &b, nil
}

func optInt(args map[string]any, name string, def int) (int, error) {
	raw, exists := args[name]
	if !exists || raw == nil {
		return def, nil
	}
	f, ok := raw.(float64)
	if !ok || math.Trunc(f) != f {
		return 0, fmt.Errorf("parameter %q must be an integer", name)
	}
	return int(f), nil
}

func optInt64Ptr(args map[string]any, name string) (*int64, error) {
	raw, exists := args[name]
	if !exists || raw == nil {
		return nil, nil
	}
	f, ok := raw.(float64)
	if !ok || math.Trunc(f) != f {
		return nil, fmt.Errorf("parameter %q must be an integer", name)
	}
	v := int64(f)
	return &v, nil
}

func optStringSlice(args map[string]any, name string) ([]string, error) {
	raw, exists := args[name]
	if !exists || raw == nil {
		return nil, nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("parameter %q must be an array of strings", name)
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("parameter %q elements must be strings", name)
		}
		out = append(out, s)
	}
	return out, nil
}
