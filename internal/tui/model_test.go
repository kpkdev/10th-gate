package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"tgate/internal/config"
	"tgate/internal/findings"
	"tgate/internal/state"
)

func testModel(t *testing.T, root string) *Model {
	t.Helper()
	out := filepath.Join(root, "out")
	if err := os.MkdirAll(filepath.Join(out, "sprint_1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(out, "plan"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := &Model{
		cfg: &config.Config{
			Project:  config.Project{Root: root, TechStack: "Go"},
			Output:   config.Output{Dir: out},
			Pipeline: config.Pipeline{MaxGateAttempts: 2},
		},
		outDir: out, planDir: filepath.Join(out, "plan"), sprint: 1,
		review: 0.8, followStream: true,
	}
	m.refresh()
	return m
}

func TestViewModelAndSidecars(t *testing.T) {
	root := t.TempDir()
	m := testModel(t, root)
	view := m.View()
	if !strings.Contains(view, "THE 10TH GATE") || !strings.Contains(view, "sprint_1") {
		t.Fatalf("view:\n%s", view)
	}

	m.reviewPending = true
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("t")})
	if cmd == nil {
		t.Fatal("t returned no command")
	}
	msg := cmd()
	_, _ = m.Update(msg)
	blob, err := os.ReadFile(filepath.Join(m.outDir, "sprint_1", "turn_control.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tc map[string]float64
	if json.Unmarshal(blob, &tc); err != nil {
		t.Fatal(err)
	}
	if tc["detection_temp"] != 1.2 {
		t.Fatalf("temp sidecar: %v", tc)
	}

	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if cmd != nil {
		// no intervention, so y is a no-op
		t.Fatal("y should not write a decision without an intervention")
	}
}

func TestPanelsRenderPhasesGatesAndIntervention(t *testing.T) {
	root := t.TempDir()
	m := testModel(t, root)
	log, err := state.Open(filepath.Join(m.outDir, "sprint_1", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = log.Append(state.PhaseStart, 1, "", map[string]any{"file": "sprint_1.md"})
	_, _ = log.Append(state.GateResult, 1, "", map[string]any{"name": "compile", "passed": false, "exit_code": 1, "duration_ms": 12})
	_, _ = log.Append(state.Intervention, 1, "", map[string]any{"type": "SCOPE_CREEP", "summary": "source writes outside the phase manifest"})
	m.refresh()
	view := m.View()
	for _, want := range []string{"phases", "phase_1", "gates · current phase", "compile", "SCOPE_CREEP"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q:\n%s", want, view)
		}
	}
}

func TestMessageJSONRendersAsSummaryCell(t *testing.T) {
	root := t.TempDir()
	m := testModel(t, root)
	log, err := state.Open(filepath.Join(m.outDir, "sprint_1", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	body := `{"areas_reviewed":["x"],"findings":[{"id":"F1","severity":"major","confidence":"high","location":"a.kt:1","claim":"the claim","evidence":"e"}]}`
	if _, err := log.Append(state.Message, 1, "reviewer", map[string]any{"content": body, "tool_calls": 0}); err != nil {
		t.Fatal(err)
	}
	m.refresh()
	m.compactStream = false
	view := m.View()
	if !strings.Contains(view, "review: 1 finding(s)") || !strings.Contains(view, "the claim") {
		t.Fatalf("message was not summarized:\n%s", view)
	}
	if strings.Contains(view, `"areas_reviewed"`) {
		t.Fatalf("raw JSON leaked:\n%s", view)
	}
}

func TestDefectDetailOpensOnEnter(t *testing.T) {
	root := t.TempDir()
	m := testModel(t, root)
	log, err := state.Open(filepath.Join(m.outDir, "sprint_1", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	review := map[string]any{
		"areas_reviewed": []string{"x"},
		"findings": []map[string]any{
			{"id": "F1", "severity": "major", "confidence": "high", "location": "a.kt:1", "claim": "first claim", "evidence": "first evidence"},
			{"id": "F2", "severity": "minor", "confidence": "medium", "location": "b.kt:9", "claim": "second claim", "evidence": "second evidence"},
		},
	}
	_, _ = log.Append(state.Findings, 1, "reviewer", map[string]any{"kind": "confirmed", "count": 2, "review": review})
	m.refresh()
	m.focus = focusDefects
	m.defectCursor = 1
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	view := m.View()
	for _, want := range []string{"defect F2", "second claim", "second evidence", "b.kt:9"} {
		if !strings.Contains(view, want) {
			t.Fatalf("detail missing %q:\n%s", want, view)
		}
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.overlay != "" {
		t.Fatal("esc did not close detail")
	}
}

func TestDefectSortingMergesGateFailures(t *testing.T) {
	root := t.TempDir()
	m := testModel(t, root)
	log, _ := state.Open(filepath.Join(m.outDir, "sprint_1", "events.jsonl"))
	_, _ = log.Append(state.GateResult, 1, "", map[string]any{"name": "compile", "passed": false, "exit_code": 1, "output_tail": "e: unresolved reference"})
	m.refresh()
	if len(m.defects) != 1 || !m.defects[0].IsGate || m.defects[0].ID != "G1" {
		t.Fatalf("defects: %+v", m.defects)
	}
	_, _ = log.Append(state.GateResult, 1, "", map[string]any{"name": "compile", "passed": true, "exit_code": 0})
	m.refresh()
	if len(m.defects) != 0 {
		t.Fatalf("passed gate did not clear defect: %+v", m.defects)
	}
}

func TestFindingStatusFromConfirmation(t *testing.T) {
	root := t.TempDir()
	m := testModel(t, root)
	log, _ := state.Open(filepath.Join(m.outDir, "sprint_1", "events.jsonl"))
	review := map[string]any{
		"areas_reviewed": []string{"x"},
		"findings":       []map[string]any{{"id": "F1", "severity": "major", "confidence": "high", "location": "a.kt:1", "claim": "c", "evidence": "e"}},
	}
	_, _ = log.Append(state.Findings, 1, "reviewer", map[string]any{"kind": "confirmed", "count": 1, "review": review})
	_, _ = log.Append(state.Confirmation, 1, "reviewer", map[string]any{
		"pass": findings.Pass{Confirmations: []findings.Confirmation{{FindingID: "F1", Status: findings.Resolved}}},
	})
	m.refresh()
	if len(m.defects) != 1 || m.defects[0].Status != "resolved" {
		t.Fatalf("defects: %+v", m.defects)
	}
}

func TestOverlaysAndFocus(t *testing.T) {
	root := t.TempDir()
	m := testModel(t, root)
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	if !strings.Contains(m.View(), "if the log says it") {
		t.Fatalf("help overlay missing")
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.overlay != "" {
		t.Fatal("help did not close")
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("G")})
	if !strings.Contains(m.View(), "sprint graph") {
		t.Fatalf("graph overlay missing")
	}
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	before := m.focus
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if m.focus == before {
		t.Fatal("tab did not move focus")
	}
}

func TestEnterOnPhaseOpensPlan(t *testing.T) {
	root := t.TempDir()
	m := testModel(t, root)
	if err := os.WriteFile(filepath.Join(m.planDir, "sprint_1_phase_1.md"), []byte("# plan\nbody text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	log, _ := state.Open(filepath.Join(m.outDir, "sprint_1", "events.jsonl"))
	_, _ = log.Append(state.PhaseStart, 1, "", map[string]any{"file": "sprint_1.md"})
	m.refresh()
	m.focus = focusPhases
	m.phaseCursor = 0
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.overlay != "plan" || !strings.Contains(m.View(), "body text") {
		t.Fatalf("plan overlay: %q\n%s", m.overlay, m.View())
	}
}

func TestDefectsPanelScrollsWithSelection(t *testing.T) {
	root := t.TempDir()
	m := testModel(t, root)
	log, _ := state.Open(filepath.Join(m.outDir, "sprint_1", "events.jsonl"))
	var fs []map[string]any
	for i := 1; i <= 20; i++ {
		fs = append(fs, map[string]any{
			"id": fmt.Sprintf("F%d", i), "severity": "minor", "confidence": "high",
			"location": fmt.Sprintf("a.kt:%d", i), "claim": fmt.Sprintf("claim %d", i), "evidence": "e",
		})
	}
	review := map[string]any{"areas_reviewed": []string{"x"}, "findings": fs}
	_, _ = log.Append(state.Findings, 1, "reviewer", map[string]any{"kind": "confirmed", "count": 20, "review": review})
	m.refresh()
	m.focus = focusDefects
	for i := 0; i < 15; i++ {
		_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("j")})
	}
	if m.defectScroll == 0 {
		t.Fatal("defect panel did not scroll")
	}
	selected := m.defects[m.defectCursor].ID
	if !strings.Contains(m.View(), selected) {
		t.Fatalf("selected finding %s not visible after scroll (offset %d)", selected, m.defectScroll)
	}
}

func TestSteerOverlayWritesSidecar(t *testing.T) {
	root := t.TempDir()
	m := testModel(t, root)
	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")})
	if m.overlay != "steer" {
		t.Fatal("steer overlay did not open")
	}
	for _, r := range "prefer a smaller patch" {
		_, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("enter did not return a command")
	}
	msg := cmd()
	_, _ = m.Update(msg)
	blob, err := os.ReadFile(filepath.Join(m.outDir, "sprint_1", "steer.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(blob), "prefer a smaller patch") {
		t.Fatalf("steer sidecar: %s", blob)
	}
	if m.overlay != "" {
		t.Fatal("steer overlay did not close")
	}
}

func TestPauseKeyWritesMarker(t *testing.T) {
	root := t.TempDir()
	m := testModel(t, root)
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	if cmd == nil {
		t.Fatal("pause returned no command")
	}
	_, _ = m.Update(cmd())
	if _, err := os.Stat(filepath.Join(m.outDir, "sprint_1", "pause")); err != nil {
		t.Fatal(err)
	}
}

func TestGateOpeningAnimation(t *testing.T) {
	root := t.TempDir()
	m := testModel(t, root)
	log, _ := state.Open(filepath.Join(m.outDir, "sprint_1", "events.jsonl"))
	_, _ = log.Append(state.GateStart, 1, "", map[string]any{"name": "compile"})
	m.refresh()
	_, _ = log.Append(state.GateResult, 1, "", map[string]any{"name": "compile", "passed": true, "duration_ms": 42})
	m.refresh()
	if m.gateAnim == nil {
		t.Fatal("gate animation did not start")
	}
	if !strings.Contains(m.View(), "opening") {
		t.Fatalf("gate animation not rendered:\n%s", m.View())
	}
	for i := 0; i < 11; i++ {
		m.advanceGateAnim()
	}
	if !strings.Contains(m.View(), "GATE  PASSED") {
		t.Fatalf("final gate frame missing:\n%s", m.View())
	}
	m.advanceGateAnim()
	if m.gateAnim != nil {
		t.Fatal("gate animation did not finish")
	}
}

func TestCompactStreamKeepsHighSignalEvents(t *testing.T) {
	mk := func(typ state.EventType, data string) state.Event {
		return state.Event{Seq: 1, Type: typ, Data: []byte(data)}
	}
	events := []state.Event{
		mk(state.ToolCall, `{"tool":"write"}`),
		mk(state.ScopeCheck, `{"passed":false,"violations":["evil.go"]}`),
		mk(state.Decision, `{"decision":"retry","intervention":"GATE_FAIL_EXHAUSTED"}`),
		mk(state.GotchaCaptured, `{"gotcha_id":7}`),
		mk(state.Metrics, `{"fix_cycles":1,"detection_passes":2,"degenerate_empty":0,"total_ms":100}`),
		mk(state.FixPlan, `{"attempt":1,"findings":["F1"]}`),
		mk(state.Verdict, `{"result":"PASSED"}`),
	}
	m := &Model{events: events, compactStream: true}
	vis := m.visibleEvents()
	kept := map[state.EventType]bool{}
	for _, ev := range vis {
		kept[ev.Type] = true
	}
	for _, want := range []state.EventType{state.ScopeCheck, state.Decision, state.GotchaCaptured, state.Metrics, state.FixPlan, state.Verdict} {
		if !kept[want] {
			t.Fatalf("compact stream dropped %s", want)
		}
	}
	if kept[state.ToolCall] {
		t.Fatal("compact stream should still drop tool_call")
	}
	// Renderings.
	if got := eventSummary(events[1]); !strings.Contains(got, "SCOPE VIOLATION") || !strings.Contains(got, "evil.go") {
		t.Fatalf("scope row: %q", got)
	}
	if got := eventSummary(events[2]); !strings.Contains(got, "retry") {
		t.Fatalf("decision row: %q", got)
	}
	if got := eventSummary(events[3]); !strings.Contains(got, "#7") {
		t.Fatalf("gotcha row: %q", got)
	}
	if got := eventSummary(events[4]); !strings.Contains(got, "fix_cycles=1") {
		t.Fatalf("metrics row: %q", got)
	}
}

func TestVerificationsPanel(t *testing.T) {
	events := []state.Event{
		{Seq: 1, Type: state.PhaseStart, Phase: 1},
		{Seq: 2, Type: state.Confirmation, Phase: 1, Data: []byte(`{"pass":{"confirmations":[{"finding_id":"F1","status":"resolved"},{"finding_id":"F2","status":"unresolved"}],"new_findings":[{"id":"F3"}]},"verdict":"FAILED","expected":["F1","F2"]}`)},
		{Seq: 3, Type: state.Confirmation, Phase: 1, Data: []byte(`{"pass":{"confirmations":[{"finding_id":"F1","status":"resolved"},{"finding_id":"F2","status":"resolved"},{"finding_id":"F3","status":"resolved"}],"new_findings":[]},"verdict":"PASSED","expected":["F1","F2","F3"]}`)},
	}
	m := &Model{cfg: &config.Config{Pipeline: config.Pipeline{MaxGateAttempts: 2}}}
	m.rebuild(events)
	if len(m.verifications) != 2 {
		t.Fatalf("verifications = %+v", m.verifications)
	}
	v := m.verifications[0]
	if v.Verdict != "FAILED" || v.New != 1 || len(v.Lines) != 2 || v.Lines[1] != "F2 unresolved" {
		t.Fatalf("row: %+v", v)
	}
	body := m.verificationsBody(60, 10)
	if !strings.Contains(body, "pass 1") || !strings.Contains(body, "F2") || !strings.Contains(body, "unresolved") || !strings.Contains(body, "+1 new") {
		t.Fatalf("body:\n%s", body)
	}
	if m.verifLineCount() != (1+2)+(1+3) {
		t.Fatalf("line count = %d", m.verifLineCount())
	}
	// Focus cycling includes the new pane.
	m.focus = focusDefects
	if got := m.nextFocus(); got != focusVerifications {
		t.Fatalf("nextFocus after defects = %v", got)
	}
}
