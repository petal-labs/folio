package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/petal-labs/cortex/v2/pkg/cortex"
	"github.com/petal-labs/cortex/v2/pkg/types"
)

// Engine orchestrates Folio's Project layer on top of Cortex's public Go SDK.
type Engine struct {
	client        *cortex.Client
	hasEmbeddings bool
	logger        *slog.Logger

	registryMu       sync.Mutex
	mu               sync.RWMutex
	notesCollections map[string]string // namespace -> collectionID
}

// EngineOpts configures a Project Engine.
type EngineOpts struct {
	HasEmbeddings bool
	Logger        *slog.Logger
}

// NewEngine creates a new Project Engine backed by a Cortex SDK client.
func NewEngine(client *cortex.Client, opts *EngineOpts) (*Engine, error) {
	if client == nil {
		return nil, fmt.Errorf("%w: cortex client is required", ErrInvalidInput)
	}
	var (
		hasEmb bool
		logger *slog.Logger
	)
	if opts != nil {
		hasEmb = opts.HasEmbeddings
		logger = opts.Logger
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Engine{
		client:           client,
		hasEmbeddings:    hasEmb,
		logger:           logger,
		notesCollections: make(map[string]string),
	}, nil
}

// Ready checks whether the underlying Cortex storage backend is reachable.
func (e *Engine) Ready(ctx context.Context) error {
	_, err := e.client.Context().List(ctx, RegistryNamespace, &cortex.ContextListOpts{Limit: 1})
	return err
}

// Init explicitly registers a new project. Returns ErrAlreadyExists if the slug is taken.
func (e *Engine) Init(ctx context.Context, in InitInput) (*ProjectMeta, error) {
	slug, err := NormalizeSlug(in.Slug)
	if err != nil {
		return nil, err
	}

	e.registryMu.Lock()
	existing, err := e.getRegistryEntry(ctx, slug)
	if err != nil && !errors.Is(err, ErrNotFound) {
		e.registryMu.Unlock()
		return nil, err
	}
	if existing != nil {
		e.registryMu.Unlock()
		return nil, fmt.Errorf("%w: project %q already exists", ErrAlreadyExists, slug)
	}

	agent := normalizeAgent(in.Agent)
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = slug
	}

	now := time.Now().UTC()
	meta := ProjectMeta{
		Slug:      slug,
		Name:      name,
		Namespace: slug,
		Goal:      strings.TrimSpace(in.Goal),
		Status:    StatusActive,
		Tags:      cleanTags(in.Tags),
		CreatedAt: now,
		UpdatedAt: now,
		UpdatedBy: agent,
	}

	if err := e.saveProjectMeta(ctx, meta, agent); err != nil {
		e.registryMu.Unlock()
		return nil, err
	}
	e.registryMu.Unlock()

	logMsg := fmt.Sprintf("Project initialized (%s)", meta.Name)
	if meta.Goal != "" {
		logMsg = fmt.Sprintf("Project initialized (%s): %s", meta.Name, truncateInline(meta.Goal, 160))
	}
	e.bestEffortLog(ctx, meta.Namespace, agent, string(KindGoal), "init", logMsg)

	return &meta, nil
}

// Resolve looks up a registered project by slug.
func (e *Engine) Resolve(ctx context.Context, slug string) (*ProjectMeta, error) {
	normSlug, err := NormalizeSlug(slug)
	if err != nil {
		return nil, err
	}
	return e.getRegistryEntry(ctx, normSlug)
}

// List returns registered projects filtered by status ("active", "archived", or "all"),
// sorted by UpdatedAt descending.
func (e *Engine) List(ctx context.Context, opts *ListOpts) ([]ProjectMeta, error) {
	statusFilter := "active"
	if opts != nil && strings.TrimSpace(opts.Status) != "" {
		statusFilter = strings.ToLower(strings.TrimSpace(opts.Status))
	}
	switch statusFilter {
	case "active", "archived", "all":
	default:
		return nil, fmt.Errorf("%w: status must be active, archived, or all (got %q)", ErrInvalidInput, statusFilter)
	}

	keys, err := e.listAllKeys(ctx, RegistryNamespace, RegistryKeyPrefix)
	if err != nil {
		return nil, err
	}

	projects := make([]ProjectMeta, 0, len(keys))
	for _, k := range keys {
		res, err := e.client.Context().Get(ctx, RegistryNamespace, k, nil)
		if err != nil || !res.Exists {
			continue
		}
		meta, err := decodeContextValue[ProjectMeta](res.Value)
		if err != nil {
			continue
		}
		if meta.Status == "" {
			meta.Status = StatusActive
		}
		if statusFilter != "all" && string(meta.Status) != statusFilter {
			continue
		}
		projects = append(projects, meta)
	}

	sort.Slice(projects, func(i, j int) bool {
		if !projects[i].UpdatedAt.Equal(projects[j].UpdatedAt) {
			return projects[i].UpdatedAt.After(projects[j].UpdatedAt)
		}
		return projects[i].Slug < projects[j].Slug
	})

	return projects, nil
}

