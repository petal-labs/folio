package project

import (
	"errors"
	"testing"
)

func TestNormalizeSlug(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"Folio", "folio"},
		{"  Tahiti-v2  ", "tahiti-v2"},
		{"my_proj_1", "my_proj_1"},
	}
	for _, tc := range valid {
		got, err := NormalizeSlug(tc.in)
		if err != nil {
			t.Errorf("NormalizeSlug(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("NormalizeSlug(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{"", "   ", "_folio_registry", "_private", "-leading-dash", "has space", "bad/slash"}
	for _, in := range invalid {
		if got, err := NormalizeSlug(in); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("NormalizeSlug(%q) = (%q, %v), want ErrInvalidInput", in, got, err)
		}
	}
}

func TestNormalizeAndDeriveKey(t *testing.T) {
	got, err := NormalizeKey("  Storage Backend: SQLite/WAL  ")
	if err != nil {
		t.Fatalf("NormalizeKey failed: %v", err)
	}
	if got != "storage-backend-sqlite-wal" {
		t.Fatalf("got %q, want %q", got, "storage-backend-sqlite-wal")
	}

	derived, err := DeriveKey("Switch MCP transport from SSE to Streamable HTTP with bearer tokens")
	if err != nil {
		t.Fatalf("DeriveKey failed: %v", err)
	}
	if derived != "switch-mcp-transport-from-sse-to" {
		t.Fatalf("got %q, want %q", derived, "switch-mcp-transport-from-sse-to")
	}
}
