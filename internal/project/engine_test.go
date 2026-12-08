package project

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

func TestSimilarKeyCollisionHints(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	// Initial decision: no similar existing keys.
	res1, err := eng.Update(ctx, UpdateInput{
		Project: "folio",
		Kind:    KindDecision,
		Key:     "storage-backend",
		Content: "Use SQLite with WAL locally and pgvector for hosted deployments.",
		Agent:   "claude-code",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res1.SimilarExistingKeys) != 0 {
		t.Fatalf("expected no hints on first key, got %+v", res1.SimilarExistingKeys)
	}

	// Updating the exact same key should NOT trigger a collision warning.
	resSame, err := eng.Update(ctx, UpdateInput{
		Project: "folio",
		Kind:    KindDecision,
		Key:     "storage-backend",
		Content: "Use SQLite with WAL locally and Postgres pgvector for hosted.",
		Agent:   "codex",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resSame.SimilarExistingKeys) != 0 {
		t.Fatalf("updating existing key should not emit collision hint, got %+v", resSame.SimilarExistingKeys)
	}

	// Creating a near-duplicate key should return storage-backend as a hint.
	resDup, err := eng.Update(ctx, UpdateInput{
		Project: "folio",
		Kind:    KindDecision,
		Key:     "storage-engine",
		Content: "SQLite WAL locally and Postgres pgvector hosted",
		Agent:   "opencode",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resDup.SimilarExistingKeys) == 0 || resDup.SimilarExistingKeys[0].Key != "storage-backend" {
		t.Fatalf("expected similar key hint for storage-backend, got %+v", resDup.SimilarExistingKeys)
	}

	// Unrelated key should not trigger false warnings.
	resUnrelated, err := eng.Update(ctx, UpdateInput{
		Project: "folio",
		Kind:    KindDecision,
		Key:     "color-palette",
		Content: "Use solarized dark theme for terminal output",
		Agent:   "antigravity",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resUnrelated.SimilarExistingKeys) != 0 {
		t.Fatalf("expected no hints for unrelated key, got %+v", resUnrelated.SimilarExistingKeys)
	}
}

func TestNoteLifecycleUpdateListAndForget(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	// Create note with key "arch-spec".
	n1, err := eng.Update(ctx, UpdateInput{
		Project: "tahiti",
		Kind:    KindNote,
		Key:     "arch-spec",
		Title:   "Architecture Spec v1",
		Content: "Initial draft mentions firecracker microvms.",
		Agent:   "claude-code",
	})
	if err != nil {
		t.Fatalf("create note failed: %v", err)
	}
	if n1.DocumentID == "" || n1.Version != 1 {
		t.Fatalf("unexpected note create result: %+v", n1)
	}

	// Update same key "arch-spec" -> replaces old doc cleanly.
	n2, err := eng.Update(ctx, UpdateInput{
		Project: "tahiti",
		Kind:    KindNote,
		Key:     "arch-spec",
		Title:   "Architecture Spec v2",
		Content: "Revised spec uses cloud-hypervisor instead.",
		Agent:   "codex",
	})
	if err != nil {
		t.Fatalf("replace note failed: %v", err)
	}
	if n2.ReplacedDocumentID != n1.DocumentID {
		t.Fatalf("expected ReplacedDocumentID=%q, got %q", n1.DocumentID, n2.ReplacedDocumentID)
	}
	if n2.Version != 2 {
		t.Fatalf("expected version 2, got %d", n2.Version)
	}

	// ListNotes should show only 1 note with updated title and version 2.
	notes, err := eng.ListNotes(ctx, "tahiti")
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || notes[0].Key != "arch-spec" || notes[0].Title != "Architecture Spec v2" {
		t.Fatalf("unexpected ListNotes output: %+v", notes)
	}

	// Recall should find new content ("cloud-hypervisor") and NOT stale replaced content ("firecracker").
	rNew, err := eng.Recall(ctx, "tahiti", "cloud-hypervisor", &RecallOpts{Sources: []string{"notes"}})
	if err != nil || len(rNew.Notes) != 1 {
		t.Fatalf("expected 1 hit for cloud-hypervisor, got err=%v notes=%+v", err, rNew)
	}
	rOld, err := eng.Recall(ctx, "tahiti", "firecracker", &RecallOpts{Sources: []string{"notes"}})
	if err != nil || len(rOld.Notes) != 0 {
		t.Fatalf("expected 0 hits for replaced content firecracker, got err=%v notes=%+v", err, rOld)
	}

	// Forget note -> removes both document and index.
	fRes, err := eng.Forget(ctx, ForgetInput{
		Project: "tahiti",
		Kind:    KindNote,
		Key:     "arch-spec",
		Reason:  "Moved to repo docs",
		Agent:   "t3code",
	})
	if err != nil || fRes.Action != "deleted" {
		t.Fatalf("Forget(note) failed: err=%v res=%+v", err, fRes)
	}
	notesAfter, err := eng.ListNotes(ctx, "tahiti")
	if err != nil || len(notesAfter) != 0 {
		t.Fatalf("expected 0 notes after forget, got err=%v notes=%+v", err, notesAfter)
	}
}

func TestPinnedItemsSurviveBriefTruncation(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	pinTrue := true
	if _, err := eng.Update(ctx, UpdateInput{
		Project: "long-proj",
		Kind:    KindDecision,
		Key:     "core-invariant",
		Content: "Never store plaintext bearer tokens on disk.",
		Pinned:  &pinTrue,
		Agent:   "claude-code",
	}); err != nil {
		t.Fatal(err)
	}

	// Add 28 newer unpinned decisions (> MaxBriefSectionItems = 25).
	for i := range 28 {
		if _, err := eng.Update(ctx, UpdateInput{
			Project: "long-proj",
			Kind:    KindDecision,
			Key:     fmt.Sprintf("minor-dec-%02d", i),
			Content: fmt.Sprintf("Minor choice %d", i),
			Agent:   "codex",
		}); err != nil {
			t.Fatal(err)
		}
	}

	brief, err := eng.Brief(ctx, "long-proj", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !brief.DecisionsTruncated {
		t.Fatal("expected DecisionsTruncated=true")
	}
	if len(brief.Decisions) != MaxBriefSectionItems {
		t.Fatalf("expected %d decisions, got %d", MaxBriefSectionItems, len(brief.Decisions))
	}
	if brief.Decisions[0].Key != "core-invariant" || !brief.Decisions[0].Pinned {
		t.Fatalf("expected pinned core-invariant first in brief, got %+v", brief.Decisions[0])
	}
	if !strings.Contains(brief.Markdown, "[pinned] **`core-invariant`**") {
		t.Fatalf("expected [pinned] badge in markdown:\n%s", brief.Markdown)
	}

	// Updating core-invariant without specifying Pinned preserves pinned=true.
	if _, err := eng.Update(ctx, UpdateInput{
		Project: "long-proj",
		Kind:    KindDecision,
		Key:     "core-invariant",
		Content: "Never store plaintext bearer tokens on disk (SHA-256 only).",
		Agent:   "t3code",
	}); err != nil {
		t.Fatal(err)
	}
	brief2, err := eng.Brief(ctx, "long-proj", nil)
	if err != nil {
		t.Fatal(err)
	}
	if brief2.Decisions[0].Key != "core-invariant" || !brief2.Decisions[0].Pinned {
		t.Fatalf("expected pinned flag preserved across update, got %+v", brief2.Decisions[0])
	}
}

func TestVersionHistoryAndRecallWithHistory(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	if _, err := eng.Update(ctx, UpdateInput{
		Project: "hist-proj",
		Kind:    KindDecision,
		Key:     "transport",
		Content: "Use stdio transport only",
		Agent:   "claude-code",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Update(ctx, UpdateInput{
		Project: "hist-proj",
		Kind:    KindDecision,
		Key:     "transport",
		Content: "Use Streamable HTTP as default transport",
		Agent:   "codex",
	}); err != nil {
		t.Fatal(err)
	}

	hist, err := eng.History(ctx, "hist-proj", KindDecision, "transport", 10)
	if err != nil {
		t.Fatalf("History failed: %v", err)
	}
	if len(hist) < 2 {
		t.Fatalf("expected >=2 history versions, got %d: %+v", len(hist), hist)
	}

	recall, err := eng.Recall(ctx, "hist-proj", "Streamable HTTP", &RecallOpts{
		Sources:        []string{"state"},
		IncludeHistory: true,
	})
	if err != nil {
		t.Fatalf("Recall with IncludeHistory failed: %v", err)
	}
	if len(recall.CanonicalState) != 1 {
		t.Fatalf("expected 1 canonical hit, got %+v", recall.CanonicalState)
	}
	if len(recall.CanonicalState[0].History) < 2 {
		t.Fatalf("expected >=2 history entries attached to canonical hit, got %+v", recall.CanonicalState[0].History)
	}
}

func TestProjectLifecycleArchiveUnarchiveAndDelete(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	if _, err := eng.Init(ctx, InitInput{Slug: "temp-proj", Name: "Temp", Goal: "Test lifecycle", Agent: "cli"}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Update(ctx, UpdateInput{Project: "temp-proj", Kind: KindDecision, Key: "d1", Content: "Use Go", Agent: "cli"}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Update(ctx, UpdateInput{Project: "temp-proj", Kind: KindNote, Key: "n1", Content: "Some note body", Agent: "cli"}); err != nil {
		t.Fatal(err)
	}

	// Archive hides from default active list and appears under archived.
	archived, err := eng.SetStatus(ctx, "temp-proj", StatusArchived, "cli")
	if err != nil || archived.Status != StatusArchived {
		t.Fatalf("SetStatus(archived) failed: err=%v meta=%+v", err, archived)
	}
	activeList, err := eng.List(ctx, &ListOpts{Status: "active"})
	if err != nil || len(activeList) != 0 {
		t.Fatalf("expected 0 active projects, got err=%v list=%+v", err, activeList)
	}
	archList, err := eng.List(ctx, &ListOpts{Status: "archived"})
	if err != nil || len(archList) != 1 {
		t.Fatalf("expected 1 archived project, got err=%v list=%+v", err, archList)
	}

	// Unarchive restores to active.
	restored, err := eng.SetStatus(ctx, "temp-proj", StatusActive, "cli")
	if err != nil || restored.Status != StatusActive {
		t.Fatalf("SetStatus(active) failed: err=%v meta=%+v", err, restored)
	}

	// DeleteProject removes registry, context keys, collections, and threads.
	delRes, err := eng.DeleteProject(ctx, "temp-proj")
	if err != nil {
		t.Fatalf("DeleteProject failed: %v", err)
	}
	if delRes.ContextKeysDeleted == 0 || delRes.CollectionsDeleted == 0 || delRes.ThreadsCleared == 0 {
		t.Fatalf("expected non-zero deletions across stores, got %+v", delRes)
	}
	if _, err := eng.Resolve(ctx, "temp-proj"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestIngestFilesIdempotentAndRecursive(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	docsDir := t.TempDir()
	subDir := filepath.Join(docsDir, "adr")
	hiddenDir := filepath.Join(docsDir, ".git")
	if err := os.MkdirAll(subDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(hiddenDir, 0o750); err != nil {
		t.Fatal(err)
	}

	adrPath := filepath.Join(subDir, "001-storage.md")
	if err := os.WriteFile(adrPath, []byte("# Storage ADR\n\nWe use SQLite with WAL mode for local Folio storage.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docsDir, "README.md"), []byte("# Overview\n\nTop-level architecture.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docsDir, "ignored.log"), []byte("not markdown"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hiddenDir, "secret.md"), []byte("# Hidden\n\nShould not be ingested.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// First recursive ingest with *.md pattern: ingests 2 files (skips .log and .git).
	sum1, err := eng.IngestFiles(ctx, IngestInput{
		Project:   "docs-proj",
		Path:      docsDir,
		Patterns:  []string{"*.md"},
		Recursive: true,
		Agent:     "cli",
	})
	if err != nil {
		t.Fatalf("IngestFiles #1 failed: %v", err)
	}
	if sum1.Ingested != 2 || sum1.Updated != 0 || sum1.Skipped != 0 || sum1.Failed != 0 {
		t.Fatalf("unexpected first ingest summary: %+v", sum1)
	}

	// Second run with unchanged files -> 100% idempotent skip.
	sum2, err := eng.IngestFiles(ctx, IngestInput{
		Project:   "docs-proj",
		Path:      docsDir,
		Patterns:  []string{"*.md"},
		Recursive: true,
		Agent:     "cli",
	})
	if err != nil {
		t.Fatalf("IngestFiles #2 failed: %v", err)
	}
	if sum2.Ingested != 0 || sum2.Updated != 0 || sum2.Skipped != 2 {
		t.Fatalf("expected 2 skipped on unchanged re-ingest, got %+v", sum2)
	}

	// Modify one file -> updates in place, skips the other.
	if err := os.WriteFile(adrPath, []byte("# Storage ADR v2\n\nSwitched to pgvector for hosted clusters.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum3, err := eng.IngestFiles(ctx, IngestInput{
		Project:   "docs-proj",
		Path:      docsDir,
		Patterns:  []string{"*.md"},
		Recursive: true,
		Agent:     "cli",
	})
	if err != nil {
		t.Fatalf("IngestFiles #3 failed: %v", err)
	}
	if sum3.Updated != 1 || sum3.Skipped != 1 {
		t.Fatalf("expected 1 updated and 1 skipped, got %+v", sum3)
	}

	// Recall finds updated content in zero-embedding mode.
	rec, err := eng.Recall(ctx, "docs-proj", "pgvector", &RecallOpts{Sources: []string{"notes"}})
	if err != nil || len(rec.Notes) != 1 {
		t.Fatalf("expected 1 recalled note for pgvector, got err=%v res=%+v", err, rec)
	}
}

func TestSearchAllAcrossProjectsAndAccessFilter(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	if _, err := eng.Update(ctx, UpdateInput{
		Project: "alpha",
		Kind:    KindDecision,
		Key:     "auth-mode",
		Content: "Use Bearer SHA-256 tokens for MCP authentication.",
		Agent:   "claude-code",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Update(ctx, UpdateInput{
		Project: "beta",
		Kind:    KindFact,
		Key:     "token-format",
		Content: "Bearer tokens start with the folio_ prefix.",
		Agent:   "codex",
	}); err != nil {
		t.Fatal(err)
	}

	// Unscoped SearchAll finds hits from both projects tagged with their project slug.
	all, err := eng.SearchAll(ctx, "Bearer", &SearchAllOpts{
		RecallOpts: RecallOpts{Sources: []string{"state"}},
	})
	if err != nil {
		t.Fatalf("SearchAll failed: %v", err)
	}
	if all.Project != "*" || len(all.CanonicalState) != 2 {
		t.Fatalf("expected 2 cross-project hits, got %+v", all)
	}
	seen := map[string]bool{}
	for _, h := range all.CanonicalState {
		seen[h.Project] = true
	}
	if !seen["alpha"] || !seen["beta"] {
		t.Fatalf("expected hits tagged with alpha and beta, got %+v", seen)
	}

	// Scoped AllowedProjects filter excludes beta.
	scoped, err := eng.SearchAll(ctx, "Bearer", &SearchAllOpts{
		RecallOpts: RecallOpts{Sources: []string{"state"}},
		AllowedProjects: func(slug, _ string) bool {
			return slug == "alpha"
		},
	})
	if err != nil {
		t.Fatalf("scoped SearchAll failed: %v", err)
	}
	if len(scoped.CanonicalState) != 1 || scoped.CanonicalState[0].Project != "alpha" {
		t.Fatalf("expected only alpha hit under scope filter, got %+v", scoped.CanonicalState)
	}
}
