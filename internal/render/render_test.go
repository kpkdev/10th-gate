package render

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tgate/internal/findings"
)

func testFinding() []findings.Finding {
	return []findings.Finding{{
		ID: "F1", Severity: findings.SeverityMajor, Confidence: findings.ConfidenceHigh,
		Location: "main.go:3", Claim: "empty main", Evidence: "does nothing",
	}}
}

func TestAllBuiltinTemplatesRender(t *testing.T) {
	r := New(t.TempDir())
	prompts := map[string]func() (Prompt, error){
		"executor_initial": func() (Prompt, error) {
			return r.ExecutorInitial(ExecutorData{Plan: "p", Paths: []string{"main.go"}, ExitCriteria: []string{"builds"}, GateCommands: []string{"go build ."}, ChunkLines: 300, Resumed: true})
		},
		"executor_fix": func() (Prompt, error) {
			return r.ExecutorFix(ExecutorFixData{FixPlan: "fix", Findings: testFinding(), Paths: []string{"main.go"}, ExitCriteria: []string{"builds"}, GateCommands: []string{"go build ."}, ChunkLines: 300, Attempt: 1})
		},
		"detection": func() (Prompt, error) {
			return r.Detection(DetectionData{Plan: "p", Paths: []string{"main.go"}, ExitCriteria: []string{"builds"}, GateResults: "ok", Source: "src", MaxFindings: 20, LineProtocol: true})
		},
		"adjudication": func() (Prompt, error) {
			return r.Adjudication(AdjudicationData{Plan: "p", Candidates: testFinding(), GateResults: "ok", Source: "src", MaxFindings: 20, LineProtocol: true})
		},
		"builder_b": func() (Prompt, error) {
			return r.BuilderB(BuilderBData{Plan: "p", Findings: testFinding(), GateResults: "ok", ArtifactPath: "out.md", Attempt: 1})
		},
		"confirmation": func() (Prompt, error) {
			return r.Confirmation(ConfirmationData{Findings: testFinding(), FixPlan: "fix", GateResults: "ok", Source: "src", MaxFindings: 20})
		},
	}
	for name, fn := range prompts {
		p, err := fn()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.TrimSpace(p.System) == "" || strings.TrimSpace(p.User) == "" {
			t.Fatalf("%s: empty prompt half", name)
		}
	}
}

func TestLineProtocolInjected(t *testing.T) {
	r := New(t.TempDir())
	p, err := r.Detection(DetectionData{LineProtocol: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.User, "AREAS:") {
		t.Fatal("line protocol instructions missing")
	}
	p, err = r.Detection(DetectionData{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(p.User, "Respond ONLY in this line protocol") {
		t.Fatal("line protocol leaked into schema mode")
	}
}

func TestProjectOverride(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "tgate", "prompts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "detection.system.md"), []byte("CUSTOM {{.MaxFindings}}"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := New(root).Detection(DetectionData{MaxFindings: 7})
	if err != nil {
		t.Fatal(err)
	}
	if p.System != "CUSTOM 7" {
		t.Fatalf("override not used: %q", p.System)
	}
}
