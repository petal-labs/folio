package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/petal-labs/cortex/v2/pkg/mcpauth"
	"github.com/spf13/cobra"

	"github.com/petal-labs/folio/internal/config"
	"github.com/petal-labs/folio/internal/mcpserver"
	"github.com/petal-labs/folio/internal/project"
)

var (
	version   = "dev"
	commit    = "none"
	buildDate = "unknown"
)

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	var configPath string

	root := &cobra.Command{
		Use:     "folio",
		Short:   "Portable cross-LLM Project memory MCP server built on Cortex",
		Version: fmt.Sprintf("%s (%s, %s)", version, commit, buildDate),
	}
	root.PersistentFlags().StringVarP(&configPath, "config", "c", "", "Path to Folio config YAML (default: ~/.folio/config.yaml)")

	root.AddCommand(
		newServeCmd(&configPath),
		newInitCmd(&configPath),
		newBindCmd(&configPath),
		newListCmd(&configPath),
		newBriefCmd(&configPath),
		newLogCmd(&configPath),
		newNotesCmd(&configPath),
		newHistoryCmd(&configPath),
		newUpdateCmd(&configPath),
		newRecallCmd(&configPath),
		newSearchCmd(&configPath),
		newForgetCmd(&configPath),
		newRenameCmd(&configPath),
		newArchiveCmd(&configPath),
		newUnarchiveCmd(&configPath),
		newDeleteCmd(&configPath),
		newBackupCmd(&configPath),
		newIngestCmd(&configPath),
		newExportCmd(&configPath),
		newTUICmd(&configPath),
		newTokenCmd(&configPath),
		newTokenHashCmd(),
	)

	return root
}

func openEngine(ctx context.Context, configPath string, disableWorkers bool) (*config.Config, *project.Engine, func(), error) {
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, nil, nil, err
	}
	client, err := cfg.OpenCortex(ctx, disableWorkers)
	if err != nil {
		return nil, nil, nil, err
	}
	engine, err := project.NewEngine(client, &project.EngineOpts{
		HasEmbeddings: cfg.HasEmbeddings(),
	})
	if err != nil {
		_ = client.Close()
		return nil, nil, nil, err
	}
	return cfg, engine, func() { _ = client.Close() }, nil
}

