package project

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/petal-labs/cortex/v2/pkg/cortex"
)

// Recall executes a parallel federated search across canonical state, knowledge notes,
// conversation activity, and entities inside the project's namespace.
func (e *Engine) Recall(ctx context.Context, slug, query string, opts *RecallOpts) (*RecallResult, error) {
	meta, err := e.Resolve(ctx, slug)
	if err != nil {
		return nil, err
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("%w: query cannot be empty", ErrInvalidInput)
	}

	limit := DefaultRecallLimit
	want := map[string]bool{
		"state":    true,
		"notes":    true,
		"activity": true,
		"entities": true,
	}
	includeHistory := false
	if opts != nil {
		if opts.Limit > 0 {
			limit = min(opts.Limit, MaxRecallLimit)
		}
		includeHistory = opts.IncludeHistory
		if len(opts.Sources) > 0 {
			want = make(map[string]bool, len(opts.Sources))
			for _, src := range opts.Sources {
				s := strings.ToLower(strings.TrimSpace(src))
				switch s {
				case "state", "notes", "activity", "entities":
					want[s] = true
				default:
					return nil, fmt.Errorf("%w: unknown recall source %q (supported: state, notes, activity, entities)", ErrInvalidInput, src)
				}
			}
		}
	}

	ns := meta.Namespace
	res := &RecallResult{
		Project:        meta.Slug,
		Query:          query,
		CanonicalState: []CanonicalHit{},
		Notes:          []NoteHit{},
		Activity:       []ActivityHit{},
		Entities:       []EntitySummary{},
	}

	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)

	if want["state"] {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hits := e.recallCanonicalState(ctx, ns, query, limit, includeHistory)
			mu.Lock()
			res.CanonicalState = hits
			mu.Unlock()
		}()
	}

	if want["notes"] {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hits := e.recallNotes(ctx, ns, query, limit)
			mu.Lock()
			res.Notes = hits
			mu.Unlock()
		}()
	}

	if want["activity"] {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hits := e.recallActivity(ctx, ns, query, limit)
			mu.Lock()
			res.Activity = hits
			mu.Unlock()
		}()
	}

	if want["entities"] {
		wg.Add(1)
		go func() {
			defer wg.Done()
			hits := e.recallEntities(ctx, ns, query, limit)
			mu.Lock()
			res.Entities = hits
			mu.Unlock()
		}()
	}

	wg.Wait()
	return res, nil
}

