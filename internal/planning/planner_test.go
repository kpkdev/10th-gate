package planning

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tgate/internal/config"
	"tgate/internal/gotchas"
	"tgate/internal/llm"
	"tgate/internal/state"
)

type plannerFake struct {
	responses []*llm.Response
	calls     []llm.Request
}

func (f *plannerFake) Stream(ctx context.Context, req llm.Request) (*llm.Response, error) {
	f.calls = append(f.calls, req)
	if len(f.responses) == 0 {
		return &llm.Response{Text: "done", FinishReason: "stop"}, nil
	}
	resp := f.responses[0]
	f.responses = f.responses[1:]
	return resp, nil
}

func writePlan(body string) *llm.Response {
	args, _ := json.Marshal(map[string]any{
		"path": "tgate-output/plan/sprint_1.md", "mode": "write", "content": body,
	})
	return &llm.Response{
		FinishReason: "tool_calls",
		ToolCalls: []llm.ToolCall{{
			ID: "c1", Type: "function",
			Function: llm.FunctionCall{Name: "write", Arguments: string(args)},
		}},
	}
}

func plannerTurn() *llm.Response {
	return &llm.Response{Text: "done", FinishReason: "stop"}
}

func plannerConfig(t *testing.T, root string) *config.Config {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, config.ProjectFileName), []byte("tech_stack: Go\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &config.Config{
		Project: config.Project{Root: root, TechStack: "Go", Spec: "SPEC.md"},
		Models: map[string]string{
			"architect": "fake-planner", "executor": "e", "reviewer": "r", "builder_b": "b",
		},
		Pipeline: config.Pipeline{ChunkSizeLines: 400, MaxGateAttempts: 1},
		LLM:      config.LLM{Endpoint: "http://127.0.0.1:1", StructuredOutput: "auto"},
		Output:   config.Output{Dir: "./tgate-output"},
	}
}

const planBody = "```tgate:plan\npaths = [\"main.go\"]\ncreate = [\"main.go\"]\nmodify = []\ndepends_on = []\nexit_criteria = [\"go build . succeeds\"]\n```\n\nCreate the entry point.\n"

func TestGenerateWritesValidatedSprintAndPlanRendered(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "SPEC.md"), []byte("Build a tiny CLI."), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := plannerConfig(t, root)
	f := &plannerFake{responses: []*llm.Response{writePlan(planBody), plannerTurn()}}
	results, err := Generate(context.Background(), cfg, f, PlanOptions{SprintCount: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || len(results[0].Manifest.Create) != 1 {
		t.Fatalf("results: %+v", results)
	}
	path := filepath.Join(root, "tgate-output", "plan", "sprint_1.md")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("Build a tiny CLI."))
	if results[0].SpecHash != hex.EncodeToString(sum[:]) {
		t.Fatalf("spec hash: %s", results[0].SpecHash)
	}

	fh, err := os.Open(filepath.Join(root, "tgate-output", "sprint_1", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	events, _, err := state.ScanTolerant(fh)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range events {
		if ev.Type != state.PlanRendered {
			continue
		}
		found = true
		var data struct {
			Path     string  `json:"path"`
			SpecHash string  `json:"spec_hash"`
			Gotchas  []int64 `json:"gotchas"`
			Trigger  string  `json:"trigger"`
		}
		if err := json.Unmarshal(ev.Data, &data); err != nil {
			t.Fatal(err)
		}
		if data.Path != "tgate-output/plan/sprint_1.md" || data.Trigger != "plan" {
			t.Fatalf("plan_rendered: %+v", data)
		}
		if ev.Role != "architect" {
			t.Fatalf("plan_rendered role = %q, want architect", ev.Role)
		}
	}
	if !found {
		t.Fatal("plan_rendered event missing")
	}
}

func TestGenerateRetriesInvalidManifestOnce(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "SPEC.md"), []byte("spec"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := plannerConfig(t, root)
	invalid := "```tgate:plan\npaths = [\"main.go\"]\nexit_criteria = []\n```\n"
	f := &plannerFake{responses: []*llm.Response{writePlan(invalid), plannerTurn(), writePlan(planBody), plannerTurn()}}
	if _, err := Generate(context.Background(), cfg, f, PlanOptions{SprintCount: 1}); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) < 3 {
		t.Fatalf("expected a regeneration, got %d calls", len(f.calls))
	}
	if !strings.Contains(f.calls[2].Messages[1].Content, "rejected") &&
		!strings.Contains(f.calls[3].Messages[1].Content, "rejected") {
		t.Fatal("regeneration prompt did not carry the validation error")
	}
}

func TestGenerateRejectsFutureDependency(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "SPEC.md"), []byte("spec"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := plannerConfig(t, root)
	bad := strings.Replace(planBody, "depends_on = []", "depends_on = [\"sprint_2\"]", 1)
	f := &plannerFake{responses: []*llm.Response{writePlan(bad), plannerTurn(), writePlan(bad), plannerTurn()}}
	if _, err := Generate(context.Background(), cfg, f, PlanOptions{SprintCount: 1}); err == nil || !strings.Contains(err.Error(), "earlier sprint") {
		t.Fatalf("got %v", err)
	}
}

func TestGenerateInjectsGotchas(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "SPEC.md"), []byte("Fix the goroutine leak in the worker."), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := plannerConfig(t, root)
	dbPath := filepath.Join(root, "gotchas.db")
	db, err := gotchas.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	id, _, err := db.Add(context.Background(), gotchas.Gotcha{
		TechStack: "Go", What: "Workers must cancel their context before shutdown", Why: "otherwise the goroutine leaks",
	})
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	cfg.Gotchas = config.Gotchas{Enabled: true, DB: dbPath, MaxPerPlan: 20}

	f := &plannerFake{responses: []*llm.Response{writePlan(planBody), plannerTurn()}}
	results, err := Generate(context.Background(), cfg, f, PlanOptions{SprintCount: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(results[0].Gotchas) != 1 || results[0].Gotchas[0] != id {
		t.Fatalf("gotcha ids: %+v", results[0].Gotchas)
	}
	if !strings.Contains(f.calls[0].Messages[1].Content, "Workers must cancel") {
		t.Fatal("gotcha was not injected into the planner prompt")
	}
}

func TestSprintFileActsAsSinglePhase(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sprint_1.md"), []byte(planBody), 0o644); err != nil {
		t.Fatal(err)
	}
	phases, err := DiscoverPhases(dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(phases) != 1 || phases[0].Phase != 1 {
		t.Fatalf("phases: %+v", phases)
	}
}
