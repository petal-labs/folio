package project

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/petal-labs/cortex/v2/pkg/cortex"
)

const maxIngestFileBytes = 2 << 20 // 2 MiB per document

// IngestFiles walks a single file or directory and ingests UTF-8 text documents into
// the project's Knowledge notes store with idempotent SHA-256 content hashing.
func (e *Engine) IngestFiles(ctx context.Context, in IngestInput) (*IngestSummary, error) {
	slug, err := NormalizeSlug(in.Project)
	if err != nil {
		return nil, err
	}
	target := strings.TrimSpace(in.Path)
	if target == "" {
		return nil, fmt.Errorf("%w: path is required", ErrInvalidInput)
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, fmt.Errorf("stat %q: %w", target, err)
	}

	agent := normalizeAgent(in.Agent)
	now := time.Now().UTC()

	// Ensure project exists (auto-create if new, consistent with Update).
	meta, _, err := e.resolveOrCreateProject(ctx, slug, KindNote, target, "", UpdateInput{Project: slug, Agent: agent}, agent, now)
	if err != nil {
		return nil, err
	}
	colID, err := e.ensureNotesCollection(ctx, meta.Namespace)
	if err != nil {
		return nil, err
	}

	files, baseDir, err := collectIngestFiles(target, info, in.Patterns, in.Recursive)
	if err != nil {
		return nil, err
	}

	summary := &IngestSummary{
		Project: meta.Slug,
		Items:   make([]IngestItem, 0, len(files)),
	}

	changed := false
	for _, filePath := range files {
		relPath, relErr := filepath.Rel(baseDir, filePath)
		if relErr != nil {
			relPath = filepath.Base(filePath)
		}
		relSlash := filepath.ToSlash(relPath)

		item := e.ingestSingleFile(ctx, meta, colID, filePath, relSlash, agent)
		summary.Items = append(summary.Items, item)
		switch item.Status {
		case "ingested":
			summary.Ingested++
			changed = true
		case "updated":
			summary.Updated++
			changed = true
		case "skipped":
			summary.Skipped++
		case "failed":
			summary.Failed++
		}
	}

	if changed {
		e.bestEffortTouch(ctx, meta, agent, time.Now().UTC())
		e.bestEffortLog(ctx, meta.Namespace, agent, "ingest", meta.Slug,
			fmt.Sprintf("Ingested files from %s: %d new, %d updated, %d skipped",
				filepath.Base(target), summary.Ingested, summary.Updated, summary.Skipped))
	}

	return summary, nil
}

