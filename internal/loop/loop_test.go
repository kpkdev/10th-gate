package loop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tgate/internal/llm"
	"tgate/internal/state"
	"tgate/internal/tools"
)

type fakeModel struct {
	responses []*llm.Response
	calls     []llm.Request
}

func (f *fakeModel) Stream(ctx context.Context, req llm.Request) (*llm.Response, error) {
	f.calls = append(f.calls, req)
	if len(f.responses) == 0 {
		return nil, errors.New("fake: no scripted response left")
	}
	resp := f.responses[0]
	f.responses = f.responses[1:]
	return resp, nil
}

func newLoop(t *testing.T, model llm.Streamer, root string) (*Loop, *state.Log, string) {
	t.Helper()
	path := filepath.Join(root, "events.jsonl")
	log, err := state.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	sb, err := tools.NewSandbox(root, true)
	if err != nil {
		t.Fatal(err)
	}
	lp := &Loop{
		Client: model,
		Log:    log,
		Role:   "executor",
		Model:  "fake",
		Tools: []tools.Tool{
			tools.WriteTool{Sandbox: sb, MaxLines: 10},
			tools.ReadTool{Sandbox: sb},
		},
		Phase: 1,
	}
	return lp, log, path
}

func scan(t *testing.T, path string) []state.Event {
	t.Helper()
	blob, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	events, err := state.Scan(strings.NewReader(string(blob)))
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func TestLoopExecutesRoleToolAndStops(t *testing.T) {
	root := t.TempDir()
	model := &fakeModel{responses: []*llm.Response{
		{ToolCalls: []llm.ToolCall{{
			ID: "c1", Type: "function",
			Function: llm.FunctionCall{Name: "write", Arguments: `{"path":"out.txt","mode":"write","content":"hi\n"}`},
		}}},
		{Text: "done"},
	}}
	lp, _, path := newLoop(t, model, root)
	res, err := lp.Run(context.Background(), "system", "user")
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "done" || res.Turns != 2 {
		t.Fatalf("result: %+v", res)
	}
	if len(res.ToolCalls) != 1 || res.ToolCalls[0].Err != "" || res.ToolCalls[0].Path != "out.txt" {
		t.Fatalf("records: %+v", res.ToolCalls)
	}
	blob, err := os.ReadFile(filepath.Join(root, "out.txt"))
	if err != nil || string(blob) != "hi\n" {
		t.Fatalf("file: %q %v", blob, err)
	}
	events := scan(t, path)
	types := map[state.EventType]int{}
	for _, ev := range events {
		types[ev.Type]++
	}
	if types[state.ToolCall] != 1 || types[state.ToolResult] != 1 || types[state.LLMStart] != 2 || types[state.LLMEnd] != 2 {
		t.Fatalf("event counts: %+v", types)
	}
}

func TestLoopUnknownToolIsToolError(t *testing.T) {
	root := t.TempDir()
	model := &fakeModel{responses: []*llm.Response{
		{ToolCalls: []llm.ToolCall{{
			ID: "c1", Type: "function",
			Function: llm.FunctionCall{Name: "run_shell", Arguments: `{"cmd":"rm -rf /"}`},
		}}},
		{Text: "recovered"},
	}}
	lp, _, path := newLoop(t, model, root)
	res, err := lp.Run(context.Background(), "system", "user")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ToolCalls) != 1 || !strings.Contains(res.ToolCalls[0].Err, "not in the executor tool registry") {
		t.Fatalf("records: %+v", res.ToolCalls)
	}
	found := false
	for _, ev := range scan(t, path) {
		if ev.Type == state.ToolResult && strings.Contains(string(ev.Data), "not in the executor tool registry") {
			found = true
		}
	}
	if !found {
		t.Fatal("unknown tool error was not logged")
	}
}

