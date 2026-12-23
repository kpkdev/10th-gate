package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"tgate/internal/config"
	"tgate/internal/findings"
	"tgate/internal/gotchas"
	"tgate/internal/history"
	"tgate/internal/llm"
	"tgate/internal/state"
)

// fakePipeline routes scripted responses by model and system-prompt role.
// It is a transport double: the pipeline sees the same llm.Requests it would
// send to llama.cpp.
type fakePipeline struct {
	exec        func(llm.Request) (*llm.Response, error)
	detect      func(llm.Request) (*llm.Response, error)
	adjud       func(llm.Request) (*llm.Response, error)
	build       func(llm.Request) (*llm.Response, error)
	builderA    func(llm.Request) (*llm.Response, error)
	confirm     func(llm.Request) (*llm.Response, error)
	captureText string
	calls       []llm.Request
}

// Complete is the small-model summarizer used by gotcha capture.
func (f *fakePipeline) Complete(ctx context.Context, req llm.Request) (*llm.Response, error) {
	f.calls = append(f.calls, req)
	if f.captureText == "" {
		return nil, errors.New("fake: no capture summary scripted")
	}
	return &llm.Response{Text: f.captureText}, nil
}

func (f *fakePipeline) Stream(ctx context.Context, req llm.Request) (*llm.Response, error) {
	f.calls = append(f.calls, req)
	var fn func(llm.Request) (*llm.Response, error)
	switch {
	case req.Model == "fake-exec":
		fn = f.exec
	case req.Model == "fake-builder-a":
		fn = f.builderA
	case req.Model == "fake-builder":
		fn = f.build
	case req.Model == "fake-reviewer":
		sys := ""
		if len(req.Messages) > 0 {
			sys = req.Messages[0].Content
		}
		switch {
		case strings.Contains(sys, "adjudication pass"):
			fn = f.adjud
		case strings.Contains(sys, "confirmation-scoped"):
			fn = f.confirm
		default:
			fn = f.detect
		}
	}
	if fn == nil {
		return nil, fmt.Errorf("fake: no script for model %s", req.Model)
	}
	return fn(req)
}

func testConfig(root string) *config.Config {
	_ = os.WriteFile(filepath.Join(root, config.ProjectFileName), []byte("tech_stack: Go\n"), 0o644)
	return &config.Config{
		Project: config.Project{Root: root, TechStack: "Go"},
		Models: map[string]string{
			"executor":  "fake-exec",
			"reviewer":  "fake-reviewer",
			"builder_a": "fake-builder-a",
			"builder_b": "fake-builder",
		},
		Review: config.Review{
			DetectionTempDefault: 0.8,
			DetectionSeed:        7,
			FailOn:               []string{"blocker", "major"},
			MaxFindings:          20,
		},
		Pipeline: config.Pipeline{
			Mode:            "precise",
			ChunkSizeLines:  100,
			MaxGateAttempts: 2,
		},
		Gates:  config.Gates{Compile: []string{"true"}, Test: []string{"true"}},
		LLM:    config.LLM{Endpoint: "http://127.0.0.1:1", StructuredOutput: "auto"},
		Output: config.Output{Dir: "./tgate-output"},
	}
}

func writePhase(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, "tgate-output", "plan")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	text := "```tgate:plan\npaths = [\"main.go\"]\nexit_criteria = [\"main.go builds\"]\n```\n\nImplement main.go.\n"
	if err := os.WriteFile(filepath.Join(dir, "sprint_1_phase_1.md"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func requireTrue(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("true"); err != nil {
		t.Skip("test gates need the `true` binary")
	}
}

func textResponse(text string) *llm.Response {
	return &llm.Response{Text: text, FinishReason: "stop"}
}

func jsonResponse(v any) *llm.Response {
	blob, _ := json.Marshal(v)
	return textResponse(string(blob))
}

func toolResponse(name string, args map[string]any) *llm.Response {
	blob, _ := json.Marshal(args)
	return &llm.Response{
		FinishReason: "tool_calls",
		ToolCalls: []llm.ToolCall{{
			ID: "call_1", Type: "function",
			Function: llm.FunctionCall{Name: name, Arguments: string(blob)},
		}},
	}
}

func detectionFinding(id string, severity string) map[string]any {
	return map[string]any{
		"areas_reviewed": []string{"lifecycle", "concurrency"},
		"findings": []map[string]any{{
			"id": id, "severity": severity, "confidence": "high",
			"location": "main.go:3", "claim": "main is empty",
			"evidence": "func main() {} does nothing",
		}},
	}
}

func readEvents(t *testing.T, root string) []state.Event {
	t.Helper()
	blob, err := os.ReadFile(filepath.Join(root, "tgate-output", "sprint_1", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	events, err := state.Scan(strings.NewReader(string(blob)))
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func eventTypes(events []state.Event) []state.EventType {
	out := make([]state.EventType, 0, len(events))
	for _, ev := range events {
		out = append(out, ev.Type)
	}
	return out
}

func hasEvent(events []state.Event, typ state.EventType) bool {
	for _, ev := range events {
		if ev.Type == typ {
			return true
		}
	}
	return false
}

func TestFindFixConfirmCycle(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)

	execCalls := 0
	builderCalls := 0
	artifactRe := regexp.MustCompile("Write the fix plan to `([^`]+)`")
	f := &fakePipeline{}
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCalls++
		if strings.Contains(req.Messages[1].Content, "Fix cycle attempt") {
			if execCalls == 3 {
				return toolResponse("edit", map[string]any{
					"path": "main.go",
					"old":  "func main() {}",
					"new":  "func main() { println(\"ok\") }",
				}), nil
			}
			return textResponse("fixed"), nil
		}
		if execCalls == 1 {
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write",
				"content": "package main\n\nfunc main() {}\n",
			}), nil
		}
		return textResponse("implemented"), nil
	}
	f.detect = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(detectionFinding("F1", "major")), nil
	}
	f.adjud = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(detectionFinding("F1", "major")), nil
	}
	f.build = func(req llm.Request) (*llm.Response, error) {
		builderCalls++
		if builderCalls == 1 {
			m := artifactRe.FindStringSubmatch(req.Messages[1].Content)
			if m == nil {
				return nil, errors.New("artifact path not in builder prompt")
			}
			return toolResponse("write", map[string]any{
				"path": m[1], "mode": "write",
				"content": "# Fix\n\nF1: make main do something.\n\nOLD: func main() {}\nNEW: func main() { println(\"ok\") }\n",
			}), nil
		}
		return textResponse("plan written"), nil
	}
	f.confirm = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(map[string]any{
			"confirmations": []map[string]any{{"finding_id": "F1", "status": "resolved"}},
			"new_findings":  []any{},
		}), nil
	}

	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}

	events := readEvents(t, root)
	if !hasEvent(events, state.SprintEnd) || !hasEvent(events, state.PhaseEnd) {
		t.Fatalf("sprint did not complete; events: %v", eventTypes(events))
	}
	if !hasEvent(events, state.FixPlan) || !hasEvent(events, state.Confirmation) {
		t.Fatalf("fix cycle missing events: %v", eventTypes(events))
	}
	d := state.Derive(events)
	if d.LastVerdict != "PASSED" || !d.SprintEnd {
		t.Fatalf("derived: %+v", d)
	}
	if d.Attempts != 1 {
		t.Fatalf("attempts: %d", d.Attempts)
	}
	blob, err := os.ReadFile(filepath.Join(root, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(blob), `println("ok")`) {
		t.Fatalf("fix not applied: %s", blob)
	}
	// Gate ran before the reviewer: no LLMStart with role reviewer precedes
	// the first gate_result.
	firstGate := -1
	firstReview := -1
	for i, ev := range events {
		if ev.Type == state.GateResult && firstGate < 0 {
			firstGate = i
		}
		if ev.Type == state.LLMStart && ev.Role == "reviewer" && firstReview < 0 {
			firstReview = i
		}
	}
	if firstGate < 0 || firstReview < 0 || firstGate > firstReview {
		t.Fatalf("review did not follow gates: gate=%d review=%d", firstGate, firstReview)
	}
}

