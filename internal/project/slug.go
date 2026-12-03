package project

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

var validSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// NormalizeSlug trims, lowercases, and validates a project slug.
func NormalizeSlug(raw string) (string, error) {
	slug := strings.ToLower(strings.TrimSpace(raw))
	if slug == "" {
		return "", fmt.Errorf("%w: project slug cannot be empty", ErrInvalidInput)
	}
	if strings.HasPrefix(slug, "_") {
		return "", fmt.Errorf("%w: project slug %q cannot start with '_'", ErrInvalidInput, raw)
	}
	if !validSlugRe.MatchString(slug) {
		return "", fmt.Errorf("%w: project slug %q must match ^[a-z0-9][a-z0-9_-]{0,62}$", ErrInvalidInput, raw)
	}
	return slug, nil
}

// NormalizeKey converts an explicit or derived item key into a clean canonical slug
// suitable for decision.<key>, task.<key>, or fact.<key>.
func NormalizeKey(raw string) (string, error) {
	cleaned := slugify(raw, 63)
	if cleaned == "" {
		return "", fmt.Errorf("%w: key cannot be empty", ErrInvalidInput)
	}
	return cleaned, nil
}

// DeriveKey builds a short stable key from free-form content when the caller
// omits an explicit key (first ~6 meaningful words, max 48 chars).
func DeriveKey(content string) (string, error) {
	words := strings.Fields(content)
	if len(words) > 6 {
		words = words[:6]
	}
	key := slugify(strings.Join(words, "-"), 48)
	if key == "" {
		return "", fmt.Errorf("%w: unable to derive key from content; please provide an explicit key", ErrInvalidInput)
	}
	return key, nil
}

func slugify(s string, maxLen int) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if r <= unicode.MaxASCII {
				b.WriteRune(r)
				lastDash = false
			}
		case r == '-' || r == '_' || r == ' ' || r == '.' || r == '/' || r == ':':
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
		if b.Len() >= maxLen {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > maxLen {
		out = strings.TrimRight(out[:maxLen], "-")
	}
	return out
}