// Rename updates a project's slug and/or display name in O(1) without moving
// any data in the underlying Cortex namespace.
func (e *Engine) Rename(ctx context.Context, in RenameInput) (*ProjectMeta, error) {
	oldSlug, err := NormalizeSlug(in.OldSlug)
	if err != nil {
		return nil, err
	}

	newSlug := oldSlug
	if strings.TrimSpace(in.NewSlug) != "" {
		newSlug, err = NormalizeSlug(in.NewSlug)
		if err != nil {
			return nil, err
		}
	}

	e.registryMu.Lock()
	meta, err := e.getRegistryEntry(ctx, oldSlug)
	if err != nil {
		e.registryMu.Unlock()
		return nil, err
	}

	if newSlug != oldSlug {
		if collision, err := e.getRegistryEntry(ctx, newSlug); err == nil && collision != nil {
			e.registryMu.Unlock()
			return nil, fmt.Errorf("%w: target slug %q is already in use", ErrAlreadyExists, newSlug)
		} else if err != nil && !errors.Is(err, ErrNotFound) {
			e.registryMu.Unlock()
			return nil, err
		}
	}

	prevMeta := *meta
	newName := meta.Name
	if strings.TrimSpace(in.NewName) != "" {
		newName = strings.TrimSpace(in.NewName)
	} else if newSlug != oldSlug && meta.Name == oldSlug {
		newName = newSlug
	}

	agent := normalizeAgent(in.Agent)
	meta.Slug = newSlug
	meta.Name = newName
	meta.UpdatedAt = time.Now().UTC()
	meta.UpdatedBy = agent

	if err := e.saveProjectMeta(ctx, *meta, agent); err != nil {
		e.registryMu.Unlock()
		return nil, err
	}

	if newSlug != oldSlug {
		if err := e.client.Context().Delete(ctx, RegistryNamespace, RegistryKeyPrefix+oldSlug, nil); err != nil && !errors.Is(err, cortex.ErrNotFound) {
			// Best-effort rollback so we don't leave duplicate registry pointers.
			if rbErr := e.client.Context().Delete(ctx, RegistryNamespace, RegistryKeyPrefix+newSlug, nil); rbErr != nil {
				e.logger.Warn("failed to roll back new registry key after rename delete error", "slug", newSlug, "err", rbErr)
			}
			_ = e.saveProjectMeta(ctx, prevMeta, agent)
			e.registryMu.Unlock()
			return nil, fmt.Errorf("remove old registry key: %w", err)
		}
	}
	e.registryMu.Unlock()

	e.bestEffortLog(ctx, meta.Namespace, agent, "rename", newSlug,
		fmt.Sprintf("Project renamed: slug %q -> %q, name %q", oldSlug, newSlug, newName))

	return meta, nil
}

// SetStatus transitions a project between active and archived status.
func (e *Engine) SetStatus(ctx context.Context, slug string, status ProjectStatus, agent string) (*ProjectMeta, error) {
	normSlug, err := NormalizeSlug(slug)
	if err != nil {
		return nil, err
	}
	st := ProjectStatus(strings.ToLower(strings.TrimSpace(string(status))))
	switch st {
	case StatusActive, StatusArchived:
	default:
		return nil, fmt.Errorf("%w: invalid project status %q (supported: active, archived)", ErrInvalidInput, status)
	}
	agent = normalizeAgent(agent)

	e.registryMu.Lock()
	meta, err := e.getRegistryEntry(ctx, normSlug)
	if err != nil {
		e.registryMu.Unlock()
		return nil, err
	}
	meta.Status = st
	meta.UpdatedAt = time.Now().UTC()
	meta.UpdatedBy = agent
	if err := e.saveProjectMeta(ctx, *meta, agent); err != nil {
		e.registryMu.Unlock()
		return nil, err
	}
	e.registryMu.Unlock()

	action := "unarchived"
	if st == StatusArchived {
		action = "archived"
	}
	e.bestEffortLog(ctx, meta.Namespace, agent, "lifecycle", normSlug, fmt.Sprintf("Project %s", action))
	return meta, nil
}

// DeleteProject permanently removes a project's registry entry and all underlying
// Cortex context keys, knowledge collections, conversation threads, and entities.
func (e *Engine) DeleteProject(ctx context.Context, slug string) (*DeleteResult, error) {
	normSlug, err := NormalizeSlug(slug)
	if err != nil {
		return nil, err
	}

	e.registryMu.Lock()
	meta, err := e.getRegistryEntry(ctx, normSlug)
	if err != nil {
		e.registryMu.Unlock()
		return nil, err
	}
	if err := e.client.Context().Delete(ctx, RegistryNamespace, RegistryKeyPrefix+normSlug, nil); err != nil && !errors.Is(err, cortex.ErrNotFound) {
		e.registryMu.Unlock()
		return nil, fmt.Errorf("remove project registry entry: %w", err)
	}
	e.registryMu.Unlock()

	ns := meta.Namespace
	e.mu.Lock()
	delete(e.notesCollections, ns)
	e.mu.Unlock()

	res := &DeleteResult{
		Project:   meta.Slug,
		Namespace: ns,
	}

	// 1. Delete all context keys in the project's namespace.
	if keys, err := e.listAllKeys(ctx, ns, ""); err == nil {
		for _, k := range keys {
			if delErr := e.client.Context().Delete(ctx, ns, k, nil); delErr == nil {
				res.ContextKeysDeleted++
			} else if !errors.Is(delErr, cortex.ErrNotFound) {
				e.logger.Warn("failed to delete project context key", "project", meta.Slug, "key", k, "err", delErr)
			}
		}
	}

	// 2. Delete all knowledge collections (and their documents/chunks).
	cursor := ""
	for range 100 {
		cols, next, err := e.client.Knowledge().ListCollections(ctx, ns, cursor, 100)
		if err != nil {
			e.logger.Warn("failed to list collections during project delete", "project", meta.Slug, "err", err)
			break
		}
		for _, c := range cols {
			if delErr := e.client.Knowledge().DeleteCollection(ctx, ns, c.ID); delErr == nil {
				res.CollectionsDeleted++
			} else if !errors.Is(delErr, cortex.ErrNotFound) {
				e.logger.Warn("failed to delete knowledge collection", "project", meta.Slug, "collection_id", c.ID, "err", delErr)
			}
		}
		if next == "" {
			break
		}
		cursor = next
	}

	// 3. Clear all conversation threads in the namespace.
	cursor = ""
	for range 100 {
		threads, next, err := e.client.Conversation().ListThreads(ctx, ns, cursor, 100)
		if err != nil {
			e.logger.Warn("failed to list threads during project delete", "project", meta.Slug, "err", err)
			break
		}
		for _, th := range threads {
			if delErr := e.client.Conversation().Clear(ctx, ns, th.ID); delErr == nil {
				res.ThreadsCleared++
			} else if !errors.Is(delErr, cortex.ErrNotFound) {
				e.logger.Warn("failed to clear conversation thread", "project", meta.Slug, "thread_id", th.ID, "err", delErr)
			}
		}
		if next == "" {
			break
		}
		cursor = next
	}

	// 4. Delete all entities in the namespace.
	cursor = ""
	for range 100 {
		listed, err := e.client.Entity().List(ctx, ns, &cortex.EntityListOpts{
			Cursor: cursor,
			Limit:  100,
		})
		if err != nil || listed == nil {
			if err != nil {
				e.logger.Warn("failed to list entities during project delete", "project", meta.Slug, "err", err)
			}
			break
		}
		for _, ent := range listed.Entities {
			if delErr := e.client.Entity().Delete(ctx, ns, ent.ID); delErr == nil {
				res.EntitiesDeleted++
			} else if !errors.Is(delErr, cortex.ErrNotFound) {
				e.logger.Warn("failed to delete entity", "project", meta.Slug, "entity_id", ent.ID, "err", delErr)
			}
		}
		if listed.NextCursor == "" {
			break
		}
		cursor = listed.NextCursor
	}

	return res, nil
}

