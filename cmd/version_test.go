package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestVersionCmd(t *testing.T) {
	root := NewRootCmd()

	// Assert the version subcommand exists.
	var found bool
	for _, c := range root.Commands() {
		if c.Name() == "version" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("version subcommand not found")
	}

	// Execute the version command with captured output.
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetArgs([]string{"version"})
	if err := root.Execute(); err != nil {
		t.Fatalf("root command returned error: %v", err)
	}
	if got := buf.String(); got != versionLine()+"\n" {
		t.Errorf("output = %q, want %q", got, versionLine()+"\n")
	}
	if !strings.HasPrefix(buf.String(), "tgate "+Version) {
		t.Errorf("output should start with the version: %q", buf.String())
	}
}

func TestVersionCmdJSON(t *testing.T) {
	root := NewRootCmd()

	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetArgs([]string{"version", "--json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("root command returned error: %v", err)
	}

	var parsed map[string]string
	if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatalf("output is not valid JSON: %v\noutput: %q", err, buf.String())
	}

	v, ok := parsed["version"]
	if !ok {
		t.Fatal("version field missing from JSON output")
	}
	if v == "" {
		t.Error("version field is empty")
	}

	if parsed["version"] != Version {
		t.Errorf("version = %q, want %q", parsed["version"], Version)
	}
	if parsed["go"] == "" {
		t.Error("go field missing from JSON output")
	}
}
