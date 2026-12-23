package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tgate/internal/history"
)

func TestHistoryCommandReadSide(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	dbPath := filepath.Join(home, ".tgate", "history.db")
	db, err := history.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Record(context.Background(), history.Entry{
		ProjectRoot: "/proj/x", TechStack: "Go", Sprint: 3, Passed: true, Outcome: "passed",
		Events: 40, Phases: 1, Reviews: 1, TotalMS: 2500, Verdicts: []string{"PASSED"},
		Models: map[string]string{"executor": "e", "reviewer": "r"},
	}); err != nil {
		t.Fatal(err)
	}
	db.Close()

	// Run from a directory with no config at all: the command must still
	// read the default history path.
	dir := t.TempDir()
	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := newHistoryCmd()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "sprint_3") || !strings.Contains(out.String(), "passed") {
		t.Fatalf("output:\n%s", out.String())
	}

	out.Reset()
	cmd = newHistoryCmd()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var entries []history.Entry
	if err := json.Unmarshal(out.Bytes(), &entries); err != nil || len(entries) != 1 || entries[0].Sprint != 3 {
		t.Fatalf("json: %s", out.String())
	}
}
