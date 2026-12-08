// Package tui provides a lightweight terminal UI inspector for curating Folio project memory.
package tui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/petal-labs/folio/internal/project"
)

type tabID int

const (
	tabProjects tabID = iota
	tabDecisions
	tabTasks
	tabKnowledge
	tabActivity
)

var tabNames = []string{"1:Projects", "2:Decisions", "3:Tasks", "4:Facts/Notes", "5:Activity"}

type knowledgeRow struct {
	isNote bool
	fact   project.Fact
	note   project.NoteSummary
}

type loadedDataMsg struct {
	projects []project.ProjectMeta
	selected string
	brief    *project.Brief
	notes    []project.NoteSummary
	noteBody string
	noteKey  string
	activity []project.ActivityEntry
	summary  string
	err      error
}

type noteBodyMsg struct {
	key  string
	body string
	err  error
}

type actionDoneMsg struct {
	status string
	err    error
}

var (
	headerStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("63")).Padding(0, 1)
	activeTab   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("230")).Background(lipgloss.Color("63")).Padding(0, 1)
	inactiveTab = lipgloss.NewStyle().Foreground(lipgloss.Color("245")).Padding(0, 1)
	selectedRow = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("229")).Background(lipgloss.Color("57"))
	dimStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("243"))
	pinnedBadge = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("214"))
	errorStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("196"))
	statusStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	boxStyle    = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("240")).Padding(0, 1)
)

// Model is the Bubble Tea state machine for the Folio memory inspector TUI.
type Model struct {
	ctx    context.Context
	engine *project.Engine

	width  int
	height int

	tab      tabID
	projects []project.ProjectMeta
	selected string
	brief    *project.Brief
	notes    []project.NoteSummary
	activity []project.ActivityEntry
	summary  string

	notePreviewKey  string
	notePreviewBody string

	cursor    int
	statusMsg string
	errMsg    string
}

// New creates a new Folio TUI Model bound to engine and an optional initial project slug.
func New(ctx context.Context, engine *project.Engine, initialSlug string) Model {
	if ctx == nil {
		ctx = context.Background()
	}
	startTab := tabProjects
	if strings.TrimSpace(initialSlug) != "" {
		startTab = tabDecisions
	}
	return Model{
		ctx:      ctx,
		engine:   engine,
		tab:      startTab,
		selected: strings.TrimSpace(initialSlug),
		width:    100,
		height:   30,
	}
}

// Run starts the interactive Folio TUI on the current terminal.
func Run(ctx context.Context, engine *project.Engine, initialSlug string) error {
	if engine == nil {
		return fmt.Errorf("project engine is required")
	}
	m := New(ctx, engine, initialSlug)
	prog := tea.NewProgram(m, tea.WithAltScreen())
	_, err := prog.Run()
	return err
}

// Init loads the initial project list and selected project snapshot.
func (m Model) Init() tea.Cmd {
	return m.loadAllCmd(m.selected)
}

func (m Model) loadAllCmd(targetSlug string) tea.Cmd {
	return func() tea.Msg {
		projects, err := m.engine.List(m.ctx, &project.ListOpts{Status: "all"})
		if err != nil {
			return loadedDataMsg{err: err}
		}

		sel := strings.TrimSpace(targetSlug)
		if sel != "" {
			found := false
			for _, p := range projects {
				if strings.EqualFold(p.Slug, sel) {
					sel = p.Slug
					found = true
					break
				}
			}
			if !found {
				sel = ""
			}
		}
		if sel == "" && len(projects) > 0 {
			sel = projects[0].Slug
		}

		msg := loadedDataMsg{
			projects: projects,
			selected: sel,
		}
		if sel == "" {
			return msg
		}

		brief, err := m.engine.Brief(m.ctx, sel, &project.BriefOpts{
			RecentLimit:      project.MaxRecentLimit,
			IncludeDoneTasks: true,
			IncludeEntities:  true,
		})
		if err != nil {
			msg.err = err
			return msg
		}
		msg.brief = brief

		notes, err := m.engine.ListNotes(m.ctx, sel)
		if err == nil {
			msg.notes = notes
			if len(notes) > 0 {
				if _, body, bodyErr := m.engine.GetNoteBody(m.ctx, sel, notes[0].Key); bodyErr == nil {
					msg.noteKey = notes[0].Key
					msg.noteBody = body
				}
			}
		}

		entries, summary, err := m.engine.Log(m.ctx, sel, 30)
		if err == nil {
			msg.activity = entries
			msg.summary = summary
		}
		return msg
	}
}