func newServeCmd(configPath *string) *cobra.Command {
	var (
		transport string
		host      string
		port      int
		endpoint  string
		stateless bool
		tlsCert   string
		tlsKey    string
	)

	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Start the Folio MCP server (Streamable HTTP, stdio, or SSE)",
		Example: `  # Start local Streamable HTTP daemon (recommended for multiple agents)
  folio serve

  # Require static Bearer token auth (FOLIO_AUTH_TOKEN)
  FOLIO_AUTH_TOKEN=your-secret folio serve --host 0.0.0.0 --port 9820

  # Start over stdio for single-client MCP configs
  folio serve --transport stdio`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(*configPath)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("transport") {
				cfg.Server.Transport = transport
			}
			if cmd.Flags().Changed("host") {
				cfg.Server.Host = host
			}
			if cmd.Flags().Changed("port") {
				cfg.Server.Port = port
			}
			if cmd.Flags().Changed("endpoint") {
				cfg.Server.Endpoint = endpoint
			}
			if cmd.Flags().Changed("stateless") {
				cfg.Server.Stateless = stateless
			}
			if cmd.Flags().Changed("tls-cert") {
				cfg.Server.TLSCert = tlsCert
			}
			if cmd.Flags().Changed("tls-key") {
				cfg.Server.TLSKey = tlsKey
			}
			if err := cfg.Validate(); err != nil {
				return err
			}

			t := strings.ToLower(strings.TrimSpace(cfg.Server.Transport))
			isStdio := t == "stdio"

			logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
				Level: slog.LevelInfo,
			}))

			ctx := cmd.Context()
			client, err := cfg.OpenCortex(ctx, isStdio)
			if err != nil {
				return err
			}
			defer func() { _ = client.Close() }()

			engine, err := project.NewEngine(client, &project.EngineOpts{
				HasEmbeddings: cfg.HasEmbeddings(),
				Logger:        logger,
			})
			if err != nil {
				return err
			}

			srv, err := mcpserver.New(mcpserver.Config{
				Name:    "folio",
				Version: version,
				Logger:  logger,
			}, engine)
			if err != nil {
				return err
			}

			if isStdio {
				return srv.ServeStdio()
			}

			authenticator, authActive, err := mcpauth.New(&cfg.Auth)
			if err != nil {
				return fmt.Errorf("configure auth: %w", err)
			}

			httpSrv, err := srv.NewHTTPServer(&mcpauth.RemoteConfig{
				Transport:       cfg.Server.Transport,
				Addr:            cfg.ListenAddr(),
				EndpointPath:    cfg.Server.Endpoint,
				Stateless:       cfg.Server.Stateless,
				TLSCertFile:     cfg.Server.TLSCert,
				TLSKeyFile:      cfg.Server.TLSKey,
				AllowedOrigins:  cfg.Server.AllowedOrigins,
				RequestIDHeader: cfg.Server.RequestIDHeader,
				Authenticator:   authenticator,
			})
			if err != nil {
				return err
			}

			scheme := "http"
			if cfg.Server.TLSCert != "" {
				scheme = "https"
			}
			logger.Info("folio MCP server listening",
				"url", fmt.Sprintf("%s://%s%s", scheme, cfg.ListenAddr(), httpSrv.EndpointPath()),
				"health", fmt.Sprintf("%s://%s/health", scheme, cfg.ListenAddr()),
				"ready", fmt.Sprintf("%s://%s/ready", scheme, cfg.ListenAddr()),
				"transport", cfg.Server.Transport,
				"auth", describeAuth(authenticator, authActive),
			)

			sigCh := make(chan os.Signal, 2)
			signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
			defer signal.Stop(sigCh)

			errCh := make(chan error, 1)
			go func() {
				errCh <- httpSrv.Start()
			}()

			for {
				select {
				case err := <-errCh:
					return err
				case sig := <-sigCh:
					if sig == syscall.SIGHUP {
						reloaded, loadErr := config.Load(*configPath)
						if loadErr != nil {
							logger.Error("SIGHUP config reload failed; keeping previous auth config", "err", loadErr)
							continue
						}
						newAuth, newActive, authErr := mcpauth.New(&reloaded.Auth)
						if authErr != nil {
							logger.Error("SIGHUP auth reload failed; keeping previous auth config", "err", authErr)
							continue
						}
						httpSrv.ReloadAuthenticator(newAuth)
						logger.Info("reloaded auth configuration on SIGHUP",
							"auth", describeAuth(newAuth, newActive),
							"static_entries", len(reloaded.Auth.Tokens.Entries),
						)
						continue
					}
					shutCtx, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
					defer cancel()
					return httpSrv.Shutdown(shutCtx)
				}
			}
		},
	}

	cmd.Flags().StringVar(&transport, "transport", "http", "MCP transport: http (Streamable HTTP), stdio, or sse")
	cmd.Flags().StringVar(&host, "host", config.DefaultHost, "Bind host for HTTP/SSE transport")
	cmd.Flags().IntVar(&port, "port", config.DefaultPort, "Listen port for HTTP/SSE transport")
	cmd.Flags().StringVar(&endpoint, "endpoint", config.DefaultEndpoint, "HTTP path for Streamable HTTP transport")
	cmd.Flags().BoolVar(&stateless, "stateless", false, "Run Streamable HTTP without server-side session state")
	cmd.Flags().StringVar(&tlsCert, "tls-cert", "", "Path to TLS certificate file for HTTPS")
	cmd.Flags().StringVar(&tlsKey, "tls-key", "", "Path to TLS private key file for HTTPS")

	return cmd
}

