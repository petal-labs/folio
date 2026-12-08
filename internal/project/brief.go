package project

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// Brief compiles a compact, token-budgeted session-opener snapshot of a project.
func (e *Engine) Brief(ctx context.Context, slug string, opts *BriefOpts) (*Brief, error) {
	meta, err := e.Resolve(ctx, slug)
	if err != nil {
		return nil, err
	}

	recentLimit := DefaultRecentLimit
	includeDone := false
	includeEntities := true
	if opts != nil {
		if opts.RecentLimit > 0 {
			recentLimit = min(opts.RecentLimit, MaxRecentLimit)
		}
		includeDone = opts.IncludeDoneTasks
		includeEntities = opts.IncludeEntities
	}

	ns := meta.Namespace

	allDecisions, err := e.listDecisions(ctx, ns)
	if err != nil {
		return nil, err
	}
	activeDecisions := make([]Decision, 0, len(allDecisions))
	for _, d := range allDecisions {
		if d.Status == DecisionActive {
			activeDecisions = append(activeDecisions, d)
		}
	}
	sort.SliceStable(activeDecisions, func(i, j int) bool {
		return activeDecisions[i].Pinned && !activeDecisions[j].Pinned
	})
	decisionsTruncated := false
	if len(activeDecisions) > MaxBriefSectionItems {
		activeDecisions = activeDecisions[:MaxBriefSectionItems]
		decisionsTruncated = true
	}

	allTasks, err := e.listTasks(ctx, ns)
	if err != nil {
		return nil, err
	}
	tasks := make([]Task, 0, len(allTasks))
	for _, t := range allTasks {
		if !includeDone && t.Status == TaskDone {
			continue
		}
		tasks = append(tasks, t)
	}
	sort.SliceStable(tasks, func(i, j int) bool {
		return tasks[i].Pinned && !tasks[j].Pinned
	})
	tasksTruncated := false
	if len(tasks) > MaxBriefSectionItems {
		tasks = tasks[:MaxBriefSectionItems]
		tasksTruncated = true
	}

	facts, err := e.listFacts(ctx, ns)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(facts, func(i, j int) bool {
		return facts[i].Pinned && !facts[j].Pinned
	})
	factsTruncated := false
	if len(facts) > MaxBriefSectionItems {
		facts = facts[:MaxBriefSectionItems]
		factsTruncated = true
	}

	activity, summary, err := e.readActivityLog(ctx, ns, recentLimit)
	if err != nil {
		return nil, err
	}

	entities := []EntitySummary{}
	if includeEntities {
		entities = e.topEntities(ctx, ns, DefaultBriefEntities)
	}

	brief := &Brief{
		Project:            *meta,
		Decisions:          activeDecisions,
		Tasks:              tasks,
		Facts:              facts,
		RecentActivity:     activity,
		ActivitySummary:    summary,
		Entities:           entities,
		DecisionsTruncated: decisionsTruncated,
		TasksTruncated:     tasksTruncated,
		FactsTruncated:     factsTruncated,
	}
	brief.Markdown = RenderBriefMarkdown(brief)
	return brief, nil
}

// ExportMarkdown renders a full Markdown snapshot of the project (including done tasks).
func (e *Engine) ExportMarkdown(ctx context.Context, slug string) (string, error) {
	b, err := e.Brief(ctx, slug, &BriefOpts{
		RecentLimit:      MaxRecentLimit,
		IncludeDoneTasks: true,
		IncludeEntities:  true,
	})
	if err != nil {
		return "", err
	}
	return b.Markdown, nil
}

// RenderBriefMarkdown formats a Brief into concise, LLM- and human-friendly Markdown.
func RenderBriefMarkdown(b *Brief) string {
	var sb strings.Builder

	fmt.Fprintf(&sb, "# Project: %s (`%s`)\n", b.Project.Name, b.Project.Slug)
	if b.Project.Goal != "" {
		fmt.Fprintf(&sb, "\n**Goal:** %s\n", b.Project.Goal)
	}
	fmt.Fprintf(&sb, "**Status:** %s | **Updated:** %s",
		b.Project.Status, b.Project.UpdatedAt.UTC().Format("2006-01-02 15:04Z"))
	if b.Project.UpdatedBy != "" {
		fmt.Fprintf(&sb, " by `%s`", b.Project.UpdatedBy)
	}
	if len(b.Project.Tags) > 0 {
		fmt.Fprintf(&sb, " | **Tags:** %s", strings.Join(b.Project.Tags, ", "))
	}
	sb.WriteString("\n")

	if len(b.Decisions) > 0 {
		sb.WriteString("\n## Canonical Decisions\n")
		for _, d := range b.Decisions {
			pin := ""
			if d.Pinned {
				pin = "[pinned] "
			}
			fmt.Fprintf(&sb, "- %s**`%s`** (v%d, `%s`): %s", pin, d.Key, d.Version, d.Agent, d.Statement)
			if d.Rationale != "" {
				fmt.Fprintf(&sb, " — *%s*", d.Rationale)
			}
			sb.WriteString("\n")
		}
		if b.DecisionsTruncated {
			sb.WriteString("- *(more decisions exist; use `project_recall` to query)*\n")
		}
	}

	if len(b.Tasks) > 0 {
		sb.WriteString("\n## Tasks\n")
		for _, t := range b.Tasks {
			pin := ""
			if t.Pinned {
				pin = "[pinned] "
			}
			fmt.Fprintf(&sb, "- %s[%s] **`%s`**: %s", pin, t.Status, t.Key, t.Title)
			if t.Owner != "" {
				fmt.Fprintf(&sb, " (@%s)", t.Owner)
			}
			if t.Notes != "" {
				fmt.Fprintf(&sb, " — %s", truncateInline(t.Notes, 120))
			}
			sb.WriteString("\n")
		}
		if b.TasksTruncated {
			sb.WriteString("- *(more tasks exist; use `project_recall` to query)*\n")
		}
	}

	if len(b.Facts) > 0 {
		sb.WriteString("\n## Pinned Facts\n")
		for _, f := range b.Facts {
			pin := ""
			if f.Pinned {
				pin = "[pinned] "
			}
			fmt.Fprintf(&sb, "- %s**`%s`**: %s", pin, f.Key, f.Content)
			if f.Agent != "" {
				fmt.Fprintf(&sb, " (`%s`)", f.Agent)
			}
			sb.WriteString("\n")
		}
		if b.FactsTruncated {
			sb.WriteString("- *(more facts exist; use `project_recall` to query)*\n")
		}
	}

	if b.ActivitySummary != "" {
		sb.WriteString("\n## Earlier Activity Summary\n")
		sb.WriteString(b.ActivitySummary)
		sb.WriteString("\n")
	}

	if len(b.RecentActivity) > 0 {
		sb.WriteString("\n## Recent Activity\n")
		for _, a := range b.RecentActivity {
			ts := a.Timestamp.UTC().Format("2006-01-02 15:04Z")
			agent := a.Agent
			if agent == "" {
				agent = "unknown"
			}
			fmt.Fprintf(&sb, "- `%s` `[%s]` %s\n", ts, agent, a.Content)
		}
	}

	if len(b.Entities) > 0 {
		sb.WriteString("\n## Key Entities\n")
		names := make([]string, 0, len(b.Entities))
		for _, ent := range b.Entities {
			names = append(names, fmt.Sprintf("%s (%s)", ent.Name, ent.Type))
		}
		sb.WriteString(strings.Join(names, ", "))
		sb.WriteString("\n")
	}

	return sb.String()
}