func (m Model) loadNoteBodyCmd(slug, key string) tea.Cmd {
	return func() tea.Msg {
		_, body, err := m.engine.GetNoteBody(m.ctx, slug, key)
		return noteBodyMsg{key: key, body: body, err: err}
	}
}

// Update handles terminal resize, keyboard navigation, and curation mutations.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case loadedDataMsg:
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			return m, nil
		}
		m.errMsg = ""
		m.projects = msg.projects
		m.selected = msg.selected
		m.brief = msg.brief
		m.notes = msg.notes
		m.activity = msg.activity
		m.summary = msg.summary
		if msg.noteKey != "" {
			m.notePreviewKey = msg.noteKey
			m.notePreviewBody = msg.noteBody
		}
		m.clampCursor()
		return m, nil

	case noteBodyMsg:
		if msg.err == nil {
			m.notePreviewKey = msg.key
			m.notePreviewBody = msg.body
		}
		return m, nil

	case actionDoneMsg:
		if msg.err != nil {
			m.errMsg = msg.err.Error()
			m.statusMsg = ""
			return m, nil
		}
		m.errMsg = ""
		m.statusMsg = msg.status
		return m, m.loadAllCmd(m.selected)

	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "q":
			return m, tea.Quit
		case "1":
			m.tab = tabProjects
			m.cursor = 0
			return m, nil
		case "2":
			m.tab = tabDecisions
			m.cursor = 0
			return m, nil
		case "3":
			m.tab = tabTasks
			m.cursor = 0
			return m, nil
		case "4":
			m.tab = tabKnowledge
			m.cursor = 0
			return m, m.maybePreviewSelectedNote()
		case "5":
			m.tab = tabActivity
			m.cursor = 0
			return m, nil
		case "tab":
			m.tab = tabID((int(m.tab) + 1) % len(tabNames))
			m.cursor = 0
			return m, m.maybePreviewSelectedNote()
		case "shift+tab":
			m.tab = tabID((int(m.tab) + len(tabNames) - 1) % len(tabNames))
			m.cursor = 0
			return m, m.maybePreviewSelectedNote()
		case "r":
			m.statusMsg = "Reloaded"
			return m, m.loadAllCmd(m.selected)
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			}
			return m, m.maybePreviewSelectedNote()
		case "down", "j":
			if m.cursor+1 < m.currentItemCount() {
				m.cursor++
			}
			return m, m.maybePreviewSelectedNote()
		case "enter":
			if m.tab == tabProjects && m.cursor < len(m.projects) {
				m.selected = m.projects[m.cursor].Slug
				m.tab = tabDecisions
				m.cursor = 0
				m.statusMsg = fmt.Sprintf("Selected project %q", m.selected)
				return m, m.loadAllCmd(m.selected)
			}
			return m, m.maybePreviewSelectedNote()
		case "a":
			return m, m.toggleArchiveProject()
		case "p":
			return m, m.togglePinSelected()
		case " ", "t":
			return m, m.cycleTaskStatus()
		case "d", "x":
			return m, m.forgetSelected()
		}
	}

	return m, nil
}