func newInitCmd(configPath *string) *cobra.Command {
	var (
		name  string
		goal  string
		tags  []string
		agent string
	)
	cmd := &cobra.Command{
		Use:   "init <slug>",
		Short: "Create and register a new project",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, engine, closeFn, err := openEngine(cmd.Context(), *configPath, true)
			if err != nil {
				return err
			}
			defer closeFn()

			meta, err := engine.Init(cmd.Context(), project.InitInput{
				Slug:  args[0],
				Name:  name,
				Goal:  goal,
				Tags:  tags,
				Agent: agent,
			})
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Created project %q (name: %s, namespace: %s)\n", meta.Slug, meta.Name, meta.Namespace)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Display name (defaults to slug)")
	cmd.Flags().StringVar(&goal, "goal", "", "Project goal")
	cmd.Flags().StringSliceVar(&tags, "tag", nil, "Optional tags")
	cmd.Flags().StringVar(&agent, "agent", "cli", "Attribution label")
	return cmd
}

func newListCmd(configPath *string) *cobra.Command {
	var (
		status string
		asJSON bool
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List registered projects",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, engine, closeFn, err := openEngine(cmd.Context(), *configPath, true)
			if err != nil {
				return err
			}
			defer closeFn()

			projects, err := engine.List(cmd.Context(), &project.ListOpts{Status: status})
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, projects)
			}
			if len(projects) == 0 {
				_, _ = fmt.Fprintln(out, "No projects yet. Create one with `folio init <slug>` or via `project_update`.")
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "SLUG\tNAME\tSTATUS\tUPDATED\tBY\tGOAL")
			for _, p := range projects {
				goal := p.Goal
				if len(goal) > 60 {
					goal = goal[:57] + "..."
				}
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
					p.Slug, p.Name, p.Status, p.UpdatedAt.UTC().Format("2006-01-02 15:04Z"), p.UpdatedBy, goal)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().StringVar(&status, "status", "active", "Status filter: active, archived, or all")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output JSON")
	return cmd
}

func newBriefCmd(configPath *string) *cobra.Command {
	var (
		recentLimit int
		includeDone bool
		asJSON      bool
	)
	cmd := &cobra.Command{
		Use:   "brief [slug]",
		Short: "Print a project's live brief",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			slug, err := resolveSingleSlugArg(args)
			if err != nil {
				return err
			}
			_, engine, closeFn, err := openEngine(cmd.Context(), *configPath, true)
			if err != nil {
				return err
			}
			defer closeFn()

			brief, err := engine.Brief(cmd.Context(), slug, &project.BriefOpts{
				RecentLimit:      recentLimit,
				IncludeDoneTasks: includeDone,
				IncludeEntities:  true,
			})
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, brief)
			}
			_, _ = fmt.Fprint(out, brief.Markdown)
			return nil
		},
	}
	cmd.Flags().IntVar(&recentLimit, "recent", project.DefaultRecentLimit, "Number of recent activity entries")
	cmd.Flags().BoolVar(&includeDone, "include-done", false, "Include completed tasks")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output JSON")
	return cmd
}

func newLogCmd(configPath *string) *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "log [slug]",
		Short: "Show recent cross-agent activity for a project",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			slug, err := resolveSingleSlugArg(args)
			if err != nil {
				return err
			}
			_, engine, closeFn, err := openEngine(cmd.Context(), *configPath, true)
			if err != nil {
				return err
			}
			defer closeFn()

			entries, summary, err := engine.Log(cmd.Context(), slug, limit)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if summary != "" {
				_, _ = fmt.Fprintln(out, "Earlier summary:", summary)
				_, _ = fmt.Fprintln(out, "---")
			}
			if len(entries) == 0 {
				_, _ = fmt.Fprintln(out, "No activity logged yet.")
				return nil
			}
			for _, e := range entries {
				_, _ = fmt.Fprintf(out, "%s  [%s]  %s\n", e.Timestamp.UTC().Format("2006-01-02 15:04Z"), e.Agent, e.Content)
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "Maximum entries to display")
	return cmd
}