func TestMalformedOutputIntervention(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)

	f := &fakePipeline{}
	execCall := 0
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		}
		return textResponse("done"), nil
	}
	f.detect = func(req llm.Request) (*llm.Response, error) {
		return textResponse("I looked at it and it seems fine."), nil
	}

	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	err = p.Run(context.Background())
	var iv *Intervention
	if !errors.As(err, &iv) || iv.Type != OutputMalformed {
		t.Fatalf("want OUTPUT_MALFORMED intervention, got %v", err)
	}
	events := readEvents(t, root)
	malformed := 0
	for _, ev := range events {
		if ev.Type == state.Findings && strings.Contains(string(ev.Data), `"kind":"malformed"`) {
			malformed++
		}
	}
	if malformed != 2 {
		t.Fatalf("want one regeneration (2 malformed attempts), got %d; events: %v", malformed, eventTypes(events))
	}
	if hasEvent(events, state.FixPlan) {
		t.Fatal("fix cycle ran after malformed output")
	}
	if len(f.calls) < 4 {
		t.Fatalf("expected detection retry calls, got %d", len(f.calls))
	}
}

func TestScopeCreepIntervention(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)

	f := &fakePipeline{}
	execCall := 0
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			return toolResponse("write", map[string]any{
				"path": "evil.go", "mode": "write", "content": "package main\n",
			}), nil
		}
		return textResponse("done"), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	err = p.Run(context.Background())
	var iv *Intervention
	if !errors.As(err, &iv) || iv.Type != ScopeCreep {
		t.Fatalf("want SCOPE_CREEP, got %v", err)
	}
	events := readEvents(t, root)
	if hasEvent(events, state.GateResult) {
		t.Fatal("gates ran despite a scope violation")
	}
}

func TestLineProtocolFallback(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)
	cfg.LLM.StructuredOutput = "line"

	f := &fakePipeline{}
	execCall := 0
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		}
		return textResponse("done"), nil
	}
	line := "AREAS: lifecycle\nFINDING: F1 | minor | high | main.go:3 | nit | empty main\n"
	f.detect = func(req llm.Request) (*llm.Response, error) { return textResponse(line), nil }
	f.adjud = func(req llm.Request) (*llm.Response, error) { return textResponse(line), nil }

	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, req := range f.calls {
		if req.Model == "fake-reviewer" && req.Schema != nil {
			t.Fatal("line mode still attached a schema")
		}
	}
	if d := state.Derive(readEvents(t, root)); d.LastVerdict != "PASSED" {
		t.Fatalf("minor should not block: %+v", d)
	}
}

func TestResumeMidExecutorFromLog(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)
	// A prior process died right after an executor write. Reconstruct those
	// events so resume must re-derive EXECUTING and finish the phase.
	dir := filepath.Join(root, "tgate-output", "sprint_1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"seq":1,"ts":"2026-01-01T00:00:00Z","type":"sprint_start","data":{"sprint":1}}`,
		`{"seq":2,"ts":"2026-01-01T00:00:01Z","type":"phase_start","phase":1,"data":{"file":"sprint_1_phase_1.md"}}`,
		`{"seq":3,"ts":"2026-01-01T00:00:02Z","type":"stage","phase":1,"data":{"from":"PLANNING","to":"EXECUTING","kind":"initial"}}`,
		`{"seq":4,"ts":"2026-01-01T00:00:03Z","type":"turn_start","phase":1,"role":"executor","data":{"turn":1}}`,
		`{"seq":5,"ts":"2026-01-01T00:00:04Z","type":"tool_call","phase":1,"role":"executor","data":{"tool":"write","args":{"path":"main.go"}}}`,
	}
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	f := &fakePipeline{}
	f.exec = func(req llm.Request) (*llm.Response, error) {
		if !strings.Contains(req.Messages[1].Content, "resume after an interruption") {
			return nil, errors.New("executor prompt did not carry the resume note")
		}
		return textResponse("already done"), nil
	}
	f.detect = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(map[string]any{"areas_reviewed": []string{"lifecycle"}, "findings": []any{}}), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	d := state.Derive(readEvents(t, root))
	if !d.SprintEnd || d.LastVerdict != "PASSED" {
		t.Fatalf("resume did not complete: %+v", d)
	}
}

