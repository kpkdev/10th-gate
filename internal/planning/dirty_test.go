package planning

import (
	"os"
	"path/filepath"
	"testing"

	"tgate/internal/state"
)

func writeSprint(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMarkDirtyPropagatesTransitively(t *testing.T) {
	root := t.TempDir()
	planDir := filepath.Join(root, "out", "plan")
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeSprint(t, planDir, "sprint_1.md", validPlan)
	writeSprint(t, planDir, "sprint_2.md", replaceDep("sprint_1"))
	writeSprint(t, planDir, "sprint_3.md", replaceDep("sprint_2"))
	outDir := filepath.Join(root, "out")

	g, err := LoadGraph(planDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := g.Downstream("sprint_1"); len(got) != 2 || got[0] != "sprint_2" || got[1] != "sprint_3" {
		t.Fatalf("downstream: %v", got)
	}
	dirty, err := MarkDirty(outDir, planDir, "sprint_1", "plan gap")
	if err != nil {
		t.Fatal(err)
	}
	if len(dirty) != 2 {
		t.Fatalf("marked: %v", dirty)
	}
	status, err := Dirty(outDir, planDir)
	if err != nil {
		t.Fatal(err)
	}
	if !status["sprint_2"].Dirty || !status["sprint_3"].Dirty {
		t.Fatalf("status: %+v", status)
	}
	// Replanning sprint 2 clears only sprint 2.
	log, err := state.Open(filepath.Join(outDir, "sprint_2", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(state.PlanRendered, 0, "", map[string]any{"trigger": "replan"}); err != nil {
		t.Fatal(err)
	}
	status, err = Dirty(outDir, planDir)
	if err != nil {
		t.Fatal(err)
	}
	if status["sprint_2"].Dirty || !status["sprint_3"].Dirty {
		t.Fatalf("after replan: %+v", status)
	}
	if txt := FormatStatus(g, status); txt == "" {
		t.Fatal("empty status")
	}
}

func replaceDep(dep string) string {
	return "```tgate:plan\npaths = [\"main.go\"]\ndepends_on = [\"" + dep + "\"]\nexit_criteria = [\"builds\"]\n```\n"
}
