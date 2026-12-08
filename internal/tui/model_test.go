package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/petal-labs/cortex/v2/pkg/cortex"

	"github.com/petal-labs/folio/internal/project"
)

func newTestEngine(t *testing.T) *project.Engine {
	t.Helper()
	ctx := context.Background()
	client, err := cortex.Open(ctx, cortex.WithSQLite(t.TempDir()))
	if err != nil {
		t.Fatalf("cortex.Open failed: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	eng, err := project.NewEngine(client, &project.EngineOpts{HasEmbeddings: false})
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	return eng
}

func runCmd(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for cmd != nil {
		msg := cmd()
		if msg == nil {
			break
		}
		var next tea.Model
		next, cmd = m.Update(msg)
		m = next.(Model)
	}
	return m
}

func TestTUIInspectionAndCurationFlow(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	if _, err := eng.Init(ctx, project.InitInput{
		Slug:  "tahiti",
		Name:  "Tahiti",
		Goal:  "Build sandboxed cloud coding VMs",
		Agent: "cli",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Update(ctx, project.UpdateInput{
		Project:   "tahiti",
		Kind:      project.KindDecision,
		Key:       "guest-runtime",
		Content:   "Use Firecracker microVMs for isolation",
		Rationale: "Sub-second cold start",
		Agent:     "claude-code",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Update(ctx, project.UpdateInput{
		Project: "tahiti",
		Kind:    project.KindTask,
		Key:     "wire-vsock",
		Content: "Wire vsock proxy for host IPC",
		Status:  "open",
		Owner:   "codex",
		Agent:   "codex",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Update(ctx, project.UpdateInput{
		Project: "tahiti",
		Kind:    project.KindFact,
		Key:     "host-kernel",
		Content: "Linux 6.8 with KVM enabled",
		Agent:   "cli",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Update(ctx, project.UpdateInput{
		Project: "tahiti",
		Kind:    project.KindNote,
		Key:     "network-spec",
		Title:   "Network Spec",
		Content: "Each microVM gets an isolated TAP interface with nftables egress rules.",
		Agent:   "opencode",
	}); err != nil {
		t.Fatal(err)
	}

	m := New(ctx, eng, "tahiti")
	m = runCmd(t, m, m.Init())

	if m.tab != tabDecisions || m.selected != "tahiti" {
		t.Fatalf("expected Decisions tab on tahiti, got tab=%v selected=%q", m.tab, m.selected)
	}

	// Render Decisions view and toggle pin with 'p'.
	view := m.View()
	if !strings.Contains(view, "guest-runtime") || !strings.Contains(view, "Build sandboxed cloud coding VMs") {
		t.Fatalf("expected decision and goal in view:\n%s", view)
	}

	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	m = runCmd(t, next.(Model), cmd)
	if len(m.brief.Decisions) != 1 || !m.brief.Decisions[0].Pinned {
		t.Fatalf("expected decision guest-runtime to be pinned, got %+v", m.brief.Decisions)
	}

	// Switch to Tasks tab ('3') and cycle task status with 't' (open -> in_progress -> done).
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'3'}})
	m = next.(Model)
	if m.tab != tabTasks {
		t.Fatalf("expected tabTasks, got %v", m.tab)
	}
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	m = runCmd(t, next.(Model), cmd)
	if m.brief.Tasks[0].Status != project.TaskInProgress {
		t.Fatalf("expected task status in_progress, got %s", m.brief.Tasks[0].Status)
	}
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	m = runCmd(t, next.(Model), cmd)
	if m.brief.Tasks[0].Status != project.TaskDone {
		t.Fatalf("expected task status done, got %s", m.brief.Tasks[0].Status)
	}

	// Switch to Facts/Notes tab ('4'), move down to Note row, verify note body preview renders.
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'4'}})
	m = runCmd(t, next.(Model), cmd)
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	m = runCmd(t, next.(Model), cmd)
	knowView := m.View()
	if !strings.Contains(knowView, "Note Preview") || !strings.Contains(knowView, "isolated TAP interface") {
		t.Fatalf("expected note preview in knowledge view:\n%s", knowView)
	}

	// Delete the selected note with 'x'.
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	m = runCmd(t, next.(Model), cmd)
	if len(m.notes) != 0 {
		t.Fatalf("expected 0 notes after delete, got %+v", m.notes)
	}

	// Switch to Activity tab ('5') and verify log entries render.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'5'}})
	m = next.(Model)
	actView := m.View()
	if !strings.Contains(actView, "[tui") {
		t.Fatalf("expected tui actions in activity view:\n%s", actView)
	}

	// Switch to Projects tab ('1') and toggle archive with 'a'.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	m = next.(Model)
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	m = runCmd(t, next.(Model), cmd)
	if len(m.projects) != 1 || m.projects[0].Status != project.StatusArchived {
		t.Fatalf("expected tahiti archived after 'a', got %+v", m.projects)
	}

	// Quit key returns tea.Quit.
	_, quitCmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if quitCmd == nil {
		t.Fatal("expected quit command on 'q'")
	}
}

func TestTUINavigationEmptyStatesAndAdditionalMutations(t *testing.T) {
	ctx := context.Background()
	eng := newTestEngine(t)

	// Empty state across all 5 tabs renders cleanly without panicking.
	empty := New(ctx, eng, "")
	empty = runCmd(t, empty, empty.Init())
	next, _ := empty.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	empty = next.(Model)
	for range 5 {
		_ = empty.View()
		next, _ = empty.Update(tea.KeyMsg{Type: tea.KeyTab})
		empty = next.(Model)
	}
	next, _ = empty.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	empty = next.(Model)
	if empty.tab != tabActivity {
		t.Fatalf("expected Shift+Tab from tabProjects to wrap to tabActivity, got %v", empty.tab)
	}

	// Seed a project and test opening from Projects tab via Enter, pinning fact/task, superseding decision, deleting task.
	if _, err := eng.Update(ctx, project.UpdateInput{Project: "demo", Kind: project.KindDecision, Key: "d1", Content: "Decision one", Agent: "cli"}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Update(ctx, project.UpdateInput{Project: "demo", Kind: project.KindTask, Key: "t1", Content: "Task one", Agent: "cli"}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Update(ctx, project.UpdateInput{Project: "demo", Kind: project.KindFact, Key: "f1", Content: "Fact one", Agent: "cli"}); err != nil {
		t.Fatal(err)
	}

	m := New(ctx, eng, "")
	m = runCmd(t, m, m.Init())
	if m.tab != tabProjects {
		t.Fatalf("expected tabProjects initially, got %v", m.tab)
	}
	// Press Enter on project -> opens Decisions tab.
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = runCmd(t, next.(Model), cmd)
	if m.tab != tabDecisions || m.selected != "demo" {
		t.Fatalf("expected Decisions tab on demo after Enter, got tab=%v selected=%q", m.tab, m.selected)
	}
	// Supersede decision with 'x'.
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	m = runCmd(t, next.(Model), cmd)
	if len(m.brief.Decisions) != 0 {
		t.Fatalf("expected 0 active decisions after supersede, got %+v", m.brief.Decisions)
	}

	// Pin and then delete task on Tasks tab.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'3'}})
	m = next.(Model)
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	m = runCmd(t, next.(Model), cmd)
	if !m.brief.Tasks[0].Pinned {
		t.Fatal("expected task t1 pinned")
	}
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	m = runCmd(t, next.(Model), cmd)
	if len(m.brief.Tasks) != 0 {
		t.Fatalf("expected 0 tasks after delete, got %+v", m.brief.Tasks)
	}

	// Pin fact on Facts/Notes tab, reload with 'r'.
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'4'}})
	m = next.(Model)
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	m = runCmd(t, next.(Model), cmd)
	if !m.brief.Facts[0].Pinned {
		t.Fatal("expected fact f1 pinned")
	}
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	m = runCmd(t, next.(Model), cmd)
	if m.errMsg != "" {
		t.Fatalf("unexpected error after reload: %s", m.errMsg)
	}
}