// Update routes a project update (goal, decision, task, fact, note, handoff)
// to the right Cortex primitive, auto-creating the project if it does not yet exist.
func (e *Engine) Update(ctx context.Context, in UpdateInput) (*UpdateResult, error) {
	slug, err := NormalizeSlug(in.Project)
	if err != nil {
		return nil, err
	}
	content := strings.TrimSpace(in.Content)
	if content == "" {
		return nil, fmt.Errorf("%w: content cannot be empty", ErrInvalidInput)
	}

	kind := UpdateKind(strings.ToLower(strings.TrimSpace(string(in.Kind))))
	switch kind {
	case KindGoal, KindDecision, KindTask, KindFact, KindNote, KindHandoff:
	default:
		return nil, fmt.Errorf("%w: unsupported kind %q (supported: goal, decision, task, fact, note, handoff)", ErrInvalidInput, in.Kind)
	}

	agent := normalizeAgent(in.Agent)
	now := time.Now().UTC()

	// Validate goal status up front before auto-creating a project.
	var goalStatus ProjectStatus
	if kind == KindGoal && strings.TrimSpace(in.Status) != "" {
		st := ProjectStatus(strings.ToLower(strings.TrimSpace(in.Status)))
		switch st {
		case StatusActive, StatusArchived:
			goalStatus = st
		default:
			return nil, fmt.Errorf("%w: invalid project status %q (supported: active, archived)", ErrInvalidInput, in.Status)
		}
	}

	// Resolve or auto-create project safely under registryMu.
	meta, createdProject, err := e.resolveOrCreateProject(ctx, slug, kind, content, goalStatus, in, agent, now)
	if err != nil {
		return nil, err
	}

	ns := meta.Namespace
	res := &UpdateResult{
		Project:        meta.Slug,
		Namespace:      ns,
		CreatedProject: createdProject,
		Kind:           kind,
		Agent:          agent,
		UpdatedAt:      now,
	}

	switch kind {
	case KindGoal:
		if createdProject {
			res.Key = MetaKey
			res.Version = 1
			res.PreviousVersion = 0
		} else {
			if t := strings.TrimSpace(in.Title); t != "" {
				meta.Name = t
			}
			meta.Goal = content
			if goalStatus != "" {
				meta.Status = goalStatus
			}
			if len(in.Tags) > 0 {
				meta.Tags = cleanTags(in.Tags)
			}
			meta.UpdatedAt = now
			meta.UpdatedBy = agent

			setRes, err := e.setContextWithConflict(ctx, ns, MetaKey, *meta, agent, in.ExpectedVersion)
			if err != nil {
				return nil, err
			}
			if err := e.saveRegistryEntry(ctx, *meta, agent); err != nil {
				return nil, err
			}
			res.Key = MetaKey
			res.Version = setRes.Version
			res.PreviousVersion = setRes.PreviousVersion
		}
		e.bestEffortLog(ctx, ns, agent, string(KindGoal), meta.Slug,
			fmt.Sprintf("Goal updated: %s", truncateInline(content, 180)))

	case KindDecision:
		key, err := resolveItemKey(in.Key, content)
		if err != nil {
			return nil, err
		}
		status := DecisionActive
		if st := strings.ToLower(strings.TrimSpace(in.Status)); st != "" {
			switch DecisionStatus(st) {
			case DecisionActive, DecisionSuperseded:
				status = DecisionStatus(st)
			default:
				return nil, fmt.Errorf("%w: invalid decision status %q (supported: active, superseded)", ErrInvalidInput, in.Status)
			}
		}
		fullKey := DecisionPrefix + key
		pinned := e.resolvePinned(ctx, ns, fullKey, in.Pinned)
		dec := Decision{
			Key:       key,
			Statement: content,
			Rationale: strings.TrimSpace(in.Rationale),
			Status:    status,
			Pinned:    pinned,
			Agent:     agent,
			UpdatedAt: now,
		}
		setRes, err := e.setContextWithConflict(ctx, ns, fullKey, dec, agent, in.ExpectedVersion)
		if err != nil {
			return nil, err
		}
		res.Key = key
		res.Version = setRes.Version
		res.PreviousVersion = setRes.PreviousVersion
		if setRes.PreviousVersion == 0 {
			res.SimilarExistingKeys = e.findSimilarKeys(ctx, ns, KindDecision, key, content)
		}
		e.bestEffortTouch(ctx, meta, agent, now)
		e.bestEffortLog(ctx, ns, agent, string(KindDecision), key,
			fmt.Sprintf("Decision [%s] (%s): %s", key, status, truncateInline(content, 180)))

	case KindTask:
		key, err := resolveItemKey(in.Key, content)
		if err != nil {
			return nil, err
		}
		status := TaskOpen
		if st := strings.ToLower(strings.TrimSpace(in.Status)); st != "" {
			switch TaskStatus(st) {
			case TaskOpen, TaskInProgress, TaskDone, TaskBlocked:
				status = TaskStatus(st)
			default:
				return nil, fmt.Errorf("%w: invalid task status %q (supported: open, in_progress, done, blocked)", ErrInvalidInput, in.Status)
			}
		}
		title := strings.TrimSpace(in.Title)
		notes := ""
		if title == "" {
			title = content
		} else {
			notes = content
		}
		fullKey := TaskPrefix + key
		pinned := e.resolvePinned(ctx, ns, fullKey, in.Pinned)
		task := Task{
			Key:       key,
			Title:     title,
			Status:    status,
			Notes:     notes,
			Owner:     strings.TrimSpace(in.Owner),
			Pinned:    pinned,
			Agent:     agent,
			UpdatedAt: now,
		}
		setRes, err := e.setContextWithConflict(ctx, ns, fullKey, task, agent, in.ExpectedVersion)
		if err != nil {
			return nil, err
		}
		res.Key = key
		res.Version = setRes.Version
		res.PreviousVersion = setRes.PreviousVersion
		if setRes.PreviousVersion == 0 {
			res.SimilarExistingKeys = e.findSimilarKeys(ctx, ns, KindTask, key, title)
		}
		e.bestEffortTouch(ctx, meta, agent, now)
		e.bestEffortLog(ctx, ns, agent, string(KindTask), key,
			fmt.Sprintf("Task [%s] (%s): %s", key, status, truncateInline(title, 180)))

	case KindFact:
		key, err := resolveItemKey(in.Key, content)
		if err != nil {
			return nil, err
		}
		fullKey := FactPrefix + key
		pinned := e.resolvePinned(ctx, ns, fullKey, in.Pinned)
		fact := Fact{
			Key:       key,
			Content:   content,
			Category:  strings.TrimSpace(in.Category),
			Pinned:    pinned,
			Agent:     agent,
			UpdatedAt: now,
		}
		setRes, err := e.setContextWithConflict(ctx, ns, fullKey, fact, agent, in.ExpectedVersion)
		if err != nil {
			return nil, err
		}
		res.Key = key
		res.Version = setRes.Version
		res.PreviousVersion = setRes.PreviousVersion
		if setRes.PreviousVersion == 0 {
			res.SimilarExistingKeys = e.findSimilarKeys(ctx, ns, KindFact, key, content)
		}
		e.bestEffortTouch(ctx, meta, agent, now)
		e.bestEffortLog(ctx, ns, agent, string(KindFact), key,
			fmt.Sprintf("Fact [%s]: %s", key, truncateInline(content, 180)))

	case KindNote:
		colID, err := e.ensureNotesCollection(ctx, ns)
		if err != nil {
			return nil, err
		}
		title := strings.TrimSpace(in.Title)
		if title == "" {
			if strings.TrimSpace(in.Key) != "" {
				title = strings.TrimSpace(in.Key)
			} else {
				title = firstLineTitle(content, 80)
			}
		}
		key, err := resolveItemKey(in.Key, title)
		if err != nil {
			return nil, err
		}

		// Check whether a note with this canonical key already exists so we can replace it cleanly.
		fullKey := NotePrefix + key
		var prevDocID string
		if prevRes, prevErr := e.client.Context().Get(ctx, ns, fullKey, nil); prevErr == nil && prevRes.Exists {
			if prevIdx, decErr := decodeContextValue[noteIndexEntry](prevRes.Value); decErr == nil {
				prevDocID = prevIdx.DocumentID
			}
		}

		metaMap := map[string]string{
			"agent": agent,
			"kind":  string(KindNote),
			"key":   key,
		}
		ingestRes, err := e.client.Knowledge().Ingest(ctx, ns, colID, content, &cortex.IngestOpts{
			Title:       title,
			Source:      "agent:" + agent,
			ContentType: "text/markdown",
			Metadata:    metaMap,
		})
		if err != nil {
			return nil, fmt.Errorf("ingest note: %w", err)
		}

		// Store canonical note index entry at note.<key> with optional optimistic concurrency.
		setRes, err := e.setContextWithConflict(ctx, ns, fullKey, noteIndexEntry{
			DocumentID: ingestRes.DocumentID,
			Key:        key,
			Title:      title,
			Source:     "agent:" + agent,
			Agent:      agent,
			UpdatedAt:  now,
		}, agent, in.ExpectedVersion)
		if err != nil {
			if delErr := e.client.Knowledge().DeleteDocument(ctx, ns, ingestRes.DocumentID); delErr != nil {
				e.logger.Warn("failed to clean up orphaned note document after index write error",
					"project", meta.Slug, "document_id", ingestRes.DocumentID, "err", delErr)
			}
			return nil, err
		}

		// Delete the replaced document so stale chunks do not accumulate.
		if prevDocID != "" && prevDocID != ingestRes.DocumentID {
			if delErr := e.client.Knowledge().DeleteDocument(ctx, ns, prevDocID); delErr != nil && !errors.Is(delErr, cortex.ErrNotFound) {
				e.logger.Warn("failed to delete replaced note document",
					"project", meta.Slug, "key", key, "document_id", prevDocID, "err", delErr)
			} else {
				res.ReplacedDocumentID = prevDocID
			}
		}

		res.Key = key
		res.DocumentID = ingestRes.DocumentID
		res.Version = setRes.Version
		res.PreviousVersion = setRes.PreviousVersion
		e.bestEffortTouch(ctx, meta, agent, now)
		if res.ReplacedDocumentID != "" {
			e.bestEffortLog(ctx, ns, agent, string(KindNote), key,
				fmt.Sprintf("Note [%s] updated: %q (doc:%s)", key, title, ingestRes.DocumentID))
		} else {
			e.bestEffortLog(ctx, ns, agent, string(KindNote), key,
				fmt.Sprintf("Note [%s] saved: %q (doc:%s)", key, title, ingestRes.DocumentID))
		}

	case KindHandoff:
		key := strings.TrimSpace(in.Key)
		if err := e.appendLog(ctx, ns, agent, string(KindHandoff), key, content); err != nil {
			return nil, err
		}
		res.Key = key
		e.bestEffortTouch(ctx, meta, agent, now)
	}

	return res, nil
}

