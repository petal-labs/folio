package project

import (
	"context"
	"sort"
	"strings"
	"unicode"
)

var similarityStopWords = map[string]struct{}{
	"the": {}, "and": {}, "for": {}, "with": {}, "from": {}, "that": {}, "this": {},
	"use": {}, "using": {}, "will": {}, "should": {}, "are": {}, "was": {}, "were": {},
	"have": {}, "has": {}, "had": {}, "not": {}, "but": {}, "all": {}, "any": {},
	"can": {}, "into": {}, "over": {}, "when": {}, "where": {}, "what": {}, "our": {},
}

type similarityCandidate struct {
	hint  SimilarKeyHint
	score float64
}

// findSimilarKeys compares a newly created canonical key and its content against
// existing active items of the same kind, returning up to 3 likely near-duplicates.
func (e *Engine) findSimilarKeys(ctx context.Context, ns string, kind UpdateKind, newKey, newContent string) []SimilarKeyHint {
	newKeyTokens := meaningfulTokens(newKey)
	newContentTokens := meaningfulTokens(newKey + " " + newContent)

	var candidates []similarityCandidate
	evaluate := func(existingKey, summary string, version int64, agent string) {
		if existingKey == newKey {
			return
		}
		score := keySimilarity(newKey, existingKey, newKeyTokens, newContentTokens, meaningfulTokens(existingKey), meaningfulTokens(existingKey+" "+summary))
		if score >= 0.40 {
			candidates = append(candidates, similarityCandidate{
				hint: SimilarKeyHint{
					Key:     existingKey,
					Summary: truncateInline(summary, 140),
					Version: version,
					Agent:   agent,
				},
				score: score,
			})
		}
	}

	switch kind {
	case KindDecision:
		items, err := e.listDecisions(ctx, ns)
		if err != nil {
			return nil
		}
		for _, d := range items {
			if d.Status != DecisionActive {
				continue
			}
			evaluate(d.Key, d.Statement, d.Version, d.Agent)
		}
	case KindTask:
		items, err := e.listTasks(ctx, ns)
		if err != nil {
			return nil
		}
		for _, t := range items {
			if t.Status == TaskDone {
				continue
			}
			evaluate(t.Key, t.Title, t.Version, t.Agent)
		}
	case KindFact:
		items, err := e.listFacts(ctx, ns)
		if err != nil {
			return nil
		}
		for _, f := range items {
			evaluate(f.Key, f.Content, f.Version, f.Agent)
		}
	default:
		return nil
	}

	if len(candidates) == 0 {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		return candidates[i].hint.Key < candidates[j].hint.Key
	})
	if len(candidates) > 3 {
		candidates = candidates[:3]
	}
	out := make([]SimilarKeyHint, len(candidates))
	for i, c := range candidates {
		out[i] = c.hint
	}
	return out
}

func keySimilarity(k1, k2 string, kt1, ct1, kt2, ct2 map[string]struct{}) float64 {
	// Direct substring containment on meaningful keys (e.g., "storage" vs "storage-backend").
	if len(k1) >= 4 && len(k2) >= 4 && (strings.Contains(k1, k2) || strings.Contains(k2, k1)) {
		return 0.9
	}
	keyJaccard := jaccard(kt1, kt2)
	contentJaccard := jaccard(ct1, ct2)
	if keyJaccard >= contentJaccard {
		return keyJaccard
	}
	return contentJaccard
}

func meaningfulTokens(s string) map[string]struct{} {
	fields := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	out := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		if len(f) < 3 {
			continue
		}
		if _, stop := similarityStopWords[f]; stop {
			continue
		}
		out[f] = struct{}{}
	}
	return out
}

func jaccard(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	if inter == 0 {
		return 0
	}
	union := len(a) + len(b) - inter
	return float64(inter) / float64(union)
}