func TestPauseAndResume(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)
	dir := filepath.Join(root, "tgate-output", "sprint_1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	// First run: the executor's first call returns a write, but a pause is
	// requested before the tool executes. The checkpoint must stop cleanly.
	pauseFile := filepath.Join(dir, "pause")
	execCall := 0
	f := &fakePipeline{}
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			if err := os.WriteFile(pauseFile, []byte("pause"), 0o644); err != nil {
				return nil, err
			}
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		}
		return textResponse("done"), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); !errors.Is(err, ErrPaused) {
		t.Fatalf("want ErrPaused, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "main.go")); !os.IsNotExist(err) {
		t.Fatal("tool ran despite the pause request")
	}
	if hasEvent(readEvents(t, root), state.GateResult) {
		t.Fatal("gates ran while paused")
	}

	// Resume: fresh scripts, same log. The phase re-enters EXECUTING.
	if err := ClearPause(dir); err != nil {
		t.Fatal(err)
	}
	execCall = 0
	f2 := &fakePipeline{}
	f2.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		}
		return textResponse("done"), nil
	}
	f2.detect = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(map[string]any{"areas_reviewed": []string{"lifecycle"}, "findings": []any{}}), nil
	}
	p2, err := NewWithChat(cfg, f2, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p2.Run(context.Background()); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if d := state.Derive(readEvents(t, root)); !d.SprintEnd {
		t.Fatalf("resume did not complete: %+v", d)
	}
}

func TestBudgetExhaustion(t *testing.T) {
	if _, err := exec.LookPath("false"); err != nil {
		t.Skip("test gates need the `false` binary")
	}
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)
	cfg.Gates = config.Gates{Compile: []string{"false"}, Test: []string{"false"}}

	execCalls := 0
	builderCalls := 0
	artifactRe := regexp.MustCompile("Write the fix plan to `([^`]+)`")
	f := &fakePipeline{}
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCalls++
		switch execCalls {
		case 1:
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		case 3, 5:
			return toolResponse("edit", map[string]any{
				"path": "main.go", "old": "func main() {}", "new": "func main() { /*fixed*/ }",
			}), nil
		default:
			return textResponse("done"), nil
		}
	}
	f.build = func(req llm.Request) (*llm.Response, error) {
		builderCalls++
		if builderCalls%2 == 1 {
			m := artifactRe.FindStringSubmatch(req.Messages[1].Content)
			if m == nil {
				return nil, errors.New("artifact path not in prompt")
			}
			return toolResponse("write", map[string]any{
				"path": m[1], "mode": "write", "content": "# Fix plan\n\nRewrite main.\n",
			}), nil
		}
		return textResponse("written"), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	err = p.Run(context.Background())
	var iv *Intervention
	if !errors.As(err, &iv) || iv.Type != GateFailExhausted {
		t.Fatalf("want GATE_FAIL_EXHAUSTED, got %v", err)
	}
	events := readEvents(t, root)
	fixes := 0
	exhausted := false
	for _, ev := range events {
		if ev.Type == state.Stage && strings.Contains(string(ev.Data), `"to":"FIX_B"`) {
			fixes++
		}
		if ev.Type == state.Stage && strings.Contains(string(ev.Data), `"to":"GATE_EXHAUSTED"`) {
			exhausted = true
		}
	}
	if fixes != 2 || !exhausted {
		t.Fatalf("fix cycles=%d exhausted=%v", fixes, exhausted)
	}
	if hasEvent(events, state.PhaseEnd) {
		t.Fatal("exhausted phase must not report phase_end")
	}
}

func TestLiveReviewTempOverride(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)
	cfg.Review.DetectionTempSchedule = []float64{0.8, 0.6}
	dir := filepath.Join(root, "tgate-output", "sprint_1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "turn_control.json"), []byte(`{"detection_temp":0.25}`), 0o644); err != nil {
		t.Fatal(err)
	}

	execCall := 0
	f := &fakePipeline{}
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		}
		return textResponse("done"), nil
	}
	f.detect = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(map[string]any{"areas_reviewed": []string{"lifecycle"}, "findings": []any{}}), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	events := readEvents(t, root)
	pendings := 0
	for _, ev := range events {
		if ev.Type == state.ReviewPending {
			pendings++
			if !strings.Contains(string(ev.Data), `"source":"live"`) {
				continue
			}
			if !strings.Contains(string(ev.Data), `"temp":0.25`) {
				t.Fatalf("live override temp wrong: %s", ev.Data)
			}
		}
		if ev.Type == state.LLMStart && ev.Role == "reviewer" {
			if !strings.Contains(string(ev.Data), `"temperature":0.25`) {
				t.Fatalf("detection used the wrong temp: %s", ev.Data)
			}
		}
	}
	if pendings != 2 {
		t.Fatalf("want base + updated review_pending, got %d", pendings)
	}
	if _, err := os.Stat(filepath.Join(dir, "turn_control.json")); !os.IsNotExist(err) {
		t.Fatal("turn_control.json was not consumed")
	}
}