func (e *Engine) resolveOrCreateProject(
	ctx context.Context,
	slug string,
	kind UpdateKind,
	content string,
	goalStatus ProjectStatus,
	in UpdateInput,
	agent string,
	now time.Time,
) (*ProjectMeta, bool, error) {
	meta, err := e.getRegistryEntry(ctx, slug)
	if err == nil {
		return meta, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, false, err
	}

	e.registryMu.Lock()
	defer e.registryMu.Unlock()

	// Double-check after acquiring lock so concurrent auto-creates only create once.
	if meta, err := e.getRegistryEntry(ctx, slug); err == nil {
		return meta, false, nil
	} else if !errors.Is(err, ErrNotFound) {
		return nil, false, err
	}

	displayName := strings.TrimSpace(in.Title)
	if displayName == "" || kind != KindGoal {
		displayName = slug
	}
	initialStatus := StatusActive
	if goalStatus != "" {
		initialStatus = goalStatus
	}
	meta = &ProjectMeta{
		Slug:      slug,
		Name:      displayName,
		Namespace: slug,
		Status:    initialStatus,
		Tags:      cleanTags(in.Tags),
		CreatedAt: now,
		UpdatedAt: now,
		UpdatedBy: agent,
	}
	if kind == KindGoal {
		meta.Goal = content
	}
	if err := e.saveProjectMeta(ctx, *meta, agent); err != nil {
		return nil, false, err
	}
	return meta, true, nil
}

