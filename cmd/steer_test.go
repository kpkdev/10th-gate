package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSteerWritesSidecar(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	dir := filepath.Join(home, ".config", "10th-gate")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	global := "[project]\nroot = \".\"\n[models]\narchitect=\"a\"\nbuilder=\"b\"\nexecutor=\"e\"\nreviewer=\"r\"\n[gates]\ncompile=[\"go\",\"build\"]\ntest=[\"go\",\"test\"]\n[llm]\nendpoint=\"http://local/v1\"\n[output]\ndir=\"./tgate-output\"\n"
	if err := os.WriteFile(filepath.Join(dir, "tgate.toml"), []byte(global), 0o644); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	old, _ := os.Getwd()
	defer os.Chdir(old)
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	cmd := newSteerCmd()
	cmd.SetArgs([]string{"-s", "2", "focus", "on", "tests"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(filepath.Join(root, "tgate-output", "sprint_2", "steer.json"))
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(blob, &d); err != nil || d.Message != "focus on tests" {
		t.Fatalf("steer.json = %q %v", blob, err)
	}
	// Empty message rejected.
	cmd = newSteerCmd()
	cmd.SetArgs([]string{"   "})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("want empty-message error, got %v", err)
	}
}
