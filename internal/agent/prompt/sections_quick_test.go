package prompt

import (
	"fmt"
	"testing"
)

func TestSectionsLoad(t *testing.T) {
	sections := AllSections()
	if len(sections) == 0 {
		t.Fatal("no sections loaded")
	}
	for _, s := range sections {
		fmt.Printf("  %-25s %d bytes\n", s.ID, len(s.Content))
	}
	full := SectionsToString(sections)
	fmt.Printf("Total: %d bytes\n", len(full))
	if len(full) < 100 {
		t.Fatalf("sections too short: %d bytes", len(full))
	}
	// Check identity section is first
	if sections[0].ID != "identity" {
		t.Fatalf("expected identity first, got %s", sections[0].ID)
	}
	if !contains(full, "You are an expert software engineer and coding assistant working in Crux.") {
		t.Fatal("missing identity section")
	}
	if !contains(full, "Prefer `codebase_search` first") {
		t.Fatal("missing codebase_search guidance")
	}
	if !contains(full, "file_path:line_number") || !contains(full, "file:///absolute/path") {
		t.Fatal("missing code_references file:// vs file_path:line_number guidance")
	}
}

func TestExcludedSectionsDoNotLoad(t *testing.T) {
	for _, section := range AllSections() {
		if excludedSections[section.ID] {
			t.Fatalf("excluded section %q was loaded", section.ID)
		}
	}
}

func contains(s, sub string) bool {
	return len(s) > 0 && len(sub) > 0 && indexOf(s, sub) >= 0
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