// Forget removes a stale task, fact, or note, or marks a decision as superseded (unless HardDelete is true).
func (e *Engine) Forget(ctx context.Context, in ForgetInput) (*ForgetResult, error) {
	meta, err := e.Resolve(ctx, in.Project)
	if err != nil {
		return nil, err
	}

	kind := UpdateKind(strings.ToLower(strings.TrimSpace(string(in.Kind))))
	key, err := NormalizeKey(in.Key)
	if err != nil {
		return nil, err
	}
	agent := normalizeAgent(in.Agent)
	ns := meta.Namespace
	now := time.Now().UTC()

	if kind == KindNote {
		indexKey, docID, err := e.findNoteEntry(ctx, ns, key)
		if err != nil {
			return nil, err
		}
		if docID != "" {
			if delErr := e.client.Knowledge().DeleteDocument(ctx, ns, docID); delErr != nil && !errors.Is(delErr, cortex.ErrNotFound) {
				return nil, fmt.Errorf("delete note document: %w", delErr)
			}
		}
		if err := e.client.Context().Delete(ctx, ns, indexKey, nil); err != nil && !errors.Is(err, cortex.ErrNotFound) {
			return nil, err
		}
		e.bestEffortTouch(ctx, meta, agent, now)
		logMsg := fmt.Sprintf("Note [%s] deleted", key)
		if r := strings.TrimSpace(in.Reason); r != "" {
			logMsg += ": " + truncateInline(r, 160)
		}
		e.bestEffortLog(ctx, ns, agent, "forget", key, logMsg)
		return &ForgetResult{
			Project: meta.Slug,
			Kind:    KindNote,
			Key:     key,
			Action:  "deleted",
			Agent:   agent,
		}, nil
	}

	var fullKey string
	switch kind {
	case KindDecision:
		fullKey = DecisionPrefix + key
	case KindTask:
		fullKey = TaskPrefix + key
	case KindFact:
		fullKey = FactPrefix + key
	default:
		return nil, fmt.Errorf("%w: project_forget supports decision, task, fact, or note (got %q)", ErrInvalidInput, in.Kind)
	}

	existing, err := e.client.Context().Get(ctx, ns, fullKey, nil)
	if err != nil {
		return nil, err
	}
	if !existing.Exists {
		return nil, fmt.Errorf("%w: %s %q does not exist in project %q", ErrNotFound, kind, key, meta.Slug)
	}

	action := "deleted"
	if kind == KindDecision && !in.HardDelete {
		dec, err := decodeContextValue[Decision](existing.Value)
		if err != nil {
			return nil, err
		}
		dec.Status = DecisionSuperseded
		dec.Agent = agent
		dec.UpdatedAt = now
		if r := strings.TrimSpace(in.Reason); r != "" {
			if dec.Rationale != "" {
				dec.Rationale += " | Superseded: " + r
			} else {
				dec.Rationale = "Superseded: " + r
			}
		}
		if _, err := e.client.Context().Set(ctx, ns, fullKey, dec, &cortex.ContextSetOpts{UpdatedBy: agent}); err != nil {
			return nil, err
		}
		action = "superseded"
	} else {
		if err := e.client.Context().Delete(ctx, ns, fullKey, nil); err != nil {
			return nil, err
		}
	}

	e.bestEffortTouch(ctx, meta, agent, now)
	logMsg := fmt.Sprintf("%s [%s] %s", capitalizeFirst(string(kind)), key, action)
	if r := strings.TrimSpace(in.Reason); r != "" {
		logMsg += ": " + truncateInline(r, 160)
	}
	e.bestEffortLog(ctx, ns, agent, "forget", key, logMsg)

	return &ForgetResult{
		Project: meta.Slug,
		Kind:    kind,
		Key:     key,
		Action:  action,
		Agent:   agent,
	}, nil
}

