package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// BindingFileName is the repo-local file name that binds a directory to a default Folio project.
const BindingFileName = ".folio"

type bindingFile struct {
	Project string `yaml:"project"`
	Slug    string `yaml:"slug"`
}

// FindProjectBinding walks upward from startDir (or cwd if empty) looking for a .folio file.
// It stops after checking the enclosing git repository root (a directory containing .git)
// or the filesystem root. Returns ("", "", nil) if no binding file is found.
func FindProjectBinding(startDir string) (slug string, foundPath string, err error) {
	dir := strings.TrimSpace(startDir)
	if dir == "" {
		dir, err = os.Getwd()
		if err != nil {
			return "", "", fmt.Errorf("determine working directory: %w", err)
		}
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return "", "", fmt.Errorf("resolve directory %q: %w", startDir, err)
	}

	for {
		candidate := filepath.Join(dir, BindingFileName)
		info, statErr := os.Stat(candidate)
		if statErr == nil && !info.IsDir() {
			slug, parseErr := ParseProjectBinding(candidate)
			if parseErr != nil {
				return "", candidate, parseErr
			}
			return slug, candidate, nil
		}

		// Stop walking past the git repository root so unrelated parent files are not inherited.
		if _, gitErr := os.Stat(filepath.Join(dir, ".git")); gitErr == nil {
			return "", "", nil
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", nil
		}
		dir = parent
	}
}

// ParseProjectBinding parses a .folio file supporting either:
//   - YAML (`project: my-slug` or `slug: my-slug`)
//   - Plain text (first non-empty, non-comment line as the slug)
func ParseProjectBinding(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return "", fmt.Errorf("binding file %s is empty", path)
	}

	// Try structured YAML mapping first if it contains a colon.
	if bytes.Contains(trimmed, []byte(":")) {
		var bf bindingFile
		if err := yaml.Unmarshal(trimmed, &bf); err == nil {
			if s := strings.TrimSpace(bf.Project); s != "" {
				return s, nil
			}
			if s := strings.TrimSpace(bf.Slug); s != "" {
				return s, nil
			}
		}
	}

	// Fallback: plain-text single-line slug (skipping blank lines and # comments).
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.Contains(line, ":") {
			return "", fmt.Errorf("invalid binding file %s: expected 'project: <slug>' or a plain project slug", path)
		}
		return line, nil
	}

	return "", fmt.Errorf("binding file %s does not specify a project slug", path)
}

// WriteProjectBinding creates or updates .folio in dir (or cwd if empty) bound to slug.
func WriteProjectBinding(dir, slug string) (string, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return "", errors.New("project slug cannot be empty")
	}
	if strings.TrimSpace(dir) == "" {
		var err error
		dir, err = os.Getwd()
		if err != nil {
			return "", fmt.Errorf("determine working directory: %w", err)
		}
	}
	target := filepath.Join(dir, BindingFileName)
	content := fmt.Sprintf("project: %s\n", slug)
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("write %s: %w", target, err)
	}
	return target, nil
}