func TestExecutorCallsConfiguredGateCommand(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)

	execCalls := 0
	f := &fakePipeline{}
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCalls++
		switch execCalls {
		case 1:
			return toolResponse("run_command", map[string]any{"program": "true", "args": []any{}}), nil
		case 2:
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		default:
			return textResponse("done"), nil
		}
	}
	f.detect = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(map[string]any{"areas_reviewed": []string{"lifecycle"}, "findings": []any{}}), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range readEvents(t, root) {
		if ev.Type == state.ToolResult && strings.Contains(string(ev.Data), `"tool":"run_command"`) {
			if !strings.Contains(string(ev.Data), `"ok":true`) || !strings.Contains(string(ev.Data), `"exit_code":0`) {
				t.Fatalf("gate command result: %s", ev.Data)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("executor never ran the configured gate command")
	}
}

func TestMultiplePhasesRunInOrder(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	second := "```tgate:plan\npaths = [\"a.go\"]\nexit_criteria = [\"a.go exists\"]\n```\n\nCreate a.go.\n"
	if err := os.WriteFile(filepath.Join(root, "tgate-output", "plan", "sprint_1_phase_2.md"), []byte(second), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(root)

	execCalls := 0
	f := &fakePipeline{}
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCalls++
		switch execCalls {
		case 1:
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		case 3:
			return toolResponse("write", map[string]any{
				"path": "a.go", "mode": "write", "content": "package main\n\nvar A = 1\n",
			}), nil
		default:
			return textResponse("done"), nil
		}
	}
	f.detect = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(map[string]any{"areas_reviewed": []string{"lifecycle"}, "findings": []any{}}), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	events := readEvents(t, root)
	phaseEnds := 0
	for _, ev := range events {
		if ev.Type == state.PhaseEnd {
			phaseEnds++
		}
	}
	if phaseEnds != 2 {
		t.Fatalf("want two phase_end events, got %d", phaseEnds)
	}
	if d := state.Derive(events); d.Phase != 2 || !d.SprintEnd {
		t.Fatalf("derived: %+v", d)
	}
	for _, name := range []string{"main.go", "a.go"} {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatalf("%s missing: %v", name, err)
		}
	}
}

func TestGotchaCapturedOnIntervention(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)
	dbPath := filepath.Join(root, "gotchas.db")
	cfg.Gotchas = config.Gotchas{Enabled: true, DB: dbPath, MaxPerPlan: 20, CaptureTimeoutSeconds: 5}

	execCall := 0
	f := &fakePipeline{}
	f.captureText = "WHAT: executors must not write outside the manifest\nWHY: scope creep hides unplanned source changes"
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			return toolResponse("write", map[string]any{
				"path": "evil.go", "mode": "write", "content": "package main\n",
			}), nil
		}
		return textResponse("done"), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	err = p.Run(context.Background())
	var iv *Intervention
	if !errors.As(err, &iv) || iv.Type != ScopeCreep {
		t.Fatalf("want SCOPE_CREEP, got %v", err)
	}
	events := readEvents(t, root)
	captured := false
	interventionID := float64(0)
	for _, ev := range events {
		if ev.Type == state.GotchaCaptured {
			captured = true
			if !strings.Contains(string(ev.Data), "\"what\"") {
				t.Fatalf("gotcha event: %s", ev.Data)
			}
		}
		if ev.Type == state.Intervention {
			var data map[string]any
			_ = json.Unmarshal(ev.Data, &data)
			if id, ok := data["gotcha_id"].(float64); ok {
				interventionID = id
			}
		}
	}
	if !captured || interventionID == 0 {
		t.Fatalf("capture missing: captured=%v id=%v", captured, interventionID)
	}
	db, err := gotchas.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if n, err := db.Count(context.Background(), "Go"); err != nil || n != 1 {
		t.Fatalf("gotcha count=%d err=%v", n, err)
	}
}