// SearchAll fans out Recall across accessible projects, tagging every hit with its
// originating project slug and returning merged, score-ranked results.
func (e *Engine) SearchAll(ctx context.Context, query string, opts *SearchAllOpts) (*RecallResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("%w: query cannot be empty", ErrInvalidInput)
	}

	status := "active"
	limit := DefaultRecallLimit
	var recallOpts RecallOpts
	var allowFn func(slug, namespace string) bool

	if opts != nil {
		if strings.TrimSpace(opts.Status) != "" {
			status = opts.Status
		}
		recallOpts = opts.RecallOpts
		if recallOpts.Limit > 0 {
			limit = min(recallOpts.Limit, MaxRecallLimit)
		}
		allowFn = opts.AllowedProjects
	}
	recallOpts.Limit = limit

	// Validate sources eagerly even if there are 0 projects.
	for _, src := range recallOpts.Sources {
		switch strings.ToLower(strings.TrimSpace(src)) {
		case "state", "notes", "activity", "entities":
		default:
			return nil, fmt.Errorf("%w: unknown recall source %q (supported: state, notes, activity, entities)", ErrInvalidInput, src)
		}
	}

	projects, err := e.List(ctx, &ListOpts{Status: status})
	if err != nil {
		return nil, err
	}

	accessible := make([]ProjectMeta, 0, len(projects))
	for _, p := range projects {
		if allowFn != nil && !allowFn(p.Slug, p.Namespace) {
			continue
		}
		accessible = append(accessible, p)
	}

	out := &RecallResult{
		Project:          "*",
		SearchedProjects: make([]string, 0, len(accessible)),
		Query:            query,
		CanonicalState:   []CanonicalHit{},
		Notes:            []NoteHit{},
		Activity:         []ActivityHit{},
		Entities:         []EntitySummary{},
	}
	if len(accessible) == 0 {
		return out, nil
	}

	for _, p := range accessible {
		out.SearchedProjects = append(out.SearchedProjects, p.Slug)
	}

	var (
		wg  sync.WaitGroup
		mu  sync.Mutex
		sem = make(chan struct{}, 8)
	)

	for _, p := range accessible {
		proj := p
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			r, recErr := e.Recall(ctx, proj.Slug, query, &recallOpts)
			if recErr != nil || r == nil {
				return
			}

			mu.Lock()
			for _, h := range r.CanonicalState {
				h.Project = proj.Slug
				out.CanonicalState = append(out.CanonicalState, h)
			}
			for _, h := range r.Notes {
				h.Project = proj.Slug
				out.Notes = append(out.Notes, h)
			}
			for _, h := range r.Activity {
				h.Project = proj.Slug
				out.Activity = append(out.Activity, h)
			}
			for _, ent := range r.Entities {
				ent.Project = proj.Slug
				out.Entities = append(out.Entities, ent)
			}
			mu.Unlock()
		}()
	}

	wg.Wait()

	sort.Slice(out.CanonicalState, func(i, j int) bool {
		if out.CanonicalState[i].Score != out.CanonicalState[j].Score {
			return out.CanonicalState[i].Score > out.CanonicalState[j].Score
		}
		return out.CanonicalState[i].UpdatedAt.After(out.CanonicalState[j].UpdatedAt)
	})
	if len(out.CanonicalState) > limit {
		out.CanonicalState = out.CanonicalState[:limit]
	}

	sort.Slice(out.Notes, func(i, j int) bool {
		return out.Notes[i].Score > out.Notes[j].Score
	})
	if len(out.Notes) > limit {
		out.Notes = out.Notes[:limit]
	}

	sort.Slice(out.Activity, func(i, j int) bool {
		if out.Activity[i].Score != out.Activity[j].Score {
			return out.Activity[i].Score > out.Activity[j].Score
		}
		return out.Activity[i].Timestamp.After(out.Activity[j].Timestamp)
	})
	if len(out.Activity) > limit {
		out.Activity = out.Activity[:limit]
	}

	sort.Slice(out.Entities, func(i, j int) bool {
		if out.Entities[i].MentionCount != out.Entities[j].MentionCount {
			return out.Entities[i].MentionCount > out.Entities[j].MentionCount
		}
		return out.Entities[i].Name < out.Entities[j].Name
	})
	if len(out.Entities) > limit {
		out.Entities = out.Entities[:limit]
	}

	return out, nil
}

func (e *Engine) recallCanonicalState(ctx context.Context, ns, query string, limit int, includeHistory bool) []CanonicalHit {
	tokens := queryTokens(query)
	lowerQ := strings.ToLower(query)

	var hits []CanonicalHit

	if decisions, err := e.listDecisions(ctx, ns); err == nil {
		for _, d := range decisions {
			text := strings.ToLower(d.Key + " " + d.Statement + " " + d.Rationale)
			if score := lexicalScore(lowerQ, tokens, text); score > 0 {
				// Boost active decisions slightly over superseded ones.
				if d.Status == DecisionActive {
					score += 0.1
				}
				hits = append(hits, CanonicalHit{
					Kind:      string(KindDecision),
					Key:       d.Key,
					Content:   d.Statement,
					Status:    string(d.Status),
					Rationale: d.Rationale,
					Pinned:    d.Pinned,
					Version:   d.Version,
					Agent:     d.Agent,
					UpdatedAt: d.UpdatedAt,
					Score:     score,
				})
			}
		}
	}

	if tasks, err := e.listTasks(ctx, ns); err == nil {
		for _, t := range tasks {
			text := strings.ToLower(t.Key + " " + t.Title + " " + t.Notes + " " + t.Owner)
			if score := lexicalScore(lowerQ, tokens, text); score > 0 {
				content := t.Title
				if t.Notes != "" {
					content += " — " + t.Notes
				}
				hits = append(hits, CanonicalHit{
					Kind:      string(KindTask),
					Key:       t.Key,
					Content:   content,
					Status:    string(t.Status),
					Pinned:    t.Pinned,
					Version:   t.Version,
					Agent:     t.Agent,
					UpdatedAt: t.UpdatedAt,
					Score:     score,
				})
			}
		}
	}

	if facts, err := e.listFacts(ctx, ns); err == nil {
		for _, f := range facts {
			text := strings.ToLower(f.Key + " " + f.Content + " " + f.Category)
			if score := lexicalScore(lowerQ, tokens, text); score > 0 {
				hits = append(hits, CanonicalHit{
					Kind:      string(KindFact),
					Key:       f.Key,
					Content:   f.Content,
					Pinned:    f.Pinned,
					Version:   f.Version,
					Agent:     f.Agent,
					UpdatedAt: f.UpdatedAt,
					Score:     score,
				})
			}
		}
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].UpdatedAt.After(hits[j].UpdatedAt)
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	if includeHistory {
		for i := range hits {
			fullKey, err := canonicalContextKey(UpdateKind(hits[i].Kind), hits[i].Key)
			if err != nil {
				continue
			}
			if hist, err := e.readContextHistory(ctx, ns, fullKey, 10); err == nil && len(hist) > 0 {
				hits[i].History = hist
			}
		}
	}
	if hits == nil {
		return []CanonicalHit{}
	}
	return hits
}