func (e *Engine) ingestSingleFile(ctx context.Context, meta *ProjectMeta, colID, filePath, relSlash, agent string) IngestItem {
	info, err := os.Stat(filePath)
	if err != nil {
		return IngestItem{Path: relSlash, Status: "failed", Reason: err.Error()}
	}
	if info.Size() == 0 {
		return IngestItem{Path: relSlash, Status: "skipped", Reason: "empty file"}
	}
	if info.Size() > maxIngestFileBytes {
		return IngestItem{Path: relSlash, Status: "skipped", Reason: fmt.Sprintf("exceeds %d MiB limit", maxIngestFileBytes>>20)}
	}

	data, err := os.ReadFile(filePath)
	if err != nil {
		return IngestItem{Path: relSlash, Status: "failed", Reason: err.Error()}
	}
	if !utf8.Valid(data) || strings.ContainsRune(string(data), '\x00') {
		return IngestItem{Path: relSlash, Status: "skipped", Reason: "binary or non-UTF-8 file"}
	}
	content := strings.TrimSpace(string(data))
	if content == "" {
		return IngestItem{Path: relSlash, Status: "skipped", Reason: "whitespace-only file"}
	}

	sum := sha256.Sum256(data)
	contentHash := hex.EncodeToString(sum[:])

	key, err := ingestKeyForRelPath(relSlash)
	if err != nil {
		return IngestItem{Path: relSlash, Status: "failed", Reason: err.Error()}
	}
	fullKey := NotePrefix + key
	ns := meta.Namespace

	var prevDocID string
	var prevHash string
	if prevRes, getErr := e.client.Context().Get(ctx, ns, fullKey, nil); getErr == nil && prevRes.Exists {
		if prevIdx, decErr := decodeContextValue[noteIndexEntry](prevRes.Value); decErr == nil {
			prevDocID = prevIdx.DocumentID
			prevHash = prevIdx.ContentHash
		}
	}

	if prevHash != "" && prevHash == contentHash {
		return IngestItem{
			Path:       relSlash,
			Key:        key,
			DocumentID: prevDocID,
			Status:     "skipped",
			Reason:     "unchanged",
		}
	}

	title := ingestTitleForFile(relSlash, content)
	source := "file:" + relSlash
	contentType := contentTypeForPath(filePath)

	ingestRes, err := e.client.Knowledge().Ingest(ctx, ns, colID, content, &cortex.IngestOpts{
		Title:       title,
		Source:      source,
		ContentType: contentType,
		Metadata: map[string]string{
			"agent":  agent,
			"kind":   string(KindNote),
			"key":    key,
			"source": source,
		},
	})
	if err != nil {
		return IngestItem{Path: relSlash, Key: key, Status: "failed", Reason: fmt.Sprintf("ingest: %v", err)}
	}

	now := time.Now().UTC()
	_, err = e.setContextWithConflict(ctx, ns, fullKey, noteIndexEntry{
		DocumentID:  ingestRes.DocumentID,
		Key:         key,
		Title:       title,
		Source:      source,
		Agent:       agent,
		ContentHash: contentHash,
		UpdatedAt:   now,
	}, agent, nil)
	if err != nil {
		if delErr := e.client.Knowledge().DeleteDocument(ctx, ns, ingestRes.DocumentID); delErr != nil {
			e.logger.Warn("failed to clean up orphaned ingested doc", "project", meta.Slug, "document_id", ingestRes.DocumentID, "err", delErr)
		}
		return IngestItem{Path: relSlash, Key: key, Status: "failed", Reason: fmt.Sprintf("index: %v", err)}
	}

	status := "ingested"
	if prevDocID != "" && prevDocID != ingestRes.DocumentID {
		status = "updated"
		if delErr := e.client.Knowledge().DeleteDocument(ctx, ns, prevDocID); delErr != nil && !errors.Is(delErr, cortex.ErrNotFound) {
			e.logger.Warn("failed to delete replaced ingested doc", "project", meta.Slug, "document_id", prevDocID, "err", delErr)
		}
	}

	return IngestItem{
		Path:       relSlash,
		Key:        key,
		DocumentID: ingestRes.DocumentID,
		Status:     status,
	}
}

func collectIngestFiles(target string, info fs.FileInfo, patterns []string, recursive bool) ([]string, string, error) {
	if !info.IsDir() {
		return []string{target}, filepath.Dir(target), nil
	}

	cleanPatterns := make([]string, 0, len(patterns))
	for _, p := range patterns {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			if _, err := filepath.Match(trimmed, "sample"); err != nil {
				return nil, "", fmt.Errorf("%w: invalid glob pattern %q: %v", ErrInvalidInput, trimmed, err)
			}
			cleanPatterns = append(cleanPatterns, trimmed)
		}
	}

	var files []string
	walkErr := filepath.WalkDir(target, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path == target {
				return nil
			}
			if !recursive {
				return filepath.SkipDir
			}
			if shouldSkipDir(name) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(name, ".") {
			return nil
		}
		if len(cleanPatterns) > 0 && !matchesAnyPattern(name, cleanPatterns) {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if walkErr != nil {
		return nil, "", fmt.Errorf("walk %q: %w", target, walkErr)
	}
	sort.Strings(files)
	return files, target, nil
}

func shouldSkipDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case "node_modules", "vendor", "dist", "build", "target", "__pycache__":
		return true
	}
	return false
}

func matchesAnyPattern(name string, patterns []string) bool {
	for _, p := range patterns {
		if ok, err := filepath.Match(p, name); err == nil && ok {
			return true
		}
	}
	return false
}

func ingestKeyForRelPath(relSlash string) (string, error) {
	noExt := strings.TrimSuffix(relSlash, filepath.Ext(relSlash))
	if noExt == "" {
		noExt = relSlash
	}
	return NormalizeKey(noExt)
}

func ingestTitleForFile(relSlash, content string) string {
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "# ") {
			heading := strings.TrimSpace(strings.TrimPrefix(trimmed, "# "))
			if heading != "" {
				return truncateInline(heading, 100)
			}
		}
		if trimmed != "" {
			break
		}
	}
	return relSlash
}

func contentTypeForPath(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown":
		return "text/markdown"
	case ".json":
		return "application/json"
	case ".yaml", ".yml":
		return "application/yaml"
	default:
		return "text/plain"
	}
}