func TestPreflightSpecHashMismatchIntervenes(t *testing.T) {
	root := t.TempDir()
	writePhase(t, root)
	if err := os.WriteFile(filepath.Join(root, "SPEC.md"), []byte("current spec"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(root)
	cfg.Project.Spec = "SPEC.md"
	sprintDir := filepath.Join(root, "tgate-output", "sprint_1")
	if err := os.MkdirAll(sprintDir, 0o755); err != nil {
		t.Fatal(err)
	}
	log, err := state.Open(filepath.Join(sprintDir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(state.PlanRendered, 0, "", map[string]any{
		"path": "tgate-output/plan/sprint_1_phase_1.md", "spec_hash": "deadbeef", "trigger": "plan",
	}); err != nil {
		t.Fatal(err)
	}

	f := &fakePipeline{}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	err = p.Run(context.Background())
	var iv *Intervention
	if !errors.As(err, &iv) || iv.Type != PlanContradiction {
		t.Fatalf("want PLAN_CONTRADICTION, got %v", err)
	}
	if len(f.calls) != 0 {
		t.Fatal("a dirty preflight must stop before any model call")
	}
	events := readEvents(t, root)
	found := false
	for _, ev := range events {
		if ev.Type == state.PlanPreflightResult && strings.Contains(string(ev.Data), "spec changed since plan_rendered") {
			found = true
		}
	}
	if !found {
		t.Fatal("preflight problem not logged")
	}
}

func TestGotchaCapturedOnGateFailure(t *testing.T) {
	if _, err := exec.LookPath("false"); err != nil {
		t.Skip("needs the false binary")
	}
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)
	cfg.Gates = config.Gates{Compile: []string{"false"}, Test: []string{"false"}}
	cfg.Pipeline.MaxGateAttempts = 0
	dbPath := filepath.Join(root, "gotchas.db")
	cfg.Gotchas = config.Gotchas{Enabled: true, DB: dbPath, MaxPerPlan: 20, CaptureTimeoutSeconds: 5}

	execCall := 0
	f := &fakePipeline{}
	f.captureText = "WHAT: compile failures must be fixed before review\nWHY: a reviewer cannot judge a binary that does not build"
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		}
		return textResponse("done"), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	err = p.Run(context.Background())
	var iv *Intervention
	if !errors.As(err, &iv) || iv.Type != GateFailExhausted {
		t.Fatalf("want GATE_FAIL_EXHAUSTED, got %v", err)
	}
	captured := false
	for _, ev := range readEvents(t, root) {
		if ev.Type == state.GotchaCaptured && strings.Contains(string(ev.Data), "gate:compile") {
			captured = true
		}
	}
	if !captured {
		t.Fatal("gate failure did not produce a gotcha_captured event")
	}
	db, err := gotchas.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if n, err := db.Count(context.Background(), "Go"); err != nil || n != 1 {
		t.Fatalf("gotcha count=%d err=%v", n, err)
	}
}

const sprintPlan = "```tgate:plan\npaths = [\"main.go\"]\ncreate = [\"main.go\"]\nmodify = []\ndepends_on = []\nexit_criteria = [\"go build . succeeds\"]\n```\n\nCreate main.go.\n"

func writeSprintFile(t *testing.T, root, name, body string) {
	t.Helper()
	dir := filepath.Join(root, "tgate-output", "plan")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBuilderAGeneratesPhasePlan(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writeSprintFile(t, root, "sprint_1.md", sprintPlan)
	cfg := testConfig(root)

	builderCalls := 0
	f := &fakePipeline{}
	f.builderA = func(req llm.Request) (*llm.Response, error) {
		builderCalls++
		if builderCalls == 1 {
			phase := sprintPlan
			gap := `{"areas_reviewed":["source reality"],"findings":[]}`
			return &llm.Response{FinishReason: "tool_calls", ToolCalls: []llm.ToolCall{
				writeCall("w1", "tgate-output/plan/sprint_1_phase_1.md", phase),
				writeCall("w2", "tgate-output/plan/sprint_1_phase_1.gaps.json", gap),
			}}, nil
		}
		return textResponse("plan written"), nil
	}
	execCall := 0
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		}
		return textResponse("done"), nil
	}
	f.detect = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(map[string]any{"areas_reviewed": []string{"lifecycle"}, "findings": []any{}}), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	events := readEvents(t, root)
	if !hasEvent(events, state.Stage) {
		t.Fatal("no stage events")
	}
	builderStage := false
	planRendered := false
	for _, ev := range events {
		if ev.Type == state.Stage && strings.Contains(string(ev.Data), `"to":"BUILD_PLAN_A"`) {
			builderStage = true
		}
		if ev.Type == state.PlanRendered && strings.Contains(string(ev.Data), `"trigger":"builder_a"`) {
			planRendered = true
		}
	}
	if !builderStage || !planRendered {
		t.Fatalf("builder stage=%v plan_rendered=%v", builderStage, planRendered)
	}
	if _, err := os.Stat(filepath.Join(root, "tgate-output", "plan", "sprint_1_phase_1.md")); err != nil {
		t.Fatalf("phase plan missing: %v", err)
	}
	if d := state.Derive(events); !d.SprintEnd || d.LastVerdict != "PASSED" {
		t.Fatalf("derived: %+v", d)
	}
}

func writeCall(id, path, content string) llm.ToolCall {
	args, _ := json.Marshal(map[string]any{"path": path, "mode": "write", "content": content})
	return llm.ToolCall{ID: id, Type: "function", Function: llm.FunctionCall{Name: "write", Arguments: string(args)}}
}

func TestBuilderAPlanGapMarksDownstreamDirty(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writeSprintFile(t, root, "sprint_1.md", sprintPlan)
	writeSprintFile(t, root, "sprint_2.md", strings.Replace(sprintPlan, "depends_on = []", "depends_on = [\"sprint_1\"]", 1))
	cfg := testConfig(root)

	builderCalls := 0
	f := &fakePipeline{}
	f.builderA = func(req llm.Request) (*llm.Response, error) {
		builderCalls++
		if builderCalls == 1 {
			gap := `{"areas_reviewed":["source reality"],"findings":[{"type":"plan_gap","id":"F1","severity":"major","confidence":"high","location":"sprint_1.md:1","claim":"sprint 1 assumes a missing package","evidence":"the package is not in the tree"}]}`
			return &llm.Response{FinishReason: "tool_calls", ToolCalls: []llm.ToolCall{
				writeCall("w1", "tgate-output/plan/sprint_1_phase_1.md", sprintPlan),
				writeCall("w2", "tgate-output/plan/sprint_1_phase_1.gaps.json", gap),
			}}, nil
		}
		return textResponse("plan written"), nil
	}
	execCall := 0
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		}
		return textResponse("done"), nil
	}
	f.detect = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(map[string]any{"areas_reviewed": []string{"lifecycle"}, "findings": []any{}}), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(filepath.Join(root, "tgate-output", "sprint_2", "events.jsonl"))
	if err != nil {
		t.Fatalf("downstream log missing: %v", err)
	}
	if !strings.Contains(string(blob), `"type":"mark_dirty"`) || !strings.Contains(string(blob), "plan_gap") {
		t.Fatalf("downstream was not marked dirty:\n%s", blob)
	}
}

func TestFastModeSkipsBuilderA(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writeSprintFile(t, root, "sprint_1.md", sprintPlan)
	cfg := testConfig(root)
	cfg.Pipeline.Mode = "fast"

	execCall := 0
	f := &fakePipeline{}
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		}
		return textResponse("done"), nil
	}
	f.detect = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(map[string]any{"areas_reviewed": []string{"lifecycle"}, "findings": []any{}}), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, ev := range readEvents(t, root) {
		if ev.Type == state.Stage && strings.Contains(string(ev.Data), `"to":"BUILD_PLAN_A"`) {
			t.Fatal("fast mode ran Builder A")
		}
	}
}

func TestLoopDetectionOnRepeatedGateFailure(t *testing.T) {
	if _, err := exec.LookPath("ls"); err != nil {
		t.Skip("needs ls for a constant failing gate")
	}
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)
	// A constant non-empty failure tail (no shell): ls on a missing path.
	cfg.Gates = config.Gates{Compile: []string{"ls", "/definitely/not/here-tgate"}, Test: []string{"true"}}

	execCalls := 0
	builderCalls := 0
	artifactRe := regexp.MustCompile("Write the fix plan to `([^`]+)`")
	f := &fakePipeline{}
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCalls++
		switch execCalls {
		case 1:
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		case 3:
			return toolResponse("edit", map[string]any{
				"path": "main.go", "old": "func main() {}", "new": "func main() { /*x*/ }",
			}), nil
		default:
			return textResponse("done"), nil
		}
	}
	f.build = func(req llm.Request) (*llm.Response, error) {
		builderCalls++
		if builderCalls%2 == 1 {
			m := artifactRe.FindStringSubmatch(req.Messages[1].Content)
			if m == nil {
				return nil, errors.New("artifact path missing")
			}
			return toolResponse("write", map[string]any{
				"path": m[1], "mode": "write", "content": "# Fix\n",
			}), nil
		}
		return textResponse("ok"), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	err = p.Run(context.Background())
	var iv *Intervention
	if !errors.As(err, &iv) || iv.Type != LoopDetected {
		t.Fatalf("want LOOP_DETECTED, got %v", err)
	}
}