// ListNotes returns all indexed notes in a project sorted by UpdatedAt descending.
func (e *Engine) ListNotes(ctx context.Context, slug string) ([]NoteSummary, error) {
	meta, err := e.Resolve(ctx, slug)
	if err != nil {
		return nil, err
	}
	keys, err := e.listAllKeys(ctx, meta.Namespace, NotePrefix)
	if err != nil {
		return nil, err
	}
	notes := make([]NoteSummary, 0, len(keys))
	for _, k := range keys {
		res, err := e.client.Context().Get(ctx, meta.Namespace, k, nil)
		if err != nil || !res.Exists {
			continue
		}
		idx, err := decodeContextValue[noteIndexEntry](res.Value)
		if err != nil {
			continue
		}
		keyName := idx.Key
		if keyName == "" {
			keyName = strings.TrimPrefix(k, NotePrefix)
		}
		updatedAt := idx.UpdatedAt
		if updatedAt.IsZero() {
			updatedAt = res.UpdatedAt
		}
		notes = append(notes, NoteSummary{
			Key:        keyName,
			DocumentID: idx.DocumentID,
			Title:      idx.Title,
			Source:     idx.Source,
			Agent:      idx.Agent,
			Version:    res.Version,
			UpdatedAt:  updatedAt,
		})
	}
	sort.Slice(notes, func(i, j int) bool {
		if !notes[i].UpdatedAt.Equal(notes[j].UpdatedAt) {
			return notes[i].UpdatedAt.After(notes[j].UpdatedAt)
		}
		return notes[i].Key < notes[j].Key
	})
	return notes, nil
}

// GetNoteBody retrieves the metadata and full body of a stored note by canonical key.
func (e *Engine) GetNoteBody(ctx context.Context, slug, key string) (*NoteSummary, string, error) {
	meta, err := e.Resolve(ctx, slug)
	if err != nil {
		return nil, "", err
	}
	normKey, err := NormalizeKey(key)
	if err != nil {
		return nil, "", err
	}
	indexKey, docID, err := e.findNoteEntry(ctx, meta.Namespace, normKey)
	if err != nil {
		return nil, "", err
	}
	res, err := e.client.Context().Get(ctx, meta.Namespace, indexKey, nil)
	if err != nil {
		return nil, "", err
	}
	if !res.Exists {
		return nil, "", fmt.Errorf("%w: note %q", ErrNotFound, normKey)
	}
	idx, err := decodeContextValue[noteIndexEntry](res.Value)
	if err != nil {
		return nil, "", err
	}
	doc, err := e.client.Knowledge().GetDocument(ctx, meta.Namespace, docID)
	if err != nil {
		return nil, "", fmt.Errorf("fetch note document %q: %w", docID, err)
	}
	summary := &NoteSummary{
		Key:        normKey,
		DocumentID: docID,
		Title:      idx.Title,
		Source:     idx.Source,
		Agent:      idx.Agent,
		Version:    res.Version,
		UpdatedAt:  idx.UpdatedAt,
	}
	if summary.Title == "" && doc != nil {
		summary.Title = doc.Title
	}
	body := ""
	if doc != nil {
		body = doc.Content
	}
	return summary, body, nil
}

// History returns the version history of a canonical project item (goal, decision, task, fact, or note).
func (e *Engine) History(ctx context.Context, slug string, kind UpdateKind, key string, limit int) ([]HistoryEntry, error) {
	meta, err := e.Resolve(ctx, slug)
	if err != nil {
		return nil, err
	}
	fullKey, err := canonicalContextKey(kind, key)
	if err != nil {
		return nil, err
	}
	return e.readContextHistory(ctx, meta.Namespace, fullKey, limit)
}

func (e *Engine) readContextHistory(ctx context.Context, ns, fullKey string, limit int) ([]HistoryEntry, error) {
	if limit <= 0 {
		limit = 20
	}
	res, err := e.client.Context().History(ctx, ns, fullKey, &cortex.ContextHistoryOpts{
		Limit: limit,
	})
	if err != nil {
		if errors.Is(err, cortex.ErrNotFound) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, fullKey)
		}
		return nil, err
	}
	entries := make([]HistoryEntry, 0, len(res.History))
	for _, h := range res.History {
		if h == nil {
			continue
		}
		agent := strings.TrimSpace(h.UpdatedBy)
		if agent == "" {
			agent = extractAgentFromValue(h.Value)
		}
		entries = append(entries, HistoryEntry{
			Version:   h.Version,
			Operation: h.Operation,
			Value:     h.Value,
			Agent:     agent,
			UpdatedAt: h.UpdatedAt,
		})
	}
	return entries, nil
}

func canonicalContextKey(kind UpdateKind, rawKey string) (string, error) {
	k := UpdateKind(strings.ToLower(strings.TrimSpace(string(kind))))
	if k == KindGoal {
		return MetaKey, nil
	}
	normKey, err := NormalizeKey(rawKey)
	if err != nil {
		return "", err
	}
	switch k {
	case KindDecision:
		return DecisionPrefix + normKey, nil
	case KindTask:
		return TaskPrefix + normKey, nil
	case KindFact:
		return FactPrefix + normKey, nil
	case KindNote:
		return NotePrefix + normKey, nil
	default:
		return "", fmt.Errorf("%w: history supports goal, decision, task, fact, or note (got %q)", ErrInvalidInput, kind)
	}
}

func (e *Engine) findNoteEntry(ctx context.Context, ns, key string) (indexKey string, docID string, err error) {
	directKey := NotePrefix + key
	if res, getErr := e.client.Context().Get(ctx, ns, directKey, nil); getErr == nil && res.Exists {
		idx, decErr := decodeContextValue[noteIndexEntry](res.Value)
		if decErr == nil {
			return directKey, idx.DocumentID, nil
		}
	}
	// Fallback for legacy notes indexed under note.<docID>.
	keys, err := e.listAllKeys(ctx, ns, NotePrefix)
	if err != nil {
		return "", "", err
	}
	for _, k := range keys {
		res, getErr := e.client.Context().Get(ctx, ns, k, nil)
		if getErr != nil || !res.Exists {
			continue
		}
		idx, decErr := decodeContextValue[noteIndexEntry](res.Value)
		if decErr != nil {
			continue
		}
		if idx.Key == key || idx.DocumentID == key {
			return k, idx.DocumentID, nil
		}
	}
	return "", "", fmt.Errorf("%w: note %q does not exist", ErrNotFound, key)
}

func (e *Engine) resolvePinned(ctx context.Context, ns, fullKey string, explicit *bool) bool {
	if explicit != nil {
		return *explicit
	}
	res, err := e.client.Context().Get(ctx, ns, fullKey, nil)
	if err != nil || !res.Exists {
		return false
	}
	if m, ok := res.Value.(map[string]any); ok {
		if p, ok := m["pinned"].(bool); ok {
			return p
		}
	}
	return false
}

