package main

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/petal-labs/folio/internal/config"
	"github.com/petal-labs/folio/internal/project"
	"github.com/petal-labs/folio/internal/tui"
)

func resolveSlugOrBound(explicit string) (string, error) {
	if s := strings.TrimSpace(explicit); s != "" {
		return s, nil
	}
	slug, _, err := config.FindProjectBinding("")
	if err != nil {
		return "", err
	}
	if slug == "" {
		return "", fmt.Errorf("project slug is required (pass <slug> or run `folio bind <slug>` in this directory)")
	}
	return slug, nil
}

func resolveSingleSlugArg(args []string) (string, error) {
	if len(args) > 0 {
		return resolveSlugOrBound(args[0])
	}
	return resolveSlugOrBound("")
}

func isHistoryKind(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "goal", "decision", "task", "fact", "note":
		return true
	default:
		return false
	}
}

func newBindCmd(configPath *string) *cobra.Command {
	var dir string
	cmd := &cobra.Command{
		Use:   "bind <slug>",
		Short: "Bind the current directory (or --dir) to a default Folio project via .folio",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			normSlug, err := project.NormalizeSlug(args[0])
			if err != nil {
				return err
			}
			written, err := config.WriteProjectBinding(dir, normSlug)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "Bound %s to project %q\n", written, normSlug)

			// Helpful hint if project does not exist yet in local store.
			if _, engine, closeFn, openErr := openEngine(cmd.Context(), *configPath, true); openErr == nil {
				defer closeFn()
				if _, resErr := engine.Resolve(cmd.Context(), normSlug); resErr != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Note: project %q does not exist yet (run `folio init %s` or `folio update %s ...` to create it).\n", normSlug, normSlug, normSlug)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "Directory in which to write .folio (default: current directory)")
	return cmd
}

func newArchiveCmd(configPath *string) *cobra.Command {
	var agent string
	cmd := &cobra.Command{
		Use:   "archive [slug]",
		Short: "Archive a project (hides it from default active lists)",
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

			meta, err := engine.SetStatus(cmd.Context(), slug, project.StatusArchived, agent)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Archived project %q (status: %s)\n", meta.Slug, meta.Status)
			return nil
		},
	}
	cmd.Flags().StringVar(&agent, "agent", "cli", "Attribution label")
	return cmd
}

func newUnarchiveCmd(configPath *string) *cobra.Command {
	var agent string
	cmd := &cobra.Command{
		Use:   "unarchive [slug]",
		Short: "Restore an archived project to active status",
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

			meta, err := engine.SetStatus(cmd.Context(), slug, project.StatusActive, agent)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Unarchived project %q (status: %s)\n", meta.Slug, meta.Status)
			return nil
		},
	}
	cmd.Flags().StringVar(&agent, "agent", "cli", "Attribution label")
	return cmd
}

func newDeleteCmd(configPath *string) *cobra.Command {
	var (
		confirm bool
		asJSON  bool
	)
	cmd := &cobra.Command{
		Use:   "delete <slug>",
		Short: "Permanently delete a project and all of its stored state, notes, logs, and entities",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !confirm {
				return fmt.Errorf("refusing to permanently delete project %q without --confirm", args[0])
			}
			_, engine, closeFn, err := openEngine(cmd.Context(), *configPath, true)
			if err != nil {
				return err
			}
			defer closeFn()

			res, err := engine.DeleteProject(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), res)
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(),
				"Deleted project %q (namespace %q): %d context keys, %d collections, %d threads, %d entities removed\n",
				res.Project, res.Namespace, res.ContextKeysDeleted, res.CollectionsDeleted, res.ThreadsCleared, res.EntitiesDeleted)
			return nil
		},
	}
	cmd.Flags().BoolVar(&confirm, "confirm", false, "Required safety confirmation to permanently delete project data")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output JSON")
	return cmd
}

func newBackupCmd(configPath *string) *cobra.Command {
	var (
		output string
		force  bool
	)
	cmd := &cobra.Command{
		Use:   "backup [output-path]",
		Short: "Create a consistent WAL-safe SQLite snapshot of Folio's database",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(*configPath)
			if err != nil {
				return err
			}
			dest := strings.TrimSpace(output)
			if dest == "" && len(args) > 0 {
				dest = strings.TrimSpace(args[0])
			}
			if dest == "" {
				dest = fmt.Sprintf("folio-backup-%s.db", time.Now().UTC().Format("20060102-150405"))
			}

			outPath, err := cfg.BackupSQLite(cmd.Context(), dest, force)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Backed up Folio database to %s\n", outPath)
			return nil
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "Destination path for the SQLite backup file")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite destination file if it already exists")
	return cmd
}