type noteIndexEntry struct {
	DocumentID  string    `json:"document_id"`
	Key         string    `json:"key,omitempty"`
	Title       string    `json:"title,omitempty"`
	Source      string    `json:"source,omitempty"`
	Agent       string    `json:"agent,omitempty"`
	ContentHash string    `json:"content_hash,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (e *Engine) recallNotes(ctx context.Context, ns, query string, limit int) []NoteHit {
	if e.hasEmbeddings {
		res, err := e.client.Knowledge().Search(ctx, ns, query, &cortex.KnowledgeSearchOpts{
			TopK:       limit,
			SearchMode: cortex.SearchModeHybrid,
		})
		if err == nil && res != nil {
			hits := make([]NoteHit, 0, len(res.Results))
			for _, r := range res.Results {
				if r == nil || r.Chunk == nil {
					continue
				}
				agent := r.Chunk.Metadata["agent"]
				if agent == "" && strings.HasPrefix(r.Source, "agent:") {
					agent = strings.TrimPrefix(r.Source, "agent:")
				}
				hits = append(hits, NoteHit{
					DocumentID:    r.Chunk.DocumentID,
					DocumentTitle: r.DocumentTitle,
					Source:        r.Source,
					Agent:         agent,
					Content:       r.Chunk.Content,
					Score:         r.Score,
				})
			}
			return hits
		}
	}

	// Zero-embedding fallback: scan indexed notes and fetch document bodies via Knowledge.GetDocument.
	keys, err := e.listAllKeys(ctx, ns, NotePrefix)
	if err != nil || len(keys) == 0 {
		return []NoteHit{}
	}
	tokens := queryTokens(query)
	lowerQ := strings.ToLower(query)

	var hits []NoteHit
	for _, k := range keys {
		entryRes, err := e.client.Context().Get(ctx, ns, k, nil)
		if err != nil || !entryRes.Exists {
			continue
		}
		idx, err := decodeContextValue[noteIndexEntry](entryRes.Value)
		if err != nil || idx.DocumentID == "" {
			continue
		}
		doc, err := e.client.Knowledge().GetDocument(ctx, ns, idx.DocumentID)
		if err != nil || doc == nil {
			continue
		}
		haystack := strings.ToLower(doc.Title + " " + idx.Key + " " + doc.Content)
		if score := lexicalScore(lowerQ, tokens, haystack); score > 0 {
			hits = append(hits, NoteHit{
				DocumentID:    doc.ID,
				DocumentTitle: doc.Title,
				Source:        idx.Source,
				Agent:         idx.Agent,
				Content:       truncateInline(doc.Content, 400),
				Score:         score,
			})
		}
	}

	sort.Slice(hits, func(i, j int) bool {
		return hits[i].Score > hits[j].Score
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	if hits == nil {
		return []NoteHit{}
	}
	return hits
}

func (e *Engine) recallActivity(ctx context.Context, ns, query string, limit int) []ActivityHit {
	if e.hasEmbeddings {
		res, err := e.client.Conversation().Search(ctx, ns, query, &cortex.ConversationSearchOpts{
			TopK:       limit,
			SearchMode: cortex.SearchModeHybrid,
		})
		if err == nil && res != nil {
			hits := make([]ActivityHit, 0, len(res.Results))
			for _, r := range res.Results {
				if r == nil || r.Message == nil {
					continue
				}
				hits = append(hits, ActivityHit{
					ThreadID:  r.Message.ThreadID,
					Timestamp: r.Message.CreatedAt,
					Agent:     r.Message.Metadata["agent"],
					Kind:      r.Message.Metadata["kind"],
					Content:   r.Message.Content,
					Score:     r.Score,
				})
			}
			return hits
		}
	}

	// Zero-embedding fallback: scan recent messages across project threads lexically.
	threads, _, err := e.client.Conversation().ListThreads(ctx, ns, "", 20)
	if err != nil || len(threads) == 0 {
		return []ActivityHit{}
	}
	tokens := queryTokens(query)
	lowerQ := strings.ToLower(query)

	var hits []ActivityHit
	for _, th := range threads {
		hist, err := e.client.Conversation().History(ctx, ns, th.ID, &cortex.HistoryOpts{
			LastN:             100,
			IncludeSummary:    false,
			SkipAutoSummarize: true,
		})
		if err != nil || hist == nil {
			continue
		}
		for _, m := range hist.Messages {
			haystack := strings.ToLower(m.Content + " " + m.Metadata["agent"] + " " + m.Metadata["key"])
			if score := lexicalScore(lowerQ, tokens, haystack); score > 0 {
				hits = append(hits, ActivityHit{
					ThreadID:  m.ThreadID,
					Timestamp: m.CreatedAt,
					Agent:     m.Metadata["agent"],
					Kind:      m.Metadata["kind"],
					Content:   m.Content,
					Score:     score,
				})
			}
		}
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Timestamp.After(hits[j].Timestamp)
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	if hits == nil {
		return []ActivityHit{}
	}
	return hits
}

func (e *Engine) recallEntities(ctx context.Context, ns, query string, limit int) []EntitySummary {
	mode := cortex.SearchModeText
	if e.hasEmbeddings {
		mode = cortex.SearchModeHybrid
	}

	res, err := e.client.Entity().Search(ctx, ns, query, &cortex.EntitySearchOpts{
		TopK:       limit,
		SearchMode: mode,
	})
	if err != nil && mode != cortex.SearchModeText {
		res, err = e.client.Entity().Search(ctx, ns, query, &cortex.EntitySearchOpts{
			TopK:       limit,
			SearchMode: cortex.SearchModeText,
		})
	}
	if err == nil && res != nil && len(res.Results) > 0 {
		out := make([]EntitySummary, 0, len(res.Results))
		for _, r := range res.Results {
			if r == nil || r.Entity == nil {
				continue
			}
			out = append(out, EntitySummary{
				Name:         r.Entity.Name,
				Type:         string(r.Entity.Type),
				Summary:      r.Entity.Summary,
				MentionCount: r.Entity.MentionCount,
			})
		}
		return out
	}

	// Lexical fallback when FTS/vector search returns empty or is unavailable.
	listed, err := e.client.Entity().List(ctx, ns, &cortex.EntityListOpts{Limit: 100})
	if err != nil || listed == nil {
		return []EntitySummary{}
	}
	tokens := queryTokens(query)
	lowerQ := strings.ToLower(query)
	out := make([]EntitySummary, 0)
	for _, ent := range listed.Entities {
		haystack := strings.ToLower(ent.Name + " " + ent.Summary + " " + strings.Join(ent.Aliases, " "))
		if lexicalScore(lowerQ, tokens, haystack) > 0 {
			out = append(out, EntitySummary{
				Name:         ent.Name,
				Type:         string(ent.Type),
				Summary:      ent.Summary,
				MentionCount: ent.MentionCount,
			})
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

func queryTokens(q string) []string {
	raw := strings.Fields(strings.ToLower(q))
	out := make([]string, 0, len(raw))
	for _, w := range raw {
		w = strings.Trim(w, `.,:;!?()[]{}"'`)
		if len(w) >= 2 {
			out = append(out, w)
		}
	}
	return out
}

func lexicalScore(lowerQuery string, tokens []string, haystack string) float64 {
	if haystack == "" {
		return 0
	}
	if strings.Contains(haystack, lowerQuery) {
		return 1.0
	}
	if len(tokens) == 0 {
		return 0
	}
	matched := 0
	for _, tok := range tokens {
		if strings.Contains(haystack, tok) {
			matched++
		}
	}
	if matched == 0 {
		return 0
	}
	return float64(matched) / float64(len(tokens)) * 0.8
}
