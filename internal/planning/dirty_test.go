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
	// The source sprint is marked too, plus its transitive dependents.
	if len(dirty) != 3 || dirty[0] != "sprint_1" {
		t.Fatalf("marked: %v", dirty)
	}
	status, err := Dirty(outDir, planDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"sprint_1", "sprint_2", "sprint_3"} {
		if !status[id].Dirty {
			t.Fatalf("status: %+v", status)
		}
	}
	// An edge added AFTER the mark still propagates through the graph.
	writeSprint(t, planDir, "sprint_4.md", replaceDep("sprint_3"))
	status, err = Dirty(outDir, planDir)
	if err != nil {
		t.Fatal(err)
	}
	if !status["sprint_4"].Dirty || status["sprint_4"].Source != "sprint_1" {
		t.Fatalf("late-added edge did not propagate: %+v", status["sprint_4"])
	}
	// Replanning the source clears only the source; each marked dependent
	// keeps its own mark until it is replanned too (targeted regeneration).
	log, err := state.Open(filepath.Join(outDir, "sprint_1", "events.jsonl"))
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
	if status["sprint_1"].Dirty {
		t.Fatalf("source should be clean after its replan: %+v", status)
	}
	if !status["sprint_2"].Dirty || !status["sprint_4"].Dirty {
		t.Fatalf("dependents stay dirty until replanned: %+v", status)
	}
	// Replanning every marked dependent clears the graph.
	for _, id := range []string{"sprint_2", "sprint_3"} {
		l, err := state.Open(filepath.Join(outDir, id, "events.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := l.Append(state.PlanRendered, 0, "", map[string]any{"trigger": "replan"}); err != nil {
			t.Fatal(err)
		}
	}
	status, err = Dirty(outDir, planDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"sprint_1", "sprint_2", "sprint_3", "sprint_4"} {
		if status[id].Dirty {
			t.Fatalf("after replanning all marked sprints, %s still dirty: %+v", id, status)
		}
	}
	g, err = LoadGraph(planDir)
	if err != nil {
		t.Fatal(err)
	}
	if txt := FormatStatus(g, status); txt == "" {
		t.Fatal("empty status")
	}
}

func replaceDep(dep string) string {
	return "```tgate:plan\npaths = [\"main.go\"]\ndepends_on = [\"" + dep + "\"]\nexit_criteria = [\"builds\"]\n```\n"
}