func newIngestCmd(configPath *string) *cobra.Command {
	var (
		patterns  []string
		recursive bool
		agent     string
		asJSON    bool
	)
	cmd := &cobra.Command{
		Use:   "ingest [slug] <file-or-dir>",
		Short: "Bulk-ingest Markdown or text documents into a project's searchable notes store",
		Example: `  # Ingest a single spec file
  folio ingest tahiti docs/architecture.md

  # Recursively ingest all Markdown docs from a directory (uses .folio if slug is omitted)
  folio ingest ./docs --pattern "*.md" --recursive`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var slug, targetPath string
			var err error
			if len(args) == 1 {
				slug, err = resolveSlugOrBound("")
				if err != nil {
					return err
				}
				targetPath = args[0]
			} else {
				slug = args[0]
				targetPath = args[1]
			}

			_, engine, closeFn, err := openEngine(cmd.Context(), *configPath, true)
			if err != nil {
				return err
			}
			defer closeFn()

			summary, err := engine.IngestFiles(cmd.Context(), project.IngestInput{
				Project:   slug,
				Path:      filepath.Clean(targetPath),
				Patterns:  patterns,
				Recursive: recursive,
				Agent:     agent,
			})
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), summary)
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "Ingest complete for %q: %d new, %d updated, %d skipped, %d failed\n",
				summary.Project, summary.Ingested, summary.Updated, summary.Skipped, summary.Failed)
			if len(summary.Items) > 0 {
				tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
				_, _ = fmt.Fprintln(tw, "STATUS\tKEY\tPATH\tDETAIL")
				for _, item := range summary.Items {
					_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", item.Status, item.Key, item.Path, item.Reason)
				}
				if err := tw.Flush(); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().StringSliceVar(&patterns, "pattern", nil, "File glob patterns to include when walking a directory (e.g., \"*.md,*.txt\")")
	cmd.Flags().BoolVarP(&recursive, "recursive", "r", false, "Walk subdirectories recursively")
	cmd.Flags().StringVar(&agent, "agent", "cli", "Attribution label")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output JSON")
	return cmd
}

func newSearchCmd(configPath *string) *cobra.Command {
	var (
		limit          int
		sources        []string
		status         string
		includeHistory bool
		asJSON         bool
	)
	cmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Search across all projects' canonical state, notes, activity, and entities",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, engine, closeFn, err := openEngine(cmd.Context(), *configPath, true)
			if err != nil {
				return err
			}
			defer closeFn()

			res, err := engine.SearchAll(cmd.Context(), args[0], &project.SearchAllOpts{
				RecallOpts: project.RecallOpts{
					Limit:          limit,
					Sources:        sources,
					IncludeHistory: includeHistory,
				},
				Status: status,
			})
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), res)
			}
			return printCrossProjectSearch(cmd.OutOrStdout(), res)
		},
	}
	cmd.Flags().IntVar(&limit, "limit", project.DefaultRecallLimit, "Max results per category")
	cmd.Flags().StringSliceVar(&sources, "source", nil, "Filter sources: state, notes, activity, entities")
	cmd.Flags().StringVar(&status, "status", "active", "Project status filter: active, archived, or all")
	cmd.Flags().BoolVar(&includeHistory, "include-history", false, "Include version history for matching canonical state items")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output JSON")
	return cmd
}

func printCrossProjectSearch(w io.Writer, res *project.RecallResult) error {
	total := len(res.CanonicalState) + len(res.Notes) + len(res.Activity) + len(res.Entities)
	if total == 0 {
		_, _ = fmt.Fprintf(w, "No matches for %q across %d project(s).\n", res.Query, len(res.SearchedProjects))
		return nil
	}
	if len(res.CanonicalState) > 0 {
		_, _ = fmt.Fprintln(w, "Canonical State:")
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "PROJECT\tKIND\tKEY\tSTATUS\tCONTENT")
		for _, h := range res.CanonicalState {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", h.Project, h.Kind, h.Key, h.Status, h.Content)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(w)
	}
	if len(res.Notes) > 0 {
		_, _ = fmt.Fprintln(w, "Notes:")
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "PROJECT\tTITLE\tSOURCE\tSNIPPET")
		for _, n := range res.Notes {
			snippet := strings.ReplaceAll(n.Content, "\n", " ")
			if len(snippet) > 90 {
				snippet = snippet[:87] + "..."
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", n.Project, n.DocumentTitle, n.Source, snippet)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(w)
	}
	if len(res.Activity) > 0 {
		_, _ = fmt.Fprintln(w, "Activity:")
		for _, a := range res.Activity {
			_, _ = fmt.Fprintf(w, "  [%s] %s (%s): %s\n", a.Project, a.Timestamp.UTC().Format("2006-01-02 15:04Z"), a.Agent, a.Content)
		}
		_, _ = fmt.Fprintln(w)
	}
	if len(res.Entities) > 0 {
		_, _ = fmt.Fprintln(w, "Entities:")
		for _, e := range res.Entities {
			_, _ = fmt.Fprintf(w, "  [%s] %s (%s)\n", e.Project, e.Name, e.Type)
		}
	}
	return nil
}

func newTUICmd(configPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "tui [slug]",
		Short: "Open the interactive terminal UI to inspect and curate project memory",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			slug := ""
			if len(args) > 0 {
				slug = strings.TrimSpace(args[0])
			} else if bound, _, err := config.FindProjectBinding(""); err == nil && bound != "" {
				slug = bound
			}

			_, engine, closeFn, err := openEngine(cmd.Context(), *configPath, true)
			if err != nil {
				return err
			}
			defer closeFn()

			return tui.Run(cmd.Context(), engine, slug)
		},
	}
}
