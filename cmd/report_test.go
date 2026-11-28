package cmd

import (
	"encoding/json"
	"testing"
	"time"

	"tgate/internal/state"
)

func TestSummarizeSprint(t *testing.T) {
	t0 := time.Now()
	mk := func(seq int, typ state.EventType, role string, data map[string]any) state.Event {
		blob, _ := json.Marshal(data)
		return state.Event{Seq: seq, TS: t0.Add(time.Duration(seq) * time.Second), Type: typ, Role: role, Data: blob}
	}
	events := []state.Event{
		mk(1, state.SprintStart, "", nil),
		mk(2, state.LLMStart, "architect", map[string]any{"model": "deepseek"}),
		mk(3, state.LLMEnd, "architect", map[string]any{"duration_ms": 1000, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5}}),
		mk(4, state.GateResult, "", map[string]any{"name": "compile", "passed": false, "duration_ms": 20}),
		mk(5, state.GateResult, "", map[string]any{"name": "compile", "passed": true, "duration_ms": 20}),
		mk(6, state.PhaseEnd, "", map[string]any{"passed": true}),
		mk(7, state.Verdict, "", map[string]any{"result": "PASSED"}),
		mk(8, state.Metrics, "", map[string]any{"fix_cycles": 1}),
	}
	rep := summarizeSprint(1, events)
	if rep.Result != "PASSED" || rep.Phases != 1 || rep.FixCycles != 1 {
		t.Fatalf("report = %+v", rep)
	}
	if len(rep.Roles) != 1 || rep.Roles[0].Prompt != 10 || rep.Roles[0].Model != "deepseek" {
		t.Fatalf("roles = %+v", rep.Roles)
	}
	if len(rep.Gates) != 1 || rep.Gates[0].Runs != 2 || rep.Gates[0].Failed != 1 {
		t.Fatalf("gates = %+v", rep.Gates)
	}
}