func newNotesCmd(configPath *string) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "notes [slug]",
		Short: "List stored notes for a project",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			slug, err := resolveSingleSlugArg(args)
			if err != nil {
				return err
			}
			_, engine, closeFn, err := openEngine(cmd.Context(), *configPath, true)
			if err != nil {
				return err
			}
			defer closeFn()

			notes, err := engine.ListNotes(cmd.Context(), slug)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, notes)
			}
			if len(notes) == 0 {
				_, _ = fmt.Fprintln(out, "No notes stored yet.")
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "KEY\tVERSION\tUPDATED\tBY\tTITLE")
			for _, n := range notes {
				_, _ = fmt.Fprintf(tw, "%s\tv%d\t%s\t%s\t%s\n",
					n.Key, n.Version, n.UpdatedAt.UTC().Format("2006-01-02 15:04Z"), n.Agent, n.Title)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output JSON")
	return cmd
}

func newHistoryCmd(configPath *string) *cobra.Command {
	var (
		limit  int
		asJSON bool
	)
	cmd := &cobra.Command{
		Use:   "history [slug] <kind> [key]",
		Short: "View version history for a goal, decision, task, fact, or note",
		Args:  cobra.RangeArgs(1, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			var slug, kind, key string
			var err error
			switch len(args) {
			case 1:
				slug, err = resolveSlugOrBound("")
				if err != nil {
					return err
				}
				kind = args[0]
			case 2:
				if isHistoryKind(args[0]) && !isHistoryKind(args[1]) {
					slug, err = resolveSlugOrBound("")
					if err != nil {
						return err
					}
					kind = args[0]
					key = args[1]
				} else {
					slug = args[0]
					kind = args[1]
				}
			case 3:
				slug = args[0]
				kind = args[1]
				key = args[2]
			}

			_, engine, closeFn, err := openEngine(cmd.Context(), *configPath, true)
			if err != nil {
				return err
			}
			defer closeFn()

			entries, err := engine.History(cmd.Context(), slug, project.UpdateKind(kind), key, limit)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, entries)
			}
			if len(entries) == 0 {
				_, _ = fmt.Fprintln(out, "No version history found.")
				return nil
			}
			for _, h := range entries {
				valJSON, _ := json.Marshal(h.Value)
				_, _ = fmt.Fprintf(out, "v%d  %s  [%s]  (%s)  %s\n",
					h.Version, h.UpdatedAt.UTC().Format("2006-01-02 15:04Z"), h.Agent, h.Operation, string(valJSON))
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "Maximum versions to display")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output JSON")
	return cmd
}

func newUpdateCmd(configPath *string) *cobra.Command {
	var (
		kind      string
		key       string
		rationale string
		status    string
		title     string
		owner     string
		category  string
		pinned    bool
		agent     string
	)
	cmd := &cobra.Command{
		Use:   "update [slug] <content>",
		Short: "Record a goal, decision, task, fact, note, or handoff from the CLI",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var slug, content string
			var err error
			if len(args) == 1 {
				slug, err = resolveSlugOrBound("")
				if err != nil {
					return err
				}
				content = args[0]
			} else {
				slug = args[0]
				content = args[1]
			}

			_, engine, closeFn, err := openEngine(cmd.Context(), *configPath, true)
			if err != nil {
				return err
			}
			defer closeFn()

			var pinnedPtr *bool
			if cmd.Flags().Changed("pinned") {
				p := pinned
				pinnedPtr = &p
			}

			res, err := engine.Update(cmd.Context(), project.UpdateInput{
				Project:   slug,
				Kind:      project.UpdateKind(kind),
				Content:   content,
				Key:       key,
				Rationale: rationale,
				Status:    status,
				Title:     title,
				Owner:     owner,
				Category:  category,
				Pinned:    pinnedPtr,
				Agent:     agent,
			})
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), res)
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "note", "Update kind: goal, decision, task, fact, note, handoff")
	cmd.Flags().StringVar(&key, "key", "", "Canonical item key")
	cmd.Flags().StringVar(&rationale, "rationale", "", "Decision rationale")
	cmd.Flags().StringVar(&status, "status", "", "Item status")
	cmd.Flags().StringVar(&title, "title", "", "Display title")
	cmd.Flags().StringVar(&owner, "owner", "", "Task owner")
	cmd.Flags().StringVar(&category, "category", "", "Fact category")
	cmd.Flags().BoolVar(&pinned, "pinned", false, "Pin this decision, task, or fact at the top of project_brief")
	cmd.Flags().StringVar(&agent, "agent", "cli", "Attribution label")
	return cmd
}

