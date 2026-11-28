package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractRequirements(t *testing.T) {
	plan := "Add maxTotalLogBytes, rejectedExpiryDays and maxFilesPerRun to LogConfig; add LogArchiver.enforceStorageBudget().\nThe phase must work."
	got := extractRequirements(plan)
	want := []string{"LogConfig", "enforceStorageBudget", "maxFilesPerRun", "maxTotalLogBytes", "rejectedExpiryDays"}
	for _, w := range want {
		found := false
		for _, g := range got {
			if g == w {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing %q in %v", w, got)
		}
	}
	for _, g := range got {
		if g == "The" || g == "src/main" {
			t.Fatalf("prose/path leaked: %v", got)
		}
	}
}

func TestCheckRequirementsFindsOnlyDeclaredPaths(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.kt"), []byte("field maxTotalLogBytes = 0\nclass LogConfig\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	checks := checkRequirements(root, []string{"a.kt"}, []string{"maxTotalLogBytes", "enforceStorageBudget", "LogConfig"})
	bySym := map[string]requirementCheck{}
	for _, c := range checks {
		bySym[c.Symbol] = c
	}
	if !bySym["maxTotalLogBytes"].Found || bySym["maxTotalLogBytes"].Location != "a.kt:1" {
		t.Fatalf("maxTotalLogBytes: %+v", bySym["maxTotalLogBytes"])
	}
	if bySym["enforceStorageBudget"].Found {
		t.Fatalf("enforceStorageBudget should be missing")
	}
	text := traceabilityText(checks)
	if !strings.Contains(text, "`maxTotalLogBytes`: found at a.kt:1") || !strings.Contains(text, "`enforceStorageBudget`: NOT FOUND") {
		t.Fatalf("text: %s", text)
	}
}