// Log returns the most recent cross-agent activity entries for a project.
func (e *Engine) Log(ctx context.Context, slug string, limit int) ([]ActivityEntry, string, error) {
	meta, err := e.Resolve(ctx, slug)
	if err != nil {
		return nil, "", err
	}
	if limit <= 0 {
		limit = DefaultRecentLimit
	}
	return e.readActivityLog(ctx, meta.Namespace, limit)
}

func (e *Engine) getRegistryEntry(ctx context.Context, slug string) (*ProjectMeta, error) {
	res, err := e.client.Context().Get(ctx, RegistryNamespace, RegistryKeyPrefix+slug, nil)
	if err != nil {
		return nil, err
	}
	if !res.Exists {
		return nil, fmt.Errorf("%w: project %q", ErrNotFound, slug)
	}
	meta, err := decodeContextValue[ProjectMeta](res.Value)
	if err != nil {
		return nil, fmt.Errorf("decode project registry entry %q: %w", slug, err)
	}
	if meta.Namespace == "" {
		meta.Namespace = meta.Slug
	}
	if meta.Status == "" {
		meta.Status = StatusActive
	}
	return &meta, nil
}

func (e *Engine) saveProjectMeta(ctx context.Context, meta ProjectMeta, agent string) error {
	if _, err := e.client.Context().Set(ctx, meta.Namespace, MetaKey, meta, &cortex.ContextSetOpts{UpdatedBy: agent}); err != nil {
		return fmt.Errorf("save project meta: %w", err)
	}
	return e.saveRegistryEntry(ctx, meta, agent)
}

func (e *Engine) saveRegistryEntry(ctx context.Context, meta ProjectMeta, agent string) error {
	if _, err := e.client.Context().Set(ctx, RegistryNamespace, RegistryKeyPrefix+meta.Slug, meta, &cortex.ContextSetOpts{UpdatedBy: agent}); err != nil {
		return fmt.Errorf("save project registry: %w", err)
	}
	return nil
}

func (e *Engine) touchProject(ctx context.Context, meta *ProjectMeta, agent string, now time.Time) error {
	meta.UpdatedAt = now
	meta.UpdatedBy = agent
	return e.saveProjectMeta(ctx, *meta, agent)
}

func (e *Engine) bestEffortTouch(ctx context.Context, meta *ProjectMeta, agent string, now time.Time) {
	if err := e.touchProject(ctx, meta, agent, now); err != nil {
		e.logger.Warn("failed to update project last-modified metadata",
			"project", meta.Slug, "agent", agent, "err", err)
	}
}

func (e *Engine) bestEffortLog(ctx context.Context, ns, agent, kind, key, content string) {
	if err := e.appendLog(ctx, ns, agent, kind, key, content); err != nil {
		e.logger.Warn("failed to append project activity log entry",
			"namespace", ns, "kind", kind, "key", key, "agent", agent, "err", err)
	}
}

func (e *Engine) setContextWithConflict(ctx context.Context, ns, key string, val any, agent string, expectedVersion *int64) (*cortex.ContextSetResult, error) {
	res, err := e.client.Context().Set(ctx, ns, key, val, &cortex.ContextSetOpts{
		ExpectedVersion: expectedVersion,
		UpdatedBy:       agent,
	})
	if err != nil {
		if errors.Is(err, cortex.ErrVersionConflict) && expectedVersion != nil {
			curr, getErr := e.client.Context().Get(ctx, ns, key, nil)
			if getErr == nil && curr.Exists {
				return nil, &VersionConflictError{
					Key:            key,
					Expected:       *expectedVersion,
					CurrentVersion: curr.Version,
					CurrentValue:   curr.Value,
					CurrentAgent:   extractAgentFromValue(curr.Value),
				}
			}
			return nil, fmt.Errorf("%w: %v", ErrVersionConflict, err)
		}
		return nil, err
	}
	return res, nil
}

func logThreadID(ns string) string {
	return LogThreadID + ":" + ns
}

func (e *Engine) appendLog(ctx context.Context, ns, agent, kind, key, content string) error {
	meta := map[string]string{
		"agent": agent,
		"kind":  kind,
	}
	if key != "" {
		meta["key"] = key
	}
	_, err := e.client.Conversation().Append(ctx, ns, logThreadID(ns), "assistant", content, &cortex.AppendOpts{
		Metadata:      meta,
		SkipEmbedding: !e.hasEmbeddings,
	})
	return err
}

func (e *Engine) readActivityLog(ctx context.Context, ns string, limit int) ([]ActivityEntry, string, error) {
	hist, err := e.client.Conversation().History(ctx, ns, logThreadID(ns), &cortex.HistoryOpts{
		LastN:             limit,
		IncludeSummary:    true,
		SkipAutoSummarize: true,
	})
	if err != nil {
		if errors.Is(err, cortex.ErrNotFound) {
			// Fall back to legacy shared thread ID for projects created before namespaced log IDs.
			hist, err = e.client.Conversation().History(ctx, ns, LogThreadID, &cortex.HistoryOpts{
				LastN:             limit,
				IncludeSummary:    true,
				SkipAutoSummarize: true,
			})
			if err != nil {
				if errors.Is(err, cortex.ErrNotFound) {
					return []ActivityEntry{}, "", nil
				}
				return nil, "", err
			}
		} else {
			return nil, "", err
		}
	}

	entries := make([]ActivityEntry, 0, len(hist.Messages))
	for _, m := range hist.Messages {
		entries = append(entries, ActivityEntry{
			Timestamp: m.CreatedAt,
			Agent:     m.Metadata["agent"],
			Kind:      m.Metadata["kind"],
			Key:       m.Metadata["key"],
			Content:   m.Content,
		})
	}
	return entries, hist.Summary, nil
}