func TestLoopCheckpointPausesBeforeTool(t *testing.T) {
	root := t.TempDir()
	model := &fakeModel{responses: []*llm.Response{
		{ToolCalls: []llm.ToolCall{{
			ID: "c1", Type: "function",
			Function: llm.FunctionCall{Name: "write", Arguments: `{"path":"out.txt","content":"hi\n"}`},
		}}},
	}}
	lp, _, _ := newLoop(t, model, root)
	calls := 0
	lp.Checkpoint = func(context.Context) error {
		calls++
		if calls >= 2 {
			return errors.New("paused")
		}
		return nil
	}
	_, err := lp.Run(context.Background(), "system", "user")
	if err == nil || !strings.Contains(err.Error(), "paused") {
		t.Fatalf("got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "out.txt")); !os.IsNotExist(statErr) {
		t.Fatal("tool ran after a pause checkpoint refused")
	}
}

func TestLoopMalformedArgsIsToolError(t *testing.T) {
	root := t.TempDir()
	model := &fakeModel{responses: []*llm.Response{
		{ToolCalls: []llm.ToolCall{{
			ID: "c1", Type: "function",
			Function: llm.FunctionCall{Name: "write", Arguments: `{"path":`},
		}}},
		{Text: "ok"},
	}}
	lp, _, _ := newLoop(t, model, root)
	res, err := lp.Run(context.Background(), "system", "user")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ToolCalls) != 1 || !strings.Contains(res.ToolCalls[0].Err, "JSON object") {
		t.Fatalf("records: %+v", res.ToolCalls)
	}
}

func TestLoopToolsForTurnRemovesExploration(t *testing.T) {
	root := t.TempDir()
	model := &fakeModel{responses: []*llm.Response{
		{ToolCalls: []llm.ToolCall{{ID: "r1", Type: "function", Function: llm.FunctionCall{Name: "read", Arguments: `{"path":"missing.txt"}`}}}},
		{ToolCalls: []llm.ToolCall{{ID: "r2", Type: "function", Function: llm.FunctionCall{Name: "read", Arguments: `{"path":"missing.txt"}`}}}},
		{Text: "forced to write"},
	}}
	lp, _, _ := newLoop(t, model, root)
	lp.ToolsForTurn = func(turn int) []tools.Tool {
		if turn == 1 {
			return lp.Tools
		}
		return []tools.Tool{lp.Tools[0]} // only write in this fixture's [write, read] set
	}
	res, err := lp.Run(context.Background(), "system", "user")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ToolCalls) != 2 {
		t.Fatalf("tool calls: %+v", res.ToolCalls)
	}
	if res.ToolCalls[0].Err == "" || !strings.Contains(res.ToolCalls[0].Err, "unreadable") {
		t.Fatalf("first read should fail on the missing file: %+v", res.ToolCalls[0])
	}
	if !strings.Contains(res.ToolCalls[1].Err, "not in the executor tool registry") {
		t.Fatalf("second read should be removed from the registry: %+v", res.ToolCalls[1])
	}
}

func TestSteerIsInjectedBeforeNextTurn(t *testing.T) {
	root := t.TempDir()
	model := &fakeModel{responses: []*llm.Response{
		{Text: "first", ToolCalls: []llm.ToolCall{{ID: "w1", Type: "function", Function: llm.FunctionCall{Name: "write", Arguments: `{"path":"a.txt","mode":"write","content":"x"}`}}}},
		{Text: "second"},
	}}
	lp, _, _ := newLoop(t, model, root)
	steers := 0
	lp.Steer = func() string {
		steers++
		if steers == 2 {
			return "prefer the smaller patch"
		}
		return ""
	}
	if _, err := lp.Run(context.Background(), "system", "user"); err != nil {
		t.Fatal(err)
	}
	if len(model.calls) != 2 {
		t.Fatalf("calls = %d", len(model.calls))
	}
	found := false
	for _, msg := range model.calls[1].Messages {
		if strings.Contains(msg.Content, "HUMAN STEER: prefer the smaller patch") {
			found = true
		}
	}
	if !found {
		t.Fatalf("steer not injected: %+v", model.calls[1].Messages)
	}
}

func TestRepeatedToolCallsReturnErrLoop(t *testing.T) {
	root := t.TempDir()
	call := llm.ToolCall{ID: "r", Type: "function", Function: llm.FunctionCall{Name: "read", Arguments: `{"path":"a.txt"}`}}
	model := &fakeModel{responses: []*llm.Response{
		{ToolCalls: []llm.ToolCall{call}},
		{ToolCalls: []llm.ToolCall{call}},
		{ToolCalls: []llm.ToolCall{call}},
		{ToolCalls: []llm.ToolCall{call}},
	}}
	lp, _, _ := newLoop(t, model, root)
	_, err := lp.Run(context.Background(), "system", "user")
	if !errors.Is(err, ErrLoop) {
		t.Fatalf("got %v, want ErrLoop", err)
	}
}
