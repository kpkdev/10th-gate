package planning

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tgate/internal/config"
	"tgate/internal/llm"
	"tgate/internal/state"
)

const replanOriginal = "```tgate:plan\npaths = [\"main.go\"]\ncreate = [\"main.go\"]\nmodify = []\ndepends_on = []\nexit_criteria = [\"go build . succeeds\"]\n```\n\nOriginal prose.\n"

type replanFake struct {
	body  string
	calls int
}

func (f *replanFake) Stream(ctx context.Context, req llm.Request) (*llm.Response, error) {
	f.calls++
	if f.calls%2 == 1 {
		const marker = "Write the revised sprint file to `"
		prompt := req.Messages[1].Content
		i := strings.Index(prompt, marker)
		if i < 0 {
			return nil, os.ErrInvalid
		}
		rest := prompt[i+len(marker):]
		j := strings.Index(rest, "`")
		if j < 0 {
			return nil, os.ErrInvalid
		}
		path := rest[:j]
		args, _ := json.Marshal(map[string]any{"path": path, "mode": "write", "content": f.body})
		return &llm.Response{FinishReason: "tool_calls", ToolCalls: []llm.ToolCall{{
			ID: "c1", Type: "function", Function: llm.FunctionCall{Name: "write", Arguments: string(args)},
		}}}, nil
	}
	return &llm.Response{Text: "written", FinishReason: "stop"}, nil
}

func replanConfig(t *testing.T, root string) *config.Config {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "SPEC.md"), []byte("spec intent"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, config.ProjectFileName), []byte("tech_stack: Go\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &config.Config{
		Project: config.Project{Root: root, TechStack: "Go", Spec: "SPEC.md"},
		Models: map[string]string{
			"architect": "fake-planner", "executor": "e", "reviewer": "r", "builder_a": "a", "builder_b": "b",
		},
		Pipeline: config.Pipeline{ChunkSizeLines: 400},
		LLM:      config.LLM{Endpoint: "http://127.0.0.1:1"},
		Output:   config.Output{Dir: "./tgate-output"},
	}
}

func TestReplanAppliesAdvisoryDeltaAndClearsDirty(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "tgate-output", "plan")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sprint_1.md"), []byte(replanOriginal), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := replanConfig(t, root)
	sprintLog, err := state.Open(filepath.Join(root, "tgate-output", "sprint_1", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sprintLog.Append(state.MarkDirty, 0, "", map[string]any{"source": "sprint_0", "reason": "test"}); err != nil {
		t.Fatal(err)
	}

	body := strings.Replace(replanOriginal, `paths = ["main.go"]`, `paths = ["main.go", "extra.go"]`, 1)
	body = strings.Replace(body, `create = ["main.go"]`, `create = ["main.go", "extra.go"]`, 1)
	f := &replanFake{body: body}
	res, err := Replan(context.Background(), cfg, f, ReplanOptions{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if res.BindingChanged {
		t.Fatal("advisory delta misclassified as binding")
	}
	blob, err := os.ReadFile(filepath.Join(dir, "sprint_1.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(blob), "extra.go") || strings.Contains(string(blob), "Original prose") == false {
		t.Fatalf("target not replaced:\n%s", blob)
	}
	if len(res.Delta.PathsAdded) != 1 {
		t.Fatalf("delta: %+v", res.Delta)
	}
	dirty, err := Dirty(filepath.Join(root, "tgate-output"), dir)
	if err != nil {
		t.Fatal(err)
	}
	if dirty["sprint_1"].Dirty {
		t.Fatal("replan did not clear the dirty state")
	}
	events, _, err := state.ScanTolerant(mustOpen(t, filepath.Join(root, "tgate-output", "sprint_1", "events.jsonl")))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range events {
		if ev.Type == state.PlanRendered && strings.Contains(string(ev.Data), `"trigger":"replan"`) {
			found = true
		}
	}
	if !found {
		t.Fatal("replan plan_rendered event missing")
	}
}

func TestReplanBindingDeltaIsProposalOnly(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "tgate-output", "plan")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sprint_1.md"), []byte(replanOriginal), 0o644); err != nil {
		t.Fatal(err)
	}
	dep := strings.Replace(replanOriginal, "depends_on = []", "depends_on = [\"sprint_1\"]", 1)
	if err := os.WriteFile(filepath.Join(dir, "sprint_2.md"), []byte(dep), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := replanConfig(t, root)
	body := strings.Replace(replanOriginal, "go build . succeeds", "go test ./... passes", 1)
	f := &replanFake{body: body}
	res, err := Replan(context.Background(), cfg, f, ReplanOptions{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !res.BindingChanged {
		t.Fatal("binding delta not detected")
	}
	blob, _ := os.ReadFile(filepath.Join(dir, "sprint_1.md"))
	if string(blob) != replanOriginal {
		t.Fatal("binding proposal overwrote the sprint file")
	}
	proposal, err := os.ReadFile(filepath.Join(dir, "sprint_1.replan.md"))
	if err != nil || !strings.Contains(string(proposal), "go test ./... passes") {
		t.Fatalf("proposal: %v %s", err, proposal)
	}
	events, _, _ := state.ScanTolerant(mustOpen(t, filepath.Join(root, "tgate-output", "sprint_1", "events.jsonl")))
	hasIntervention := false
	for _, ev := range events {
		if ev.Type == state.Intervention && strings.Contains(string(ev.Data), "PLAN_CONTRADICTION") {
			hasIntervention = true
		}
	}
	if !hasIntervention {
		t.Fatal("binding delta did not log PLAN_CONTRADICTION")
	}
	down, _, _ := state.ScanTolerant(mustOpen(t, filepath.Join(root, "tgate-output", "sprint_2", "events.jsonl")))
	if len(down) == 0 || !strings.Contains(string(down[len(down)-1].Data), "binding") {
		t.Fatal("downstream sprint not marked dirty")
	}
}

func mustOpen(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// Replan must resolve the tech stack from 10th-gate-project.md (the loader's
// source of truth), not from the legacy [project] tech_stack TOML field, and
// fail loudly when it is absent with gotchas enabled.
func TestReplanRequiresProjectFileForGotchas(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "tgate-output", "plan")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sprint_1.md"), []byte(replanOriginal), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "SPEC.md"), []byte("spec intent"), 0o644); err != nil {
		t.Fatal(err)
	}
	// No 10th-gate-project.md written.
	cfg := &config.Config{
		Project:  config.Project{Root: root, TechStack: "Go", Spec: "SPEC.md"}, // legacy field only
		Models:   map[string]string{"architect": "fake-planner"},
		Pipeline: config.Pipeline{ChunkSizeLines: 400},
		LLM:      config.LLM{Endpoint: "http://127.0.0.1:1"},
		Output:   config.Output{Dir: "./tgate-output"},
		Gotchas:  config.Gotchas{Enabled: true, DB: filepath.Join(root, "gotchas.db")},
	}
	_, err := Replan(context.Background(), cfg, &replanFake{}, ReplanOptions{Sprint: 1})
	if err == nil || !strings.Contains(err.Error(), config.ProjectFileName) {
		t.Fatalf("want project-file error, got %v", err)
	}
}