func TestDecisionAbortStopsBeforeModelCall(t *testing.T) {
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)
	sprintDir := filepath.Join(root, "tgate-output", "sprint_1")
	if err := os.MkdirAll(sprintDir, 0o755); err != nil {
		t.Fatal(err)
	}
	log, err := state.Open(filepath.Join(sprintDir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(state.SprintStart, 0, "", map[string]any{"sprint": 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(state.PhaseStart, 1, "", map[string]any{"file": "sprint_1_phase_1.md"}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(state.Stage, 1, "", state.StageData{From: "GATE_SOFT", To: "GATE_EXHAUSTED"}); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(state.Intervention, 1, "", map[string]any{"type": GateFailExhausted, "summary": "budget"}); err != nil {
		t.Fatal(err)
	}
	if err := WriteDecision(sprintDir, Decision{Decision: "abort", Note: "stop"}); err != nil {
		t.Fatal(err)
	}
	f := &fakePipeline{}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	err = p.Run(context.Background())
	if !errors.Is(err, ErrDecisionAbort) {
		t.Fatalf("want ErrDecisionAbort, got %v", err)
	}
	if len(f.calls) != 0 {
		t.Fatal("abort decision reached a model")
	}
	if _, err := os.Stat(filepath.Join(sprintDir, "decision.json")); !os.IsNotExist(err) {
		t.Fatal("decision.json was not consumed")
	}
}

func TestDecisionAcceptAppliesReplanProposal(t *testing.T) {
	root := t.TempDir()
	writeSprintFile(t, root, "sprint_1.md", sprintPlan)
	proposal := strings.Replace(sprintPlan, "Create main.go.", "Create main.go with the accepted replan.", 1)
	writeSprintFile(t, root, "sprint_1.replan.md", proposal)
	cfg := testConfig(root)
	sprintDir := filepath.Join(root, "tgate-output", "sprint_1")
	if err := os.MkdirAll(sprintDir, 0o755); err != nil {
		t.Fatal(err)
	}
	log, err := state.Open(filepath.Join(sprintDir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := log.Append(state.Intervention, 1, "", map[string]any{
		"type": PlanContradiction, "proposal": "tgate-output/plan/sprint_1.replan.md",
	}); err != nil {
		t.Fatal(err)
	}
	if err := WriteDecision(sprintDir, Decision{Decision: "accept", Note: "approved"}); err != nil {
		t.Fatal(err)
	}
	p, err := NewWithChat(cfg, &fakePipeline{}, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	p.log = log
	d := &state.DerivedState{Stage: string(PlanContradiction)}
	if err := p.applyDecision(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(filepath.Join(root, "tgate-output", "plan", "sprint_1.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(blob), "accepted replan") {
		t.Fatalf("proposal not applied:\n%s", blob)
	}
	if d.Stage != string(Planning) || d.Attempts != 0 {
		t.Fatalf("derived after accept: %+v", d)
	}
}

func TestDetectionEnsembleUnionsAndDedupes(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)
	cfg.Review.DetectionSamples = 2
	cfg.Review.DetectionSeed = 42

	execCall := 0
	f := &fakePipeline{}
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		}
		return textResponse("done"), nil
	}
	f.adjud = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(map[string]any{
			"areas_reviewed": []string{"lifecycle"},
			"findings": []map[string]any{
				{"id": "F1", "severity": "minor", "confidence": "high", "location": "main.go:3", "claim": "main is empty", "evidence": "func main() {}"},
			},
		}), nil
	}
	detectCall := 0
	f.detect = func(req llm.Request) (*llm.Response, error) {
		detectCall++
		if detectCall == 1 {
			return jsonResponse(detectionFinding("F1", "minor")), nil
		}
		review := detectionFinding("F1", "minor")
		review["findings"] = append(review["findings"].([]map[string]any), map[string]any{
			"id": "F2", "severity": "minor", "confidence": "high",
			"location": "main.go:4", "claim": "second defect", "evidence": "line 4",
		})
		return jsonResponse(review), nil
	}
	f.adjud = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(map[string]any{
			"areas_reviewed": []string{"lifecycle"},
			"findings": []map[string]any{
				{"id": "F1", "severity": "minor", "confidence": "high", "location": "main.go:3", "claim": "main is empty", "evidence": "func main() {} does nothing"},
				{"id": "F2", "severity": "minor", "confidence": "high", "location": "main.go:4", "claim": "second defect", "evidence": "line 4"},
			},
		}), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	events := readEvents(t, root)
	unionCount := -1
	samples := 0
	for _, ev := range events {
		if ev.Type != state.Findings {
			continue
		}
		var data struct {
			Kind    string `json:"kind"`
			Samples int    `json:"samples"`
			Count   int    `json:"count"`
		}
		_ = json.Unmarshal(ev.Data, &data)
		if data.Kind == "candidate_union" {
			unionCount = data.Count
			samples = data.Samples
		}
	}
	if unionCount != 2 || samples != 2 {
		t.Fatalf("union=%d samples=%d", unionCount, samples)
	}
	for _, ev := range events {
		if ev.Type != state.Metrics {
			continue
		}
		var m struct {
			DetectionPasses int `json:"detection_passes"`
			Candidates      int `json:"candidates"`
		}
		_ = json.Unmarshal(ev.Data, &m)
		if m.DetectionPasses != 1 || m.Candidates != 2 {
			t.Fatalf("metrics: %+v", m)
		}
	}
}

func TestDedupeSameLocationKeepsStrongest(t *testing.T) {
	in := []findings.Finding{
		{ID: "F1", Severity: "minor", Location: "a.kt:3", Claim: "one"},
		{ID: "F2", Severity: "major", Location: "a.kt:3", Claim: "one, stronger"},
		{ID: "F3", Severity: "major", Location: "a.kt:4", Claim: "two"},
	}
	out := dedupeSameLocation(in)
	if len(out) != 2 {
		t.Fatalf("want 2, got %+v", out)
	}
	if out[0].ID != "F2" || out[1].ID != "F3" {
		t.Fatalf("unexpected survivors: %+v", out)
	}
}

func TestReviewSchemaPegErrorFallsBackToLineProtocol(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)
	cfg.LLM.MaxTokens = 0
	f := &fakePipeline{}
	execCall := 0
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		}
		return textResponse("done"), nil
	}
	f.adjud = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(map[string]any{
			"areas_reviewed": []string{"lifecycle"},
			"findings": []map[string]any{
				{"id": "F1", "severity": "minor", "confidence": "high", "location": "main.go:3", "claim": "main is empty", "evidence": "func main() {}"},
			},
		}), nil
	}
	detectCall := 0
	f.detect = func(req llm.Request) (*llm.Response, error) {
		detectCall++
		if detectCall == 1 {
			return nil, errors.New("llm: endpoint stream error: The model produced output that does not match the expected peg-native format")
		}
		return textResponse("AREAS: lifecycle\nFINDING: F1 | minor | high | main.go:3 | main is empty | func main() {}\n"), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if detectCall != 2 {
		t.Fatalf("detection calls = %d, want 2", detectCall)
	}
	events := readEvents(t, root)
	foundFallback := false
	for _, ev := range events {
		if ev.Type == state.Findings && strings.Contains(string(ev.Data), `"kind":"schema_fallback"`) {
			foundFallback = true
		}
		if ev.Type == state.Intervention {
			t.Fatalf("unexpected intervention: %s", ev.Data)
		}
	}
	if !foundFallback {
		t.Fatal("schema_fallback event missing")
	}
}

func TestSteerSidecarIsConsumedAndInjected(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	sprintDir := filepath.Join(root, "tgate-output", "sprint_1")
	if err := os.MkdirAll(sprintDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sprintDir, "steer.json"), []byte(`{"message":"prefer the small patch"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(root)
	f := &fakePipeline{}
	seen := false
	execCall := 0
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			for _, m := range req.Messages {
				if strings.Contains(m.Content, "HUMAN STEER: prefer the small patch") {
					seen = true
				}
			}
			return toolResponse("write", map[string]any{"path": "main.go", "mode": "write", "content": "package main\n"}), nil
		}
		return textResponse("done"), nil
	}
	f.detect = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(map[string]any{"areas_reviewed": []string{"x"}, "findings": []map[string]any{}}), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !seen {
		t.Fatal("steer message did not reach the executor")
	}
	events := readEvents(t, root)
	found := false
	for _, ev := range events {
		if ev.Type == state.Steer {
			found = true
		}
	}
	if !found {
		t.Fatal("steer event missing")
	}
}

func TestModelRouterUsesPerRoleEndpoint(t *testing.T) {
	cfg := &config.Config{
		Models: map[string]string{
			"architect": "deepseek-v4.1-flash",
			"builder_a": "qwen38", "builder_b": "qwen38",
			"executor": "qwen36-coder-q5", "reviewer": "qwen36-coder-q5",
		},
		LLM:            config.LLM{Endpoint: "http://local/v1"},
		ModelEndpoints: map[string]string{"architect": "https://api.deepseek.com/v1"},
	}
	router, err := modelRouter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	architect, ok := router.Clients["architect"].(*llm.Client)
	if !ok || architect.Endpoint != "https://api.deepseek.com/v1" {
		t.Fatalf("architect client = %#v", router.Clients["architect"])
	}
	exec, ok := router.Clients["executor"].(*llm.Client)
	if !ok || exec.Endpoint != "http://local/v1" {
		t.Fatalf("executor client = %#v", router.Clients["executor"])
	}
}

func gitInit(t *testing.T, root string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("needs git")
	}
	for _, args := range [][]string{
		{"init", "-q"}, {"config", "user.email", "t@t"}, {"config", "user.name", "t"},
		{"add", "-A"}, {"commit", "-qm", "init"},
	} {
		c := exec.Command("git", append([]string{"-C", root}, args...)...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// A change that arrives on disk without a write/edit tool call (the
// run_command/build-tool side-effect channel) must still trip the scope
// check, because the check unions the executor's tool records with the
// work tree's actual git status.
func TestScopeCheckCatchesGitSideEffect(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	gitInit(t, root)
	cfg := testConfig(root)

	f := &fakePipeline{}
	execCall := 0
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			// In-manifest write via the tool...
			resp := toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			})
			// ...plus a stray file "written by a build tool" (no tool record).
			if err := os.WriteFile(filepath.Join(root, "stray.go"), []byte("package main\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			return resp, nil
		}
		return textResponse("done"), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	err = p.Run(context.Background())
	var iv *Intervention
	if !errors.As(err, &iv) || iv.Type != ScopeCreep {
		t.Fatalf("want SCOPE_CREEP for the git-detected stray file, got %v", err)
	}
	for _, ev := range readEvents(t, root) {
		if ev.Type == state.ScopeCheck {
			if !strings.Contains(string(ev.Data), "stray.go") {
				t.Fatalf("scope_check event should name stray.go: %s", ev.Data)
			}
		}
	}
}

// A refused write (sandbox rejection) changed nothing and must not be
// reported as scope creep.
func TestScopeCheckIgnoresRefusedWrites(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)

	f := &fakePipeline{}
	execCall := 0
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		switch execCall {
		case 1:
			return toolResponse("write", map[string]any{
				"path": "../evil.go", "mode": "write", "content": "package main\n",
			}), nil
		case 2:
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		default:
			return textResponse("done"), nil
		}
	}
	f.detect = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(map[string]any{"areas_reviewed": []string{"lifecycle"}, "findings": []any{}}), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("refused write must not stop the sprint: %v", err)
	}
	for _, ev := range readEvents(t, root) {
		if ev.Type == state.ScopeCheck && strings.Contains(string(ev.Data), "evil.go") {
			t.Fatalf("refused write leaked into scope check: %s", ev.Data)
		}
	}
}

// A crash between enter(REVIEWING -> NEXT_PHASE) and phase_end must resume
// into the NextPhase case and close the phase, not die on "unknown stage".
func TestResumeAtNextPhaseClosesPhase(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "tgate-output", "sprint_1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"seq":1,"ts":"2026-01-01T00:00:00Z","type":"sprint_start","data":{"sprint":1}}`,
		`{"seq":2,"ts":"2026-01-01T00:00:01Z","type":"phase_start","phase":1,"data":{"file":"sprint_1_phase_1.md"}}`,
		`{"seq":3,"ts":"2026-01-01T00:00:02Z","type":"stage","phase":1,"data":{"from":"PLANNING","to":"EXECUTING","kind":"initial"}}`,
		`{"seq":4,"ts":"2026-01-01T00:00:03Z","type":"stage","phase":1,"data":{"from":"EXECUTING","to":"GATE_SOFT","kind":"initial"}}`,
		`{"seq":5,"ts":"2026-01-01T00:00:04Z","type":"gate_result","phase":1,"data":{"name":"compile","exit_code":0,"passed":true}}`,
		`{"seq":6,"ts":"2026-01-01T00:00:05Z","type":"gate_result","phase":1,"data":{"name":"test","exit_code":0,"passed":true}}`,
		`{"seq":7,"ts":"2026-01-01T00:00:06Z","type":"stage","phase":1,"data":{"from":"GATE_SOFT","to":"REVIEWING","kind":"initial"}}`,
		`{"seq":8,"ts":"2026-01-01T00:00:07Z","type":"verdict","phase":1,"data":{"result":"PASSED","stage":"review"}}`,
		`{"seq":9,"ts":"2026-01-01T00:00:08Z","type":"stage","phase":1,"data":{"from":"REVIEWING","to":"NEXT_PHASE","kind":"passed"}}`,
	}
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := NewWithChat(cfg, &fakePipeline{}, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatalf("resume at NEXT_PHASE failed: %v", err)
	}
	events := readEvents(t, root)
	if !hasEvent(events, state.PhaseEnd) || !hasEvent(events, state.SprintEnd) {
		t.Fatal("phase_end/sprint_end not appended after NEXT_PHASE resume")
	}
}

// With [history] enabled, a completed sprint writes one row to the global
// history DB (best-effort, but recorded), and an exhausted budget records a
// failed outcome.
func TestHistoryRecordedOnSprintEnd(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)
	dbPath := filepath.Join(root, "history.db")
	cfg.History = config.History{Enabled: true, DB: dbPath}

	f := &fakePipeline{}
	execCall := 0
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		}
		return textResponse("done"), nil
	}
	f.detect = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(map[string]any{"areas_reviewed": []string{"lifecycle"}, "findings": []any{}}), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	db, err := history.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	entries, err := db.List(context.Background(), 10)
	if err != nil || len(entries) != 1 {
		t.Fatalf("history entries: %v %v", entries, err)
	}
	e := entries[0]
	if !e.Passed || e.Outcome != "passed" || e.Sprint != 1 || e.Phases != 1 || e.Events == 0 {
		t.Fatalf("entry: %+v", e)
	}
	resolvedRoot, _ := filepath.EvalSymlinks(root)
	if e.TechStack != "Go" || e.ProjectRoot != resolvedRoot || e.Models["executor"] != "fake-exec" {
		t.Fatalf("entry context: %+v", e)
	}
	if len(e.Verdicts) != 1 || e.Verdicts[0] != "PASSED" || len(e.PhaseMetrics) != 1 {
		t.Fatalf("verdicts/metrics: %+v", e)
	}
}

