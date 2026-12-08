// Package project implements the opinionated Project memory layer on top of Cortex.
package project

import (
	"errors"
	"fmt"
	"time"
)

const (
	// RegistryNamespace stores the project directory (slug -> immutable Cortex namespace).
	RegistryNamespace = "_folio_registry"

	// RegistryKeyPrefix prefixes registry entries inside RegistryNamespace.
	RegistryKeyPrefix = "project."

	// Reserved keys and containers within each project's Cortex namespace.
	MetaKey         = "project.meta"
	DecisionPrefix  = "decision."
	TaskPrefix      = "task."
	FactPrefix      = "fact."
	NotePrefix      = "note."
	LogThreadID     = "_project_log"
	NotesCollection = "project-notes"

	DefaultRecentLimit   = 10
	MaxRecentLimit       = 30
	DefaultRecallLimit   = 8
	MaxRecallLimit       = 25
	MaxBriefSectionItems = 25
	DefaultBriefEntities = 10
)

// Sentinel errors returned by the project engine.
var (
	ErrNotFound        = errors.New("project or item not found")
	ErrAlreadyExists   = errors.New("project already exists")
	ErrInvalidInput    = errors.New("invalid input")
	ErrVersionConflict = errors.New("version conflict")
)

// VersionConflictError carries the current stored state when an optimistic-lock
// update fails, allowing the caller or LLM to merge and retry cleanly.
type VersionConflictError struct {
	Key            string `json:"key"`
	Expected       int64  `json:"expected_version"`
	CurrentVersion int64  `json:"current_version"`
	CurrentValue   any    `json:"current_value"`
	CurrentAgent   string `json:"current_agent,omitempty"`
}

func (e *VersionConflictError) Error() string {
	return fmt.Sprintf("version conflict on %q: expected version %d, current version is %d (last updated by %q)",
		e.Key, e.Expected, e.CurrentVersion, e.CurrentAgent)
}

func (e *VersionConflictError) Unwrap() error {
	return ErrVersionConflict
}

// UpdateKind identifies the category of a project_update operation.
type UpdateKind string

const (
	KindGoal     UpdateKind = "goal"
	KindDecision UpdateKind = "decision"
	KindTask     UpdateKind = "task"
	KindFact     UpdateKind = "fact"
	KindNote     UpdateKind = "note"
	KindHandoff  UpdateKind = "handoff"
)

// ProjectStatus represents whether a project is active or archived.
type ProjectStatus string

const (
	StatusActive   ProjectStatus = "active"
	StatusArchived ProjectStatus = "archived"
)

// DecisionStatus represents the lifecycle state of a canonical decision.
type DecisionStatus string

const (
	DecisionActive     DecisionStatus = "active"
	DecisionSuperseded DecisionStatus = "superseded"
)

// TaskStatus represents the lifecycle state of a project task.
type TaskStatus string

const (
	TaskOpen       TaskStatus = "open"
	TaskInProgress TaskStatus = "in_progress"
	TaskDone       TaskStatus = "done"
	TaskBlocked    TaskStatus = "blocked"
)

