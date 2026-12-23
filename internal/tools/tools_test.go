package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestSandbox(t *testing.T) (Sandbox, string) {
	t.Helper()
	root := t.TempDir()
	sb, err := NewSandbox(root, true)
	if err != nil {
		t.Fatal(err)
	}
	return sb, root
}

func TestSandboxRejectsEscapes(t *testing.T) {
	sb, _ := newTestSandbox(t)
	for _, p := range []string{"/etc/passwd", "../outside", "a/../../outside", "~/secrets"} {
		if _, err := sb.Resolve(p); err == nil {
			t.Fatalf("expected rejection for %q", p)
		}
	}
	if _, err := sb.Resolve("internal/main.go"); err != nil {
		t.Fatalf("legit relative path rejected: %v", err)
	}
}

func TestSandboxRejectsSymlinkEscape(t *testing.T) {
	sb, root := newTestSandbox(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := sb.Resolve("link/evil.txt"); err == nil {
		t.Fatal("symlink escape was not rejected")
	}
}

func TestWriteRootEnforcedForNonWriters(t *testing.T) {
	root := t.TempDir()
	artifacts := filepath.Join(root, "tgate-output", "sprint_1", "artifacts")
	sb, err := NewSandbox(root, false, artifacts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sb.CheckWrite("tgate-output/sprint_1/artifacts/plan.md"); err != nil {
		t.Fatalf("artifact write rejected: %v", err)
	}
	if _, err := sb.CheckWrite("main.go"); err == nil {
		t.Fatal("non-writer was allowed to write source")
	}
	if _, err := sb.CheckWrite("tgate-output/sprint_1/events.jsonl"); err == nil {
		t.Fatal("non-writer escaped the artifacts root")
	}
}

func TestHarnessConfigAndOutputAreNotWritable(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "tgate.toml"), []byte("[project]\nroot='.'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "tgate-output", "sprint_1"), 0o755); err != nil {
		t.Fatal(err)
	}
	sb, err := NewSandbox(root, true)
	if err != nil {
		t.Fatal(err)
	}
	sb.Protected = []string{filepath.Join(sb.ProjectRoot, "tgate.toml"), filepath.Join(sb.ProjectRoot, "tgate-output")}
	if _, err := sb.CheckRead("tgate.toml"); err != nil {
		t.Fatalf("reading the config must stay allowed: %v", err)
	}
	for _, p := range []string{"tgate.toml", "tgate-output/sprint_1/events.jsonl"} {
		if _, err := sb.CheckWrite(p); err == nil {
			t.Fatalf("executor was allowed to write harness path %q", p)
		}
	}
	if _, err := sb.CheckWrite("main.go"); err != nil {
		t.Fatalf("source write rejected: %v", err)
	}
}

func TestWriteEnforcesChunkLimit(t *testing.T) {
	root := t.TempDir()
	sb, err := NewSandbox(root, true)
	if err != nil {
		t.Fatal(err)
	}
	wt := WriteTool{Sandbox: sb, MaxLines: 3}
	res := wt.Invoke(context.Background(), Args{
		"path": "chunk.txt", "mode": "write", "content": "a\nb\nc\nd\n",
	})
	if res.Err == "" || !strings.Contains(res.Err, "chunk limit") {
		t.Fatalf("oversized write was not rejected: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(root, "chunk.txt")); !os.IsNotExist(err) {
		t.Fatal("rejected write touched the filesystem")
	}

	res = wt.Invoke(context.Background(), Args{"path": "chunk.txt", "mode": "write", "content": "a\nb\n"})
	if res.Err != "" {
		t.Fatal(res.Err)
	}
	res = wt.Invoke(context.Background(), Args{"path": "chunk.txt", "mode": "append", "content": "c\n"})
	if res.Err != "" {
		t.Fatal(res.Err)
	}
	blob, err := os.ReadFile(filepath.Join(root, "chunk.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(blob) != "a\nb\nc\n" {
		t.Fatalf("got %q", blob)
	}
}

func TestRunCommandAllowlist(t *testing.T) {
	sb, _ := newTestSandbox(t)
	rc := RunCommandTool{Sandbox: sb, Allowlist: []AllowRule{
		{Program: "echo", ArgsPrefix: []string{"hi"}},
	}}
	ok := rc.Invoke(context.Background(), Args{"program": "echo", "args": []any{"hi", "$(whoami)"}})
	if ok.Err != "" {
		t.Fatalf("allowlisted command failed: %s", ok.Err)
	}
	if !strings.Contains(ok.Out, "$(whoami)") {
		t.Fatalf("shell substitution happened; output: %s", ok.Out)
	}
	if ok.ExitCode == nil || *ok.ExitCode != 0 {
		t.Fatalf("exit code not recorded: %+v", ok)
	}

	for _, args := range []Args{
		{"program": "rm", "args": []any{"-rf", "/"}},
		{"program": "echo", "args": []any{"nope"}},
		{"program": "sh", "args": []any{"-c", "echo pwned"}},
	} {
		res := rc.Invoke(context.Background(), args)
		if res.Err == "" || !strings.Contains(res.Err, "not in the allowlist") {
			t.Fatalf("expected allowlist refusal for %v, got %+v", args, res)
		}
	}
}

func TestRunCommandExactGateArgs(t *testing.T) {
	sb, _ := newTestSandbox(t)
	rc := RunCommandTool{Sandbox: sb, Allowlist: []AllowRule{
		{Program: "go", ExactArgs: []string{"build", "./..."}},
	}}
	if !rc.Allowlist[0].Matches("go", []string{"build", "./..."}) {
		t.Fatal("exact gate argv should match")
	}
	if rc.Allowlist[0].Matches("go", []string{"build", "./...", "-o", "/tmp/x"}) {
		t.Fatal("exact gate argv must not allow appended args")
	}
	_ = rc
}

func TestGlobAndGrepStayInsideRoot(t *testing.T) {
	sb, root := newTestSandbox(t)
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n// needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	glob := GlobTool{Sandbox: sb}
	res := glob.Invoke(context.Background(), Args{"pattern": "*.go"})
	if res.Err != "" || !strings.Contains(res.Out, "a.go") {
		t.Fatalf("glob: %+v", res)
	}
	if res := glob.Invoke(context.Background(), Args{"pattern": "../*.go"}); res.Err == "" {
		t.Fatal("escaping glob pattern was not rejected")
	}
	grep := GrepTool{Sandbox: sb}
	res = grep.Invoke(context.Background(), Args{"pattern": "needle", "path": "."})
	if res.Err != "" || !strings.Contains(res.Out, "a.go:2") {
		t.Fatalf("grep: %+v", res)
	}
}

func TestEditToolChunkCap(t *testing.T) {
	sb, root := newTestSandbox(t)
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	et := EditTool{Sandbox: sb, MaxLines: 3}
	// Oversized replacement is rejected physically.
	big := strings.Repeat("// x\n", 10)
	res := et.Invoke(context.Background(), Args{"path": "main.go", "old": "func main() {}", "new": big})
	if res.Err == "" || !strings.Contains(res.Err, "chunk limit") {
		t.Fatalf("expected chunk-limit rejection, got %+v", res)
	}
	// A within-cap edit still works.
	res = et.Invoke(context.Background(), Args{"path": "main.go", "old": "func main() {}", "new": "func main() { /* ok */ }"})
	if res.Err != "" {
		t.Fatalf("valid edit failed: %s", res.Err)
	}
	// Files over the 1 MiB edit cap are rejected, not read into memory.
	if err := os.WriteFile(filepath.Join(root, "big.go"), make([]byte, 1<<20+1), 0o644); err != nil {
		t.Fatal(err)
	}
	res = et.Invoke(context.Background(), Args{"path": "big.go", "old": "a", "new": "b"})
	if res.Err == "" || !strings.Contains(res.Err, "1 MiB") {
		t.Fatalf("expected 1 MiB cap rejection, got %+v", res)
	}
}

func TestEmptyAllowRuleMatchesNothing(t *testing.T) {
	sb, _ := newTestSandbox(t)
	rc := RunCommandTool{Sandbox: sb, Allowlist: []AllowRule{{Program: "git"}}}
	res := rc.Invoke(context.Background(), Args{"program": "git", "args": []any{"status"}})
	if res.Err == "" {
		t.Fatal("a rule with neither ExactArgs nor ArgsPrefix must not match any argv")
	}
}
