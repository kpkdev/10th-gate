package planning

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validPlan = "```tgate:plan\npaths = [\"main.go\", \"internal/\"]\ndepends_on = []\nexit_criteria = [\"builds\"]\n```\n\nProse.\n"

func TestParseAndValidateManifest(t *testing.T) {
	m, err := ParseManifestText(validPlan)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Paths) != 2 || len(m.ExitCriteria) != 1 {
		t.Fatalf("got %+v", m)
	}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"no manifest here",
		"```tgate:plan\npaths = [\"a\"]\n```\n",
		"```tgate:plan\npaths = []\nexit_criteria = [\"x\"]\n```\n",
		"```tgate:plan\npaths = [\"../x\"]\nexit_criteria = [\"x\"]\n```\n",
	} {
		m, err := ParseManifestText(bad)
		if err == nil {
			err = m.Validate()
		}
		if err == nil {
			t.Fatalf("expected invalid manifest for %q", bad)
		}
	}
}

func TestDiscoverPhases(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("sprint_1_phase_2.md", strings.Replace(validPlan, "\"main.go\"", "\"second.go\"", 1))
	write("sprint_1_phase_1.md", validPlan)
	write("sprint_2_phase_1.md", validPlan)
	write("notes.md", "ignore me")
	phases, err := DiscoverPhases(dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(phases) != 2 || phases[0].Phase != 1 || phases[1].Phase != 2 {
		t.Fatalf("got %+v", phases)
	}
	if _, err := DiscoverPhases(dir, 3); err == nil {
		t.Fatal("missing sprint should error")
	}
}

func TestScopeViolations(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "internal"), 0o755); err != nil {
		t.Fatal(err)
	}
	allowed := []string{"main.go", "internal/"}
	if err := os.WriteFile(filepath.Join(root, "main.go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		path string
		ok   bool
	}{
		{"main.go", true},
		{"internal/a.go", true},
		{"internal/deep/b.go", true},
		{"README.md", false},
		{"internalx/a.go", false},
	}
	for _, tc := range cases {
		v := ScopeViolations(root, allowed, []string{tc.path})
		if tc.ok && len(v) != 0 {
			t.Fatalf("%s should be in scope: %v", tc.path, v)
		}
		if !tc.ok && len(v) != 1 {
			t.Fatalf("%s should be a violation", tc.path)
		}
	}
}

func TestScopeDirectoryNeedsTrailingSlashOrExistingDir(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if v := ScopeViolations(root, []string{"pkg"}, []string{"pkg/a.go"}); len(v) != 0 {
		t.Fatalf("existing declared dir should scope its subtree: %v", v)
	}
	if v := ScopeViolations(root, []string{"notdir"}, []string{"notdir/a.go"}); len(v) != 1 {
		t.Fatalf("declared non-directory must not scope a subtree: %v", v)
	}
}

func TestPreflightClassifiesCreateModifyAndSpec(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "existing.go"), []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := &Manifest{
		Create:       []string{"new.go", "existing.go"},
		Modify:       []string{"existing.go", "missing.go"},
		DependsOn:    []string{"sprint_1"},
		ExitCriteria: []string{"builds"},
	}
	res := Preflight(root, m, func(string) bool { return false }, "currenthash", "plannedhash")
	joined := strings.Join(res.Problems, "\n")
	for _, want := range []string{
		"create path already exists: existing.go",
		"modify path does not exist: missing.go",
		"dependency not completed: sprint_1",
		"spec changed since plan_rendered",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in:\n%s", want, joined)
		}
	}
	if !res.Dirty() {
		t.Fatal("dirty check")
	}
	ok := Preflight(root, &Manifest{Paths: []string{"existing.go"}, ExitCriteria: []string{"x"}},
		func(string) bool { return true }, "", "")
	if ok.Dirty() {
		t.Fatalf("unexpected problems: %v", ok.Problems)
	}
}

func TestManifestRejectsTraversalAfterCleaning(t *testing.T) {
	// (On Windows, volume names like C:\ are covered by the VolumeName check;
	// backslashes are not separators on Unix.)
	for _, p := range []string{"x/../..", "a/../../etc/passwd", "/abs", "~/x"} {
		m := &Manifest{Paths: []string{p}, ExitCriteria: []string{"x"}}
		if err := m.Validate(); err == nil {
			t.Fatalf("path %q passed validation", p)
		}
	}
	if _, err := CleanManifestPath("src/../main.go"); err != nil || true {
		c, err := CleanManifestPath("src/../main.go")
		if err != nil || c != "main.go" {
			t.Fatalf("clean = %q, %v", c, err)
		}
	}
}

func TestParseManifestTextStrict(t *testing.T) {
	if _, err := ParseManifestText("```tgate:planfoo\npaths=[\"a\"]\n```\n"); err == nil {
		t.Fatal("tgate:planfoo fence must not parse as a manifest")
	}
	_, err := ParseManifestText("```tgate:plan\npaths = [\"a\"]\ndepends_on_typo = []\n```\n")
	if err == nil {
		t.Fatal("unknown manifest key must be rejected (DisallowUnknownFields)")
	}
	m, err := ParseManifestText("prose\n\n```tgate:plan\npaths = [\"a\"]\nexit_criteria = [\"x\"]\n```\n")
	if err != nil || m.Paths[0] != "a" {
		t.Fatalf("m = %+v err = %v", m, err)
	}
}

func TestScopeViolationsIgnoresInvalidAllowedPaths(t *testing.T) {
	root := t.TempDir()
	// "x/../.." in the allowed list must scope nothing, not the parent dir.
	v := ScopeViolations(root, []string{"x/../.."}, []string{".."})
	if len(v) != 1 {
		t.Fatalf("violations = %v, want [\"..\"]", v)
	}
}