func newRecallCmd(configPath *string) *cobra.Command {
	var (
		limit          int
		sources        []string
		includeHistory bool
	)
	cmd := &cobra.Command{
		Use:   "recall [slug] <query>",
		Short: "Search across a project's canonical state, notes, activity, and entities",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var slug, query string
			var err error
			if len(args) == 1 {
				slug, err = resolveSlugOrBound("")
				if err != nil {
					return err
				}
				query = args[0]
			} else {
				slug = args[0]
				query = args[1]
			}

			_, engine, closeFn, err := openEngine(cmd.Context(), *configPath, true)
			if err != nil {
				return err
			}
			defer closeFn()

			res, err := engine.Recall(cmd.Context(), slug, query, &project.RecallOpts{
				Limit:          limit,
				Sources:        sources,
				IncludeHistory: includeHistory,
			})
			if err != nil {
				return err
			}
			return writeJSON(cmd.OutOrStdout(), res)
		},
	}
	cmd.Flags().IntVar(&limit, "limit", project.DefaultRecallLimit, "Max results per category")
	cmd.Flags().StringSliceVar(&sources, "source", nil, "Filter sources: state, notes, activity, entities")
	cmd.Flags().BoolVar(&includeHistory, "include-history", false, "Include version history for matching canonical state items")
	return cmd
}

func newForgetCmd(configPath *string) *cobra.Command {
	var (
		reason     string
		hardDelete bool
		agent      string
	)
	cmd := &cobra.Command{
		Use:   "forget [slug] <kind> <key>",
		Short: "Delete a task, fact, or note, or supersede a decision",
		Args:  cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			var slug, kind, key string
			var err error
			if len(args) == 2 {
				slug, err = resolveSlugOrBound("")
				if err != nil {
					return err
				}
				kind = args[0]
				key = args[1]
			} else {
				slug = args[0]
				kind = args[1]
				key = args[2]
			}

			_, engine, closeFn, err := openEngine(cmd.Context(), *configPath, true)
			if err != nil {
				return err
			}
			defer closeFn()

			res, err := engine.Forget(cmd.Context(), project.ForgetInput{
				Project:    slug,
				Kind:       project.UpdateKind(kind),
				Key:        key,
				Reason:     reason,
				HardDelete: hardDelete,
				Agent:      agent,
			})
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s %s %q in project %q\n", res.Action, res.Kind, res.Key, res.Project)
			return nil
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "Optional reason recorded in project log")
	cmd.Flags().BoolVar(&hardDelete, "hard-delete", false, "Permanently delete a decision instead of superseding it")
	cmd.Flags().StringVar(&agent, "agent", "cli", "Attribution label")
	return cmd
}

func newRenameCmd(configPath *string) *cobra.Command {
	var (
		newSlug string
		newName string
		agent   string
	)
	cmd := &cobra.Command{
		Use:   "rename <slug>",
		Short: "Rename a project's slug and/or display name in O(1) without moving Cortex data",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(newSlug) == "" && strings.TrimSpace(newName) == "" {
				return fmt.Errorf("at least one of --slug or --name is required")
			}
			_, engine, closeFn, err := openEngine(cmd.Context(), *configPath, true)
			if err != nil {
				return err
			}
			defer closeFn()

			meta, err := engine.Rename(cmd.Context(), project.RenameInput{
				OldSlug: args[0],
				NewSlug: newSlug,
				NewName: newName,
				Agent:   agent,
			})
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Renamed project to slug=%q name=%q (underlying Cortex namespace remains %q)\n",
				meta.Slug, meta.Name, meta.Namespace)
			return nil
		},
	}
	cmd.Flags().StringVar(&newSlug, "slug", "", "New project slug")
	cmd.Flags().StringVar(&newName, "name", "", "New display name")
	cmd.Flags().StringVar(&agent, "agent", "cli", "Attribution label")
	return cmd
}

