package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppendOpenScan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "events.jsonl")
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Append(SprintStart, 0, "", map[string]any{"sprint": 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Append(PhaseStart, 1, "", map[string]any{"file": "p1.md"}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Append(Stage, 1, "", StageData{From: "PLANNING", To: "EXECUTING"}); err != nil {
		t.Fatal(err)
	}
	l2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ev, err := l2.Append(SprintEnd, 0, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Seq != 4 {
		t.Fatalf("sequence did not resume: %d", ev.Seq)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	events, err := Scan(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 4 {
		t.Fatalf("got %d events", len(events))
	}
}

func TestDerive(t *testing.T) {
	events := []Event{
		{Type: SprintStart},
		{Type: PhaseStart, Phase: 1},
		{Type: Stage, Phase: 1, Data: []byte(`{"from":"PLANNING","to":"EXECUTING","kind":"initial"}`)},
		{Type: ToolCall, Phase: 1, Role: "executor", Data: []byte(`{"tool":"write"}`)},
		{Type: ToolCall, Phase: 1, Role: "executor", Data: []byte(`{"tool":"read"}`)},
		{Type: GateResult, Phase: 1, Data: []byte(`{"passed":false}`)},
		{Type: Stage, Phase: 1, Data: []byte(`{"from":"GATE_SOFT","to":"FIX_B"}`)},
		{Type: Verdict, Phase: 1, Data: []byte(`{"result":"FAILED"}`)},
	}
	d := Derive(events)
	if !d.SprintStart || !d.PhaseActive || d.Phase != 1 {
		t.Fatalf("got %+v", d)
	}
	if d.Stage != "FIX_B" {
		t.Fatalf("stage: %+v", d)
	}
	if d.Attempts != 1 {
		t.Fatalf("attempts: %d", d.Attempts)
	}
	if d.Chunks != 1 {
		t.Fatalf("chunks: %d", d.Chunks)
	}
	if d.GateFailures != 1 || d.LastVerdict != "FAILED" {
		t.Fatalf("got %+v", d)
	}
	events = append(events, Event{Type: PhaseEnd, Phase: 1})
	if d = Derive(events); d.PhaseActive || !d.PhaseDone {
		t.Fatalf("phase end: %+v", d)
	}
}

func TestTornTailIsSurfacedNotHidden(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	content := `{"seq":1,"type":"sprint_start"}` + "\n" + `{"seq":2,"type":"phase_st`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	events, torn, err := ScanTolerant(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !torn || len(events) != 1 {
		t.Fatalf("torn=%v events=%d", torn, len(events))
	}
	l, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if !l.TornTail {
		t.Fatal("Open did not flag the torn tail")
	}
	if _, err := l.Append(SprintEnd, 0, "", nil); err == nil || !strings.Contains(err.Error(), "torn") {
		t.Fatalf("append after torn tail must be refused, got %v", err)
	}
}

func TestCorruptMiddleLineIsFatal(t *testing.T) {
	r := strings.NewReader("{\"seq\":1,\"type\":\"sprint_start\"}\nnot-json\n{\"seq\":3,\"type\":\"sprint_end\"}\n")
	if _, _, err := ScanTolerant(r); err == nil {
		t.Fatal("corrupt middle line must be an error")
	}
}

func TestDeriveDecisionRetryResetsBudget(t *testing.T) {
	events := []Event{
		{Type: PhaseStart, Phase: 1},
		{Type: Stage, Phase: 1, Data: []byte(`{"from":"GATE_SOFT","to":"FIX_B"}`)},
		{Type: Stage, Phase: 1, Data: []byte(`{"from":"FIX_B","to":"GATE_EXHAUSTED"}`)},
		{Type: Decision, Phase: 1, Data: []byte(`{"decision":"retry"}`)},
	}
	d := Derive(events)
	// Aligned with pipeline.applyDecision: retry after exhaustion resumes
	// the fix loop, it does not restart at PLANNING.
	if d.Attempts != 0 || d.Stage != "FIX_B" || d.StageKind != "retry" {
		t.Fatalf("retry: %+v", d)
	}
	events = append(events, Event{Type: PhaseEnd, Phase: 1}, Event{Type: PhaseStart, Phase: 2},
		Event{Type: Stage, Phase: 2, Data: []byte(`{"from":"GATE_SOFT","to":"FIX_B"}`)},
		Event{Type: Decision, Phase: 2, Data: []byte(`{"decision":"retry"}`)})
	d = Derive(events)
	if d.Stage != "FIX_B" || d.Attempts != 1 {
		t.Fatalf("retry outside exhaustion must not reset the stage: %+v", d)
	}
}