func (m Model) maybePreviewSelectedNote() tea.Cmd {
	if m.tab != tabKnowledge || m.selected == "" {
		return nil
	}
	rows := m.knowledgeRows()
	if m.cursor < 0 || m.cursor >= len(rows) {
		return nil
	}
	row := rows[m.cursor]
	if !row.isNote || row.note.Key == m.notePreviewKey {
		return nil
	}
	return m.loadNoteBodyCmd(m.selected, row.note.Key)
}

func (m Model) toggleArchiveProject() tea.Cmd {
	if m.tab != tabProjects || m.cursor < 0 || m.cursor >= len(m.projects) {
		return nil
	}
	p := m.projects[m.cursor]
	next := project.StatusArchived
	if p.Status == project.StatusArchived {
		next = project.StatusActive
	}
	return func() tea.Msg {
		_, err := m.engine.SetStatus(m.ctx, p.Slug, next, "tui")
		if err != nil {
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{status: fmt.Sprintf("Set %q status to %s", p.Slug, next)}
	}
}

func (m Model) togglePinSelected() tea.Cmd {
	if m.brief == nil || m.selected == "" {
		return nil
	}
	switch m.tab {
	case tabDecisions:
		if m.cursor < 0 || m.cursor >= len(m.brief.Decisions) {
			return nil
		}
		d := m.brief.Decisions[m.cursor]
		nextPin := !d.Pinned
		return func() tea.Msg {
			_, err := m.engine.Update(m.ctx, project.UpdateInput{
				Project:   m.selected,
				Kind:      project.KindDecision,
				Key:       d.Key,
				Content:   d.Statement,
				Rationale: d.Rationale,
				Status:    string(d.Status),
				Pinned:    &nextPin,
				Agent:     "tui",
			})
			if err != nil {
				return actionDoneMsg{err: err}
			}
			return actionDoneMsg{status: fmt.Sprintf("Decision %q pinned=%v", d.Key, nextPin)}
		}
	case tabTasks:
		if m.cursor < 0 || m.cursor >= len(m.brief.Tasks) {
			return nil
		}
		t := m.brief.Tasks[m.cursor]
		nextPin := !t.Pinned
		content := t.Notes
		title := t.Title
		if content == "" {
			content = t.Title
			title = ""
		}
		return func() tea.Msg {
			_, err := m.engine.Update(m.ctx, project.UpdateInput{
				Project: m.selected,
				Kind:    project.KindTask,
				Key:     t.Key,
				Title:   title,
				Content: content,
				Status:  string(t.Status),
				Owner:   t.Owner,
				Pinned:  &nextPin,
				Agent:   "tui",
			})
			if err != nil {
				return actionDoneMsg{err: err}
			}
			return actionDoneMsg{status: fmt.Sprintf("Task %q pinned=%v", t.Key, nextPin)}
		}
	case tabKnowledge:
		rows := m.knowledgeRows()
		if m.cursor < 0 || m.cursor >= len(rows) || rows[m.cursor].isNote {
			return nil
		}
		f := rows[m.cursor].fact
		nextPin := !f.Pinned
		return func() tea.Msg {
			_, err := m.engine.Update(m.ctx, project.UpdateInput{
				Project:  m.selected,
				Kind:     project.KindFact,
				Key:      f.Key,
				Content:  f.Content,
				Category: f.Category,
				Pinned:   &nextPin,
				Agent:    "tui",
			})
			if err != nil {
				return actionDoneMsg{err: err}
			}
			return actionDoneMsg{status: fmt.Sprintf("Fact %q pinned=%v", f.Key, nextPin)}
		}
	}
	return nil
}

func (m Model) cycleTaskStatus() tea.Cmd {
	if m.tab != tabTasks || m.brief == nil || m.selected == "" {
		return nil
	}
	if m.cursor < 0 || m.cursor >= len(m.brief.Tasks) {
		return nil
	}
	t := m.brief.Tasks[m.cursor]
	var next project.TaskStatus
	switch t.Status {
	case project.TaskOpen:
		next = project.TaskInProgress
	case project.TaskInProgress:
		next = project.TaskDone
	default:
		next = project.TaskOpen
	}
	content := t.Notes
	title := t.Title
	if content == "" {
		content = t.Title
		title = ""
	}
	pinned := t.Pinned
	return func() tea.Msg {
		_, err := m.engine.Update(m.ctx, project.UpdateInput{
			Project: m.selected,
			Kind:    project.KindTask,
			Key:     t.Key,
			Title:   title,
			Content: content,
			Status:  string(next),
			Owner:   t.Owner,
			Pinned:  &pinned,
			Agent:   "tui",
		})
		if err != nil {
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{status: fmt.Sprintf("Task %q -> %s", t.Key, next)}
	}
}

func (m Model) forgetSelected() tea.Cmd {
	if m.brief == nil || m.selected == "" {
		return nil
	}
	switch m.tab {
	case tabDecisions:
		if m.cursor < 0 || m.cursor >= len(m.brief.Decisions) {
			return nil
		}
		key := m.brief.Decisions[m.cursor].Key
		return func() tea.Msg {
			res, err := m.engine.Forget(m.ctx, project.ForgetInput{
				Project: m.selected,
				Kind:    project.KindDecision,
				Key:     key,
				Reason:  "Superseded via folio tui",
				Agent:   "tui",
			})
			if err != nil {
				return actionDoneMsg{err: err}
			}
			return actionDoneMsg{status: fmt.Sprintf("%s decision %q", res.Action, key)}
		}
	case tabTasks:
		if m.cursor < 0 || m.cursor >= len(m.brief.Tasks) {
			return nil
		}
		key := m.brief.Tasks[m.cursor].Key
		return func() tea.Msg {
			res, err := m.engine.Forget(m.ctx, project.ForgetInput{
				Project: m.selected,
				Kind:    project.KindTask,
				Key:     key,
				Reason:  "Deleted via folio tui",
				Agent:   "tui",
			})
			if err != nil {
				return actionDoneMsg{err: err}
			}
			return actionDoneMsg{status: fmt.Sprintf("%s task %q", res.Action, key)}
		}
	case tabKnowledge:
		rows := m.knowledgeRows()
		if m.cursor < 0 || m.cursor >= len(rows) {
			return nil
		}
		row := rows[m.cursor]
		kind := project.KindFact
		key := row.fact.Key
		if row.isNote {
			kind = project.KindNote
			key = row.note.Key
		}
		return func() tea.Msg {
			res, err := m.engine.Forget(m.ctx, project.ForgetInput{
				Project: m.selected,
				Kind:    kind,
				Key:     key,
				Reason:  "Deleted via folio tui",
				Agent:   "tui",
			})
			if err != nil {
				return actionDoneMsg{err: err}
			}
			return actionDoneMsg{status: fmt.Sprintf("%s %s %q", res.Action, kind, key)}
		}
	}
	return nil
}

func (m Model) knowledgeRows() []knowledgeRow {
	var rows []knowledgeRow
	if m.brief != nil {
		for _, f := range m.brief.Facts {
			rows = append(rows, knowledgeRow{fact: f})
		}
	}
	for _, n := range m.notes {
		rows = append(rows, knowledgeRow{isNote: true, note: n})
	}
	return rows
}

func (m Model) currentItemCount() int {
	switch m.tab {
	case tabProjects:
		return len(m.projects)
	case tabDecisions:
		if m.brief == nil {
			return 0
		}
		return len(m.brief.Decisions)
	case tabTasks:
		if m.brief == nil {
			return 0
		}
		return len(m.brief.Tasks)
	case tabKnowledge:
		return len(m.knowledgeRows())
	case tabActivity:
		return len(m.activity)
	default:
		return 0
	}
}

func (m *Model) clampCursor() {
	n := m.currentItemCount()
	if n == 0 {
		m.cursor = 0
		return
	}
	if m.cursor >= n {
		m.cursor = n - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}

// View renders the Folio inspector TUI.
func (m Model) View() string {
	var b strings.Builder

	title := "Folio Memory Inspector"
	if m.selected != "" {
		title += " — " + m.selected
	}
	b.WriteString(headerStyle.Render(title))
	b.WriteString("\n")

	tabs := make([]string, len(tabNames))
	for i, name := range tabNames {
		if tabID(i) == m.tab {
			tabs[i] = activeTab.Render(name)
		} else {
			tabs[i] = inactiveTab.Render(name)
		}
	}
	b.WriteString(strings.Join(tabs, " "))
	b.WriteString("\n\n")

	switch m.tab {
	case tabProjects:
		b.WriteString(m.renderProjects())
	case tabDecisions:
		b.WriteString(m.renderDecisions())
	case tabTasks:
		b.WriteString(m.renderTasks())
	case tabKnowledge:
		b.WriteString(m.renderKnowledge())
	case tabActivity:
		b.WriteString(m.renderActivity())
	}

	b.WriteString("\n")
	if m.errMsg != "" {
		b.WriteString(errorStyle.Render("Error: " + m.errMsg))
		b.WriteString("\n")
	} else if m.statusMsg != "" {
		b.WriteString(statusStyle.Render(m.statusMsg))
		b.WriteString("\n")
	}
	b.WriteString(dimStyle.Render(m.footerHints()))
	return b.String()
}

func (m Model) renderProjects() string {
	if len(m.projects) == 0 {
		return dimStyle.Render("No projects registered yet. Run `folio init <slug>` or use MCP `project_update`.") + "\n"
	}
	var b strings.Builder
	for i, p := range m.projects {
		marker := " "
		if p.Slug == m.selected {
			marker = "*"
		}
		line := fmt.Sprintf("%s %-18s  %-8s  %s  (%s)",
			marker, p.Slug, p.Status, truncateLine(p.Goal, 48), p.UpdatedBy)
		if i == m.cursor {
			b.WriteString(selectedRow.Render(line))
		} else {
			b.WriteString(line)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func (m Model) renderDecisions() string {
	if m.brief == nil {
		return dimStyle.Render("Select a project from the Projects tab.") + "\n"
	}
	var b strings.Builder
	if m.brief.Project.Goal != "" {
		b.WriteString(boxStyle.Render("Goal: " + m.brief.Project.Goal))
		b.WriteString("\n\n")
	}
	if len(m.brief.Decisions) == 0 {
		b.WriteString(dimStyle.Render("No active decisions recorded.") + "\n")
		return b.String()
	}
	for i, d := range m.brief.Decisions {
		pin := ""
		if d.Pinned {
			pin = pinnedBadge.Render("[pinned] ")
		}
		line := fmt.Sprintf("%s%s (v%d, %s): %s", pin, d.Key, d.Version, d.Agent, truncateLine(d.Statement, 65))
		if i == m.cursor {
			b.WriteString(selectedRow.Render(line))
		} else {
			b.WriteString(line)
		}
		b.WriteString("\n")
		if i == m.cursor && d.Rationale != "" {
			b.WriteString(dimStyle.Render("    rationale: " + d.Rationale))
			b.WriteString("\n")
		}
	}
	return b.String()
}

func (m Model) renderTasks() string {
	if m.brief == nil {
		return dimStyle.Render("Select a project from the Projects tab.") + "\n"
	}
	if len(m.brief.Tasks) == 0 {
		return dimStyle.Render("No tasks recorded.") + "\n"
	}
	var b strings.Builder
	for i, t := range m.brief.Tasks {
		pin := ""
		if t.Pinned {
			pin = pinnedBadge.Render("[pinned] ")
		}
		owner := ""
		if t.Owner != "" {
			owner = " @" + t.Owner
		}
		line := fmt.Sprintf("%s[%-11s] %s%s: %s", pin, t.Status, t.Key, owner, truncateLine(t.Title, 58))
		if i == m.cursor {
			b.WriteString(selectedRow.Render(line))
		} else {
			b.WriteString(line)
		}
		b.WriteString("\n")
		if i == m.cursor && t.Notes != "" {
			b.WriteString(dimStyle.Render("    notes: " + truncateLine(t.Notes, 80)))
			b.WriteString("\n")
		}
	}
	return b.String()
}

func (m Model) renderKnowledge() string {
	if m.brief == nil {
		return dimStyle.Render("Select a project from the Projects tab.") + "\n"
	}
	rows := m.knowledgeRows()
	if len(rows) == 0 {
		return dimStyle.Render("No facts or notes stored.") + "\n"
	}
	var b strings.Builder
	for i, r := range rows {
		var line string
		if !r.isNote {
			pin := ""
			if r.fact.Pinned {
				pin = pinnedBadge.Render("[pinned] ")
			}
			line = fmt.Sprintf("[fact] %s%s: %s", pin, r.fact.Key, truncateLine(r.fact.Content, 64))
		} else {
			line = fmt.Sprintf("[note] %s (v%d, %s): %s", r.note.Key, r.note.Version, r.note.Agent, truncateLine(r.note.Title, 52))
		}
		if i == m.cursor {
			b.WriteString(selectedRow.Render(line))
		} else {
			b.WriteString(line)
		}
		b.WriteString("\n")
	}

	if m.cursor >= 0 && m.cursor < len(rows) && rows[m.cursor].isNote {
		preview := m.notePreviewBody
		if rows[m.cursor].note.Key != m.notePreviewKey {
			preview = "Loading note preview..."
		}
		b.WriteString("\n")
		b.WriteString(boxStyle.Render(fmt.Sprintf("Note Preview (%s)\n%s", rows[m.cursor].note.Title, truncateBlock(preview, 8, 90))))
		b.WriteString("\n")
	}
	return b.String()
}

func (m Model) renderActivity() string {
	if m.brief == nil {
		return dimStyle.Render("Select a project from the Projects tab.") + "\n"
	}
	var b strings.Builder
	if m.summary != "" {
		b.WriteString(boxStyle.Render("Earlier Summary: " + m.summary))
		b.WriteString("\n\n")
	}
	if len(m.activity) == 0 {
		b.WriteString(dimStyle.Render("No activity logged yet.") + "\n")
		return b.String()
	}
	for i, a := range m.activity {
		line := fmt.Sprintf("%s  [%-11s]  %s",
			a.Timestamp.UTC().Format("2006-01-02 15:04Z"), a.Agent, truncateLine(a.Content, 68))
		if i == m.cursor {
			b.WriteString(selectedRow.Render(line))
		} else {
			b.WriteString(line)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func (m Model) footerHints() string {
	common := "↑/↓:move  1-5/tab:views  r:reload  q:quit"
	switch m.tab {
	case tabProjects:
		return "enter:open  a:archive/unarchive  " + common
	case tabDecisions:
		return "p:pin/unpin  x:supersede  " + common
	case tabTasks:
		return "space/t:cycle-status  p:pin/unpin  x:delete  " + common
	case tabKnowledge:
		return "p:pin-fact  x:delete  " + common
	default:
		return common
	}
}

func truncateLine(s string, maxLen int) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	if len(s) <= maxLen || maxLen < 4 {
		return s
	}
	return s[:maxLen-3] + "..."
}

func truncateBlock(s string, maxLines, maxWidth int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > maxLines {
		lines = append(lines[:maxLines], "...")
	}
	for i, l := range lines {
		if len(l) > maxWidth {
			lines[i] = l[:maxWidth-3] + "..."
		}
	}
	return strings.Join(lines, "\n")
}