// ProjectMeta holds top-level metadata for a project.
// Slug and Name are mutable; Namespace is the immutable underlying Cortex namespace.
type ProjectMeta struct {
	Slug      string        `json:"slug"`
	Name      string        `json:"name"`
	Namespace string        `json:"namespace"`
	Goal      string        `json:"goal,omitempty"`
	Status    ProjectStatus `json:"status"`
	Tags      []string      `json:"tags,omitempty"`
	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`
	UpdatedBy string        `json:"updated_by,omitempty"`
}

// Decision represents a canonical project decision stored at decision.<key>.
type Decision struct {
	Key          string         `json:"key"`
	Statement    string         `json:"statement"`
	Rationale    string         `json:"rationale,omitempty"`
	Status       DecisionStatus `json:"status"`
	SupersededBy string         `json:"superseded_by,omitempty"`
	Pinned       bool           `json:"pinned,omitempty"`
	Version      int64          `json:"version,omitempty"`
	Agent        string         `json:"agent,omitempty"`
	UpdatedAt    time.Time      `json:"updated_at"`
}

// Task represents an active project task or blocker stored at task.<key>.
type Task struct {
	Key       string     `json:"key"`
	Title     string     `json:"title"`
	Status    TaskStatus `json:"status"`
	Notes     string     `json:"notes,omitempty"`
	Owner     string     `json:"owner,omitempty"`
	Pinned    bool       `json:"pinned,omitempty"`
	Version   int64      `json:"version,omitempty"`
	Agent     string     `json:"agent,omitempty"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// Fact represents a pinned project fact or constraint stored at fact.<key>.
type Fact struct {
	Key       string    `json:"key"`
	Content   string    `json:"content"`
	Category  string    `json:"category,omitempty"`
	Pinned    bool      `json:"pinned,omitempty"`
	Version   int64     `json:"version,omitempty"`
	Agent     string    `json:"agent,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// NoteSummary describes a stored long-form project note.
type NoteSummary struct {
	Key        string    `json:"key"`
	DocumentID string    `json:"document_id"`
	Title      string    `json:"title"`
	Source     string    `json:"source,omitempty"`
	Agent      string    `json:"agent,omitempty"`
	Version    int64     `json:"version,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// HistoryEntry captures a historical version of a canonical project item.
type HistoryEntry struct {
	Version   int64     `json:"version"`
	Operation string    `json:"operation"`
	Value     any       `json:"value,omitempty"`
	Agent     string    `json:"agent,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SimilarKeyHint warns that a newly created canonical key looks similar to an existing active key.
type SimilarKeyHint struct {
	Key     string `json:"key"`
	Summary string `json:"summary"`
	Version int64  `json:"version,omitempty"`
	Agent   string `json:"agent,omitempty"`
}

// ActivityEntry represents a single entry in the project's cross-agent log.
type ActivityEntry struct {
	Timestamp time.Time `json:"timestamp"`
	Agent     string    `json:"agent,omitempty"`
	Kind      string    `json:"kind,omitempty"`
	Key       string    `json:"key,omitempty"`
	Content   string    `json:"content"`
}

// EntitySummary is a compact entity entry included in project briefs.
type EntitySummary struct {
	Project      string `json:"project,omitempty"`
	Name         string `json:"name"`
	Type         string `json:"type"`
	Summary      string `json:"summary,omitempty"`
	MentionCount int64  `json:"mention_count"`
}

// Brief is the session-opener snapshot returned by project_brief.
type Brief struct {
	Project            ProjectMeta     `json:"project"`
	Decisions          []Decision      `json:"decisions"`
	Tasks              []Task          `json:"tasks"`
	Facts              []Fact          `json:"facts"`
	RecentActivity     []ActivityEntry `json:"recent_activity"`
	ActivitySummary    string          `json:"activity_summary,omitempty"`
	Entities           []EntitySummary `json:"entities"`
	DecisionsTruncated bool            `json:"decisions_truncated,omitempty"`
	TasksTruncated     bool            `json:"tasks_truncated,omitempty"`
	FactsTruncated     bool            `json:"facts_truncated,omitempty"`
	Markdown           string          `json:"markdown"`
}

// BriefOpts configures Engine.Brief.
type BriefOpts struct {
	RecentLimit      int
	IncludeDoneTasks bool
	IncludeEntities  bool
}

// UpdateInput describes a project_update call.
type UpdateInput struct {
	Project         string
	Kind            UpdateKind
	Content         string
	Key             string
	Rationale       string
	Status          string
	Title           string
	Owner           string
	Category        string
	Tags            []string
	Pinned          *bool
	Agent           string
	ExpectedVersion *int64
}

// UpdateResult is returned by Engine.Update.
type UpdateResult struct {
	Project             string           `json:"project"`
	Namespace           string           `json:"namespace"`
	CreatedProject      bool             `json:"created_project,omitempty"`
	Kind                UpdateKind       `json:"kind"`
	Key                 string           `json:"key,omitempty"`
	DocumentID          string           `json:"document_id,omitempty"`
	ReplacedDocumentID  string           `json:"replaced_document_id,omitempty"`
	Version             int64            `json:"version,omitempty"`
	PreviousVersion     int64            `json:"previous_version,omitempty"`
	Agent               string           `json:"agent"`
	UpdatedAt           time.Time        `json:"updated_at"`
	SimilarExistingKeys []SimilarKeyHint `json:"similar_existing_keys,omitempty"`
}

// RecallOpts configures Engine.Recall.
type RecallOpts struct {
	Limit          int
	Sources        []string // subset of: state, notes, activity, entities
	IncludeHistory bool
}

// SearchAllOpts configures Engine.SearchAll across multiple projects.
type SearchAllOpts struct {
	RecallOpts
	Status          string                            // active (default), archived, all
	AllowedProjects func(slug, namespace string) bool // optional access filter (nil allows all)
}

// CanonicalHit is an authoritative match from canonical Context state.
type CanonicalHit struct {
	Project   string         `json:"project,omitempty"`
	Kind      string         `json:"kind"` // decision, task, fact
	Key       string         `json:"key"`
	Content   string         `json:"content"`
	Status    string         `json:"status,omitempty"`
	Rationale string         `json:"rationale,omitempty"`
	Pinned    bool           `json:"pinned,omitempty"`
	Version   int64          `json:"version"`
	Agent     string         `json:"agent,omitempty"`
	UpdatedAt time.Time      `json:"updated_at"`
	Score     float64        `json:"score"`
	History   []HistoryEntry `json:"history,omitempty"`
}

// NoteHit is a supporting match from the project's Knowledge store.
type NoteHit struct {
	Project       string  `json:"project,omitempty"`
	DocumentID    string  `json:"document_id"`
	DocumentTitle string  `json:"document_title,omitempty"`
	Source        string  `json:"source,omitempty"`
	Agent         string  `json:"agent,omitempty"`
	Content       string  `json:"content"`
	Score         float64 `json:"score"`
}

// ActivityHit is a match from conversation history / _project_log.
type ActivityHit struct {
	Project   string    `json:"project,omitempty"`
	ThreadID  string    `json:"thread_id"`
	Timestamp time.Time `json:"timestamp"`
	Agent     string    `json:"agent,omitempty"`
	Kind      string    `json:"kind,omitempty"`
	Content   string    `json:"content"`
	Score     float64   `json:"score"`
}

// RecallResult separates authoritative canonical state from supporting notes and logs.
type RecallResult struct {
	Project          string          `json:"project"`
	SearchedProjects []string        `json:"searched_projects,omitempty"`
	Query            string          `json:"query"`
	CanonicalState   []CanonicalHit  `json:"canonical_state"`
	Notes            []NoteHit       `json:"notes"`
	Activity         []ActivityHit   `json:"activity"`
	Entities         []EntitySummary `json:"entities"`
}

// ForgetInput describes a project_forget call.
type ForgetInput struct {
	Project    string
	Kind       UpdateKind // decision, task, fact, note
	Key        string
	Reason     string
	HardDelete bool
	Agent      string
}

// ForgetResult is returned by Engine.Forget.
type ForgetResult struct {
	Project string     `json:"project"`
	Kind    UpdateKind `json:"kind"`
	Key     string     `json:"key"`
	Action  string     `json:"action"` // deleted | superseded
	Agent   string     `json:"agent"`
}

// DeleteResult summarizes what Engine.DeleteProject removed.
type DeleteResult struct {
	Project            string `json:"project"`
	Namespace          string `json:"namespace"`
	ContextKeysDeleted int    `json:"context_keys_deleted"`
	CollectionsDeleted int    `json:"collections_deleted"`
	ThreadsCleared     int    `json:"threads_cleared"`
	EntitiesDeleted    int    `json:"entities_deleted"`
}

// IngestInput configures bulk file/directory ingestion into a project's notes store.
type IngestInput struct {
	Project   string
	Path      string
	Patterns  []string // glob patterns against file basenames (e.g., "*.md", "*.txt")
	Recursive bool
	Agent     string
}

// IngestItem records the outcome for a single ingested file.
type IngestItem struct {
	Path       string `json:"path"`
	Key        string `json:"key,omitempty"`
	DocumentID string `json:"document_id,omitempty"`
	Status     string `json:"status"` // ingested | updated | skipped | failed
	Reason     string `json:"reason,omitempty"`
}

// IngestSummary aggregates the result of Engine.IngestFiles.
type IngestSummary struct {
	Project  string       `json:"project"`
	Ingested int          `json:"ingested"`
	Updated  int          `json:"updated"`
	Skipped  int          `json:"skipped"`
	Failed   int          `json:"failed"`
	Items    []IngestItem `json:"items"`
}

// ListOpts configures Engine.List.
type ListOpts struct {
	Status string // active (default), archived, all
}

// InitInput configures explicit project initialization.
type InitInput struct {
	Slug  string
	Name  string
	Goal  string
	Tags  []string
	Agent string
}

// RenameInput configures an O(1) project rename (slug and/or display name).
type RenameInput struct {
	OldSlug string
	NewSlug string
	NewName string
	Agent   string
}