func newExportCmd(configPath *string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "export [slug]",
		Short: "Export a full Markdown snapshot of a project to stdout",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			slug, err := resolveSingleSlugArg(args)
			if err != nil {
				return err
			}
			_, engine, closeFn, err := openEngine(cmd.Context(), *configPath, true)
			if err != nil {
				return err
			}
			defer closeFn()

			md, err := engine.ExportMarkdown(cmd.Context(), slug)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprint(cmd.OutOrStdout(), md)
			return nil
		},
	}
	return cmd
}

func newTokenCmd(configPath *string) *cobra.Command {
	tokenCmd := &cobra.Command{
		Use:   "token",
		Short: "Create, list, revoke, and hash static Bearer tokens",
	}

	var (
		name     string
		projects []string
		numBytes int
		save     bool
		rawOnly  bool
	)

	createCmd := &cobra.Command{
		Use:   "create",
		Short: "Generate a cryptographically random Bearer token and its SHA-256 hash",
		Example: `  # Generate a token and print its hash + YAML snippet
  folio token create --name claude-code

  # Generate and save the SHA-256 hash directly into ~/.folio/config.yaml (raw token is never written)
  folio token create --name claude-code --save

  # Scope a token to specific projects
  folio token create --name codex --projects tahiti,folio --save

  # Print only the raw token for shell scripting
  export FOLIO_AUTH_TOKEN=$(folio token create --raw)`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, hash, err := config.GenerateToken(numBytes)
			if err != nil {
				return err
			}

			var cleanProjects []string
			for _, p := range projects {
				if trimmed := strings.TrimSpace(p); trimmed != "" {
					cleanProjects = append(cleanProjects, trimmed)
				}
			}

			out := cmd.OutOrStdout()
			label := strings.TrimSpace(name)
			if save {
				if label == "" {
					return fmt.Errorf("--name is required when using --save (e.g., --name claude-code)")
				}
				savedPath, err := config.SaveStaticTokenEntry(*configPath, mcpauth.StaticTokenEntry{
					Name:        label,
					TokenSHA256: hash,
					Namespaces:  cleanProjects,
				})
				if err != nil {
					return err
				}
				if rawOnly {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Saved hashed token entry %q to %s\n", label, savedPath)
					_, _ = fmt.Fprintln(out, raw)
					return nil
				}
				_, _ = fmt.Fprintf(out, "Saved hashed token entry %q to %s (raw token is NOT stored on disk).\n\n", label, savedPath)
				_, _ = fmt.Fprintf(out, "Token (save this now — it will not be shown again):\n  %s\n\n", raw)
				_, _ = fmt.Fprintf(out, "SHA-256:\n  %s\n", hash)
				if len(cleanProjects) > 0 {
					_, _ = fmt.Fprintf(out, "\nAllowed projects:\n  %s\n", strings.Join(cleanProjects, ", "))
				}
				_, _ = fmt.Fprintf(out, "\nNote: If `folio serve` is already running, send SIGHUP to reload tokens (e.g., `kill -HUP $(pgrep folio)`) or restart `folio serve`.\n")
				return nil
			}

			if rawOnly {
				_, _ = fmt.Fprintln(out, raw)
				return nil
			}

			if label == "" {
				label = "my-agent"
			}
			_, _ = fmt.Fprintf(out, "Token (save this now — it will not be shown again):\n  %s\n\n", raw)
			_, _ = fmt.Fprintf(out, "SHA-256:\n  %s\n\n", hash)
			_, _ = fmt.Fprintf(out, "Option 1 — Single-token env var:\n  export FOLIO_AUTH_TOKEN=%q\n\n", raw)
			_, _ = fmt.Fprintf(out, "Option 2 — Named entry in ~/.folio/config.yaml (or re-run with --name %s --save):\n", label)
			_, _ = fmt.Fprintf(out, "  - name: %s\n", label)
			_, _ = fmt.Fprintf(out, "    token_sha256: %q\n", hash)
			if len(cleanProjects) > 0 {
				quoted := make([]string, len(cleanProjects))
				for i, p := range cleanProjects {
					quoted[i] = fmt.Sprintf("%q", p)
				}
				_, _ = fmt.Fprintf(out, "    namespaces: [%s]\n", strings.Join(quoted, ", "))
			}
			return nil
		},
	}

	createCmd.Flags().StringVar(&name, "name", "", "Caller/agent name (e.g., claude-code, codex, antigravity)")
	createCmd.Flags().StringSliceVar(&projects, "projects", nil, "Optional comma-separated list of allowed project slugs")
	createCmd.Flags().IntVar(&numBytes, "bytes", config.DefaultTokenBytes, "Random byte length before base64url encoding (min 16)")
	createCmd.Flags().BoolVar(&save, "save", false, "Save the SHA-256 entry directly to the Folio config file (never writes the raw token)")
	createCmd.Flags().BoolVar(&rawOnly, "raw", false, "Print only the raw token to stdout")

	var listJSON bool
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List configured static Bearer token entries (without revealing secrets)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, entries, err := config.ListStaticTokenEntries(*configPath)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if listJSON {
				type tokenInfo struct {
					Name       string   `json:"name"`
					Source     string   `json:"source"`
					HashPrefix string   `json:"hash_prefix,omitempty"`
					Projects   []string `json:"projects"`
				}
				items := make([]tokenInfo, 0, len(entries))
				for _, e := range entries {
					info := tokenInfo{
						Name:     e.Name,
						Projects: e.Namespaces,
					}
					if e.TokenSHA256 != "" {
						info.Source = "sha256"
						prefix := e.TokenSHA256
						if len(prefix) > 12 {
							prefix = prefix[:12] + "..."
						}
						info.HashPrefix = prefix
					} else if e.TokenEnv != "" {
						info.Source = "env:" + e.TokenEnv
					}
					items = append(items, info)
				}
				return writeJSON(out, items)
			}
			if len(entries) == 0 {
				_, _ = fmt.Fprintf(out, "No static token entries configured in %s.\n", cfgPath)
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "NAME\tSOURCE\tPROJECTS")
			for _, e := range entries {
				source := "-"
				if e.TokenSHA256 != "" {
					prefix := e.TokenSHA256
					if len(prefix) > 12 {
						prefix = prefix[:12] + "..."
					}
					source = "sha256:" + prefix
				} else if e.TokenEnv != "" {
					source = "env:" + e.TokenEnv
				}
				scope := "*"
				if len(e.Namespaces) > 0 {
					scope = strings.Join(e.Namespaces, ",")
				}
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", e.Name, source, scope)
			}
			return tw.Flush()
		},
	}
	listCmd.Flags().BoolVar(&listJSON, "json", false, "Output JSON")

	revokeCmd := &cobra.Command{
		Use:   "revoke <name>",
		Short: "Remove a named static Bearer token entry from Folio's config file",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			savedPath, err := config.RevokeStaticTokenEntry(*configPath, args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "Revoked token entry %q from %s.\n", args[0], savedPath)
			_, _ = fmt.Fprintln(out, "Note: If `folio serve` is already running, send SIGHUP to reload tokens (e.g., `kill -HUP $(pgrep folio)`) or restart `folio serve`.")
			return nil
		},
	}

	hashCmd := &cobra.Command{
		Use:   "hash <raw-token>",
		Short: "Compute the SHA-256 hex digest for auth.tokens.entries[].token_sha256",
		Args:  cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), mcpauth.HashToken(args[0]))
		},
	}

	tokenCmd.AddCommand(createCmd, listCmd, revokeCmd, hashCmd)
	return tokenCmd
}

func newTokenHashCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "token-hash <raw-token>",
		Short:  "Compute the SHA-256 hex digest for auth.tokens.entries[].token_sha256",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), mcpauth.HashToken(args[0]))
		},
	}
}

func writeJSON(w io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(b))
	return err
}

func describeAuth(authenticator *mcpauth.CompositeAuthenticator, active bool) string {
	if !active || authenticator == nil {
		return "disabled (local only)"
	}
	var modes []string
	if authenticator.StaticTokensEnabled() {
		modes = append(modes, "static-bearer")
	}
	if authenticator.OAuth2Enabled() {
		modes = append(modes, "oauth2")
	}
	if len(modes) == 0 {
		return "enabled"
	}
	return strings.Join(modes, "+")
}
