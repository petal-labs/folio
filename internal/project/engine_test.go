package project

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/petal-labs/cortex/v2/pkg/cortex"
)

func newTestEngine(t *testing.T) *Engine {
	t.Helper()
	ctx := context.Background()
	client, err := cortex.Open(ctx, cortex.WithSQLite(t.TempDir()))
	if err != nil {
		t.Fatalf("cortex.Open failed: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	eng, err := NewEngine(client, &EngineOpts{HasEmbeddings: false})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	return eng
}

func TestAutoCreateUpdateBriefAndRecall(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	// Auto-create project via project_update (goal).
	goalRes, err := eng.Update(ctx, UpdateInput{
		Project: "tahiti",
		Kind:    KindGoal,
		Title:   "Tahiti",
		Content: "Sandboxed guest runtime for autonomous agents",
		Agent:   "claude-code",
	})
	if err != nil {
		t.Fatalf("Update(goal) failed: %v", err)
	}
	if !goalRes.CreatedProject {
		t.Fatal("expected CreatedProject=true on first update")
	}

	// Add canonical decision, task, fact, note, and handoff from different agents.
	decRes, err := eng.Update(ctx, UpdateInput{
		Project:   "tahiti",
		Kind:      KindDecision,
		Key:       "storage-backend",
		Content:   "Use SQLite with WAL mode locally and Postgres for hosted deployments.",
		Rationale: "Zero infrastructure for solo users.",
		Agent:     "codex",
	})
	if err != nil {
		t.Fatalf("Update(decision) failed: %v", err)
	}
	if decRes.Version != 1 {
		t.Fatalf("expected decision version 1, got %d", decRes.Version)
	}

	if _, err := eng.Update(ctx, UpdateInput{
		Project: "tahiti",
		Kind:    KindTask,
		Key:     "auth-setup",
		Title:   "Configure static bearer tokens",
		Content: "Use pkg/mcpauth with per-agent tokens",
		Status:  string(TaskInProgress),
		Agent:   "antigravity",
	}); err != nil {
		t.Fatalf("Update(task) failed: %v", err)
	}

	if _, err := eng.Update(ctx, UpdateInput{
		Project: "tahiti",
		Kind:    KindFact,
		Key:     "build-tags",
		Content: "Always compile with -tags sqlite_fts5 for FTS5 search.",
		Agent:   "claude-code",
	}); err != nil {
		t.Fatalf("Update(fact) failed: %v", err)
	}

	noteRes, err := eng.Update(ctx, UpdateInput{
		Project: "tahiti",
		Kind:    KindNote,
		Title:   "Benchmark Notes",
		Content: "Observed zero lock contention under single HTTP daemon with WAL enabled for sqlite.",
		Agent:   "codex",
	})
	if err != nil {
		t.Fatalf("Update(note) failed: %v", err)
	}
	if noteRes.DocumentID == "" {
		t.Fatal("expected non-empty DocumentID for note")
	}

	if _, err := eng.Update(ctx, UpdateInput{
		Project: "tahiti",
		Kind:    KindHandoff,
		Content: "Finished initial auth wiring; next agent should run integration tests.",
		Agent:   "antigravity",
	}); err != nil {
		t.Fatalf("Update(handoff) failed: %v", err)
	}

	// Brief should assemble all canonical items + recent cross-agent activity.
	brief, err := eng.Brief(ctx, "tahiti", nil)
	if err != nil {
		t.Fatalf("Brief failed: %v", err)
	}
	if brief.Project.Name != "Tahiti" {
		t.Fatalf("expected name Tahiti, got %q", brief.Project.Name)
	}
	if len(brief.Decisions) != 1 || brief.Decisions[0].Agent != "codex" {
		t.Fatalf("unexpected decisions: %+v", brief.Decisions)
	}
	if len(brief.Tasks) != 1 || brief.Tasks[0].Status != TaskInProgress {
		t.Fatalf("unexpected tasks: %+v", brief.Tasks)
	}
	if len(brief.Facts) != 1 {
		t.Fatalf("unexpected facts: %+v", brief.Facts)
	}
	if len(brief.RecentActivity) < 5 {
		t.Fatalf("expected >=5 recent activity entries, got %d", len(brief.RecentActivity))
	}
	if !strings.Contains(brief.Markdown, "storage-backend") || !strings.Contains(brief.Markdown, "antigravity") {
		t.Fatalf("rendered markdown missing expected content:\n%s", brief.Markdown)
	}

	// Recall should find canonical state, notes, and activity with zero embeddings (FTS5).
	recall, err := eng.Recall(ctx, "tahiti", "sqlite", nil)
	if err != nil {
		t.Fatalf("Recall failed: %v", err)
	}
	if len(recall.CanonicalState) == 0 {
		t.Fatalf("expected canonical hits for 'sqlite', got none")
	}
	if len(recall.Notes) == 0 {
		t.Fatalf("expected note hits for 'sqlite', got none")
	}
	if len(recall.Activity) == 0 {
		t.Fatalf("expected activity hits for 'sqlite', got none")
	}
}

func TestOptimisticConcurrencyConflict(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	res1, err := eng.Update(ctx, UpdateInput{
		Project: "demo",
		Kind:    KindDecision,
		Key:     "db",
		Content: "SQLite",
		Agent:   "claude-code",
	})
	if err != nil {
		t.Fatalf("initial update failed: %v", err)
	}

	// Second agent updates without stale version -> succeeds (version 2).
	if _, err := eng.Update(ctx, UpdateInput{
		Project: "demo",
		Kind:    KindDecision,
		Key:     "db",
		Content: "Postgres",
		Agent:   "codex",
	}); err != nil {
		t.Fatalf("second update failed: %v", err)
	}

	// First agent tries to write expecting version 1 -> gets rich VersionConflictError.
	staleVer := res1.Version
	_, err = eng.Update(ctx, UpdateInput{
		Project:         "demo",
		Kind:            KindDecision,
		Key:             "db",
		Content:         "DuckDB",
		Agent:           "claude-code",
		ExpectedVersion: &staleVer,
	})
	var conflict *VersionConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("expected VersionConflictError, got %v", err)
	}
	if conflict.CurrentVersion != 2 || conflict.CurrentAgent != "codex" {
		t.Fatalf("unexpected conflict details: %+v", conflict)
	}
}

func TestRenameIsO1AndPreservesData(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	if _, err := eng.Init(ctx, InitInput{
		Slug:  "old-name",
		Name:  "Old Name",
		Goal:  "Initial goal",
		Agent: "cli",
	}); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	if _, err := eng.Update(ctx, UpdateInput{
		Project: "old-name",
		Kind:    KindFact,
		Key:     "port",
		Content: "9820",
		Agent:   "claude-code",
	}); err != nil {
		t.Fatalf("Update failed: %v", err)
	}

	renamed, err := eng.Rename(ctx, RenameInput{
		OldSlug: "old-name",
		NewSlug: "folio",
		NewName: "Folio",
		Agent:   "cli",
	})
	if err != nil {
		t.Fatalf("Rename failed: %v", err)
	}
	if renamed.Slug != "folio" || renamed.Name != "Folio" {
		t.Fatalf("unexpected renamed meta: %+v", renamed)
	}
	if renamed.Namespace != "old-name" {
		t.Fatalf("expected underlying immutable namespace to stay 'old-name', got %q", renamed.Namespace)
	}

	// Old slug is no longer registered.
	if _, err := eng.Resolve(ctx, "old-name"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected old-name to return ErrNotFound, got %v", err)
	}

	// New slug sees all previously stored facts and activity.
	brief, err := eng.Brief(ctx, "folio", nil)
	if err != nil {
		t.Fatalf("Brief on renamed slug failed: %v", err)
	}
	if len(brief.Facts) != 1 || brief.Facts[0].Content != "9820" {
		t.Fatalf("expected preserved fact after rename, got %+v", brief.Facts)
	}
}

func TestForgetSupersedesDecisionAndDeletesTask(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	if _, err := eng.Update(ctx, UpdateInput{
		Project: "alpha",
		Kind:    KindDecision,
		Key:     "transport",
		Content: "Use SSE only",
		Agent:   "claude-code",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Update(ctx, UpdateInput{
		Project: "alpha",
		Kind:    KindTask,
		Key:     "cleanup",
		Content: "Remove legacy shim",
		Agent:   "codex",
	}); err != nil {
		t.Fatal(err)
	}

	decForget, err := eng.Forget(ctx, ForgetInput{
		Project: "alpha",
		Kind:    KindDecision,
		Key:     "transport",
		Reason:  "Moved to Streamable HTTP",
		Agent:   "antigravity",
	})
	if err != nil {
		t.Fatalf("Forget(decision) failed: %v", err)
	}
	if decForget.Action != "superseded" {
		t.Fatalf("expected superseded, got %q", decForget.Action)
	}

	taskForget, err := eng.Forget(ctx, ForgetInput{
		Project: "alpha",
		Kind:    KindTask,
		Key:     "cleanup",
		Agent:   "antigravity",
	})
	if err != nil {
		t.Fatalf("Forget(task) failed: %v", err)
	}
	if taskForget.Action != "deleted" {
		t.Fatalf("expected deleted, got %q", taskForget.Action)
	}

	// Neither should clutter the brief now.
	brief, err := eng.Brief(ctx, "alpha", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(brief.Decisions) != 0 || len(brief.Tasks) != 0 {
		t.Fatalf("expected empty brief after forget, got decisions=%d tasks=%d", len(brief.Decisions), len(brief.Tasks))
	}

	// Superseded decision is still searchable via recall for historical context.
	recall, err := eng.Recall(ctx, "alpha", "SSE", &RecallOpts{Sources: []string{"state"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(recall.CanonicalState) != 1 || recall.CanonicalState[0].Status != string(DecisionSuperseded) {
		t.Fatalf("expected superseded decision in recall, got %+v", recall.CanonicalState)
	}
}

func TestReadyProbe(t *testing.T) {
	eng := newTestEngine(t)
	if err := eng.Ready(context.Background()); err != nil {
		t.Fatalf("expected Ready to succeed, got %v", err)
	}
}

func TestConcurrentAutoCreateOnlyCreatesOnce(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	const workers = 10
	var (
		wg           sync.WaitGroup
		createdCount atomic.Int32
		errCh        = make(chan error, workers)
	)

	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			res, err := eng.Update(ctx, UpdateInput{
				Project: "race-proj",
				Kind:    KindFact,
				Key:     fmt.Sprintf("fact-%d", idx),
				Content: fmt.Sprintf("value %d", idx),
				Agent:   fmt.Sprintf("agent-%d", idx),
			})
			if err != nil {
				errCh <- err
				return
			}
			if res.CreatedProject {
				createdCount.Add(1)
			}
		}(i)
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent Update failed: %v", err)
	}
	if got := createdCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 goroutine to auto-create project, got %d", got)
	}

	listed, err := eng.List(ctx, &ListOpts{Status: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Slug != "race-proj" {
		t.Fatalf("expected single race-proj in registry, got %+v", listed)
	}
}

func TestConcurrentRenameSerializesCleanly(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	if _, err := eng.Init(ctx, InitInput{Slug: "orig", Goal: "Test", Agent: "cli"}); err != nil {
		t.Fatal(err)
	}

	var (
		wg      sync.WaitGroup
		winners atomic.Int32
	)
	targets := []string{"target-a", "target-b"}
	for _, target := range targets {
		wg.Add(1)
		go func(dst string) {
			defer wg.Done()
			if _, err := eng.Rename(ctx, RenameInput{
				OldSlug: "orig",
				NewSlug: dst,
				Agent:   "cli",
			}); err == nil {
				winners.Add(1)
			}
		}(target)
	}
	wg.Wait()

	if winners.Load() != 1 {
		t.Fatalf("expected exactly 1 rename winner, got %d", winners.Load())
	}

	listed, err := eng.List(ctx, &ListOpts{Status: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 {
		t.Fatalf("expected exactly 1 registry entry after concurrent rename, got %+v", listed)
	}
}

func TestMultiProjectActivityLogsDoNotCollide(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	for _, slug := range []string{"proj-one", "proj-two"} {
		if _, err := eng.Init(ctx, InitInput{Slug: slug, Goal: "Goal for " + slug, Agent: "cli"}); err != nil {
			t.Fatalf("Init(%s) failed: %v", slug, err)
		}
		if _, err := eng.Update(ctx, UpdateInput{
			Project: slug,
			Kind:    KindHandoff,
			Content: "Handoff for " + slug,
			Agent:   "claude-code",
		}); err != nil {
			t.Fatalf("Update(handoff %s) failed: %v", slug, err)
		}
	}

	for _, slug := range []string{"proj-one", "proj-two"} {
		entries, _, err := eng.Log(ctx, slug, 10)
		if err != nil {
			t.Fatalf("Log(%s) failed: %v", slug, err)
		}
		if len(entries) != 2 {
			t.Fatalf("Log(%s) expected 2 entries, got %d: %+v", slug, len(entries), entries)
		}
		if !strings.Contains(entries[1].Content, slug) {
			t.Fatalf("Log(%s) had cross-contaminated content: %+v", slug, entries)
		}
	}
}