func (e *Engine) ensureNotesCollection(ctx context.Context, ns string) (string, error) {
	e.mu.RLock()
	if id, ok := e.notesCollections[ns]; ok && id != "" {
		e.mu.RUnlock()
		return id, nil
	}
	e.mu.RUnlock()

	cursor := ""
	for range 20 {
		cols, next, err := e.client.Knowledge().ListCollections(ctx, ns, cursor, 50)
		if err != nil {
			return "", err
		}
		for _, c := range cols {
			if c.Name == NotesCollection {
				e.mu.Lock()
				e.notesCollections[ns] = c.ID
				e.mu.Unlock()
				return c.ID, nil
			}
		}
		if next == "" {
			break
		}
		cursor = next
	}

	col, err := e.client.Knowledge().CreateCollection(ctx, ns, cortex.CreateCollectionOpts{
		Name:        NotesCollection,
		Description: "Project notes, research, and specs",
	})
	if err != nil {
		return "", err
	}

	e.mu.Lock()
	e.notesCollections[ns] = col.ID
	e.mu.Unlock()
	return col.ID, nil
}

func (e *Engine) listAllKeys(ctx context.Context, ns, prefix string) ([]string, error) {
	p := prefix
	var all []string
	cursor := ""
	for range 20 {
		res, err := e.client.Context().List(ctx, ns, &cortex.ContextListOpts{
			Prefix: &p,
			Cursor: cursor,
			Limit:  100,
		})
		if err != nil {
			return nil, err
		}
		all = append(all, res.Keys...)
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	return all, nil
}

func (e *Engine) listDecisions(ctx context.Context, ns string) ([]Decision, error) {
	keys, err := e.listAllKeys(ctx, ns, DecisionPrefix)
	if err != nil {
		return nil, err
	}
	out := make([]Decision, 0, len(keys))
	for _, k := range keys {
		res, err := e.client.Context().Get(ctx, ns, k, nil)
		if err != nil || !res.Exists {
			continue
		}
		dec, err := decodeContextValue[Decision](res.Value)
		if err != nil {
			continue
		}
		if dec.Key == "" {
			dec.Key = strings.TrimPrefix(k, DecisionPrefix)
		}
		if dec.Status == "" {
			dec.Status = DecisionActive
		}
		dec.Version = res.Version
		if dec.UpdatedAt.IsZero() {
			dec.UpdatedAt = res.UpdatedAt
		}
		out = append(out, dec)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].Key < out[j].Key
	})
	return out, nil
}

func (e *Engine) listTasks(ctx context.Context, ns string) ([]Task, error) {
	keys, err := e.listAllKeys(ctx, ns, TaskPrefix)
	if err != nil {
		return nil, err
	}
	out := make([]Task, 0, len(keys))
	for _, k := range keys {
		res, err := e.client.Context().Get(ctx, ns, k, nil)
		if err != nil || !res.Exists {
			continue
		}
		t, err := decodeContextValue[Task](res.Value)
		if err != nil {
			continue
		}
		if t.Key == "" {
			t.Key = strings.TrimPrefix(k, TaskPrefix)
		}
		if t.Status == "" {
			t.Status = TaskOpen
		}
		t.Version = res.Version
		if t.UpdatedAt.IsZero() {
			t.UpdatedAt = res.UpdatedAt
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].Key < out[j].Key
	})
	return out, nil
}

func (e *Engine) listFacts(ctx context.Context, ns string) ([]Fact, error) {
	keys, err := e.listAllKeys(ctx, ns, FactPrefix)
	if err != nil {
		return nil, err
	}
	out := make([]Fact, 0, len(keys))
	for _, k := range keys {
		res, err := e.client.Context().Get(ctx, ns, k, nil)
		if err != nil || !res.Exists {
			continue
		}
		f, err := decodeContextValue[Fact](res.Value)
		if err != nil {
			continue
		}
		if f.Key == "" {
			f.Key = strings.TrimPrefix(k, FactPrefix)
		}
		f.Version = res.Version
		if f.UpdatedAt.IsZero() {
			f.UpdatedAt = res.UpdatedAt
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].Key < out[j].Key
	})
	return out, nil
}

func (e *Engine) topEntities(ctx context.Context, ns string, limit int) []EntitySummary {
	res, err := e.client.Entity().List(ctx, ns, &cortex.EntityListOpts{
		SortBy: types.EntitySortByMentionCount,
		Limit:  limit,
	})
	if err != nil || res == nil {
		return []EntitySummary{}
	}
	out := make([]EntitySummary, 0, len(res.Entities))
	for _, ent := range res.Entities {
		out = append(out, EntitySummary{
			Name:         ent.Name,
			Type:         string(ent.Type),
			Summary:      ent.Summary,
			MentionCount: ent.MentionCount,
		})
	}
	return out
}

func decodeContextValue[T any](raw any) (T, error) {
	var zero T
	if raw == nil {
		return zero, fmt.Errorf("nil value")
	}
	if typed, ok := raw.(T); ok {
		return typed, nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return zero, err
	}
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		return zero, err
	}
	return out, nil
}

func resolveItemKey(explicit, content string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		return NormalizeKey(explicit)
	}
	return DeriveKey(content)
}

func normalizeAgent(agent string) string {
	a := strings.TrimSpace(agent)
	if a == "" {
		return "unknown"
	}
	return a
}

func extractAgentFromValue(raw any) string {
	m, ok := raw.(map[string]any)
	if !ok {
		return ""
	}
	for _, field := range []string{"agent", "updated_by"} {
		if v, ok := m[field].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

func cleanTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(tags))
	out := make([]string, 0, len(tags))
	for _, raw := range tags {
		t := strings.ToLower(strings.TrimSpace(raw))
		if t == "" {
			continue
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

func truncateInline(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= max {
		return s
	}
	return strings.TrimSpace(s[:max-3]) + "..."
}

func firstLineTitle(content string, max int) string {
	line := strings.TrimSpace(strings.SplitN(content, "\n", 2)[0])
	line = strings.TrimLeft(line, "# ")
	if line == "" {
		return "Untitled Note"
	}
	return truncateInline(line, max)
}

func capitalizeFirst(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