func TestHistoryRecordedOnTerminalIntervention(t *testing.T) {
	if _, err := exec.LookPath("ls"); err != nil {
		t.Skip("needs ls")
	}
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root)
	cfg.Gates = config.Gates{Compile: []string{"ls", "/definitely/not/here-tgate"}, Test: []string{"true"}}
	cfg.Pipeline.MaxGateAttempts = 0
	dbPath := filepath.Join(root, "history.db")
	cfg.History = config.History{Enabled: true, DB: dbPath}

	f := &fakePipeline{}
	execCall := 0
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		}
		return textResponse("done"), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	err = p.Run(context.Background())
	var iv *Intervention
	if !errors.As(err, &iv) || iv.Type != GateFailExhausted {
		t.Fatalf("want GATE_FAIL_EXHAUSTED, got %v", err)
	}
	db, err := history.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	entries, err := db.List(context.Background(), 10)
	if err != nil || len(entries) != 1 {
		t.Fatalf("history entries: %v %v", entries, err)
	}
	if entries[0].Passed || entries[0].Outcome != GateFailExhausted || entries[0].GateFailures == 0 {
		t.Fatalf("entry: %+v", entries[0])
	}
}

// Disabled history writes nothing.
func TestHistoryDisabledByDefault(t *testing.T) {
	requireTrue(t)
	root := t.TempDir()
	writePhase(t, root)
	cfg := testConfig(root) // History.Enabled is false in the zero value
	f := &fakePipeline{}
	execCall := 0
	f.exec = func(req llm.Request) (*llm.Response, error) {
		execCall++
		if execCall == 1 {
			return toolResponse("write", map[string]any{
				"path": "main.go", "mode": "write", "content": "package main\n\nfunc main() {}\n",
			}), nil
		}
		return textResponse("done"), nil
	}
	f.detect = func(req llm.Request) (*llm.Response, error) {
		return jsonResponse(map[string]any{"areas_reviewed": []string{"lifecycle"}, "findings": []any{}}), nil
	}
	p, err := NewWithChat(cfg, f, Options{Sprint: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "history.db")); !os.IsNotExist(err) {
		t.Fatalf("history.db written despite disabled config: %v", err)
	}
}
