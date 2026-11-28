package planning

import (
	"strings"
	"testing"
)

func phase(n int, after ...int) PhasePlan {
	return PhasePlan{Phase: n, Manifest: Manifest{Paths: []string{"main.go"}, ExitCriteria: []string{"builds"}, After: after}}
}

func TestOrderPhasesRespectsAfter(t *testing.T) {
	in := []PhasePlan{phase(1), phase(2, 3), phase(3)}
	out, err := OrderPhases(in, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 3 || out[0].Phase != 1 || out[1].Phase != 3 || out[2].Phase != 2 {
		t.Fatalf("order: %v", []int{out[0].Phase, out[1].Phase, out[2].Phase})
	}
	off, err := OrderPhases(in, false)
	if err != nil {
		t.Fatal(err)
	}
	if off[0].Phase != 1 || off[1].Phase != 2 || off[2].Phase != 3 {
		t.Fatalf("disabled order: %v", []int{off[0].Phase, off[1].Phase, off[2].Phase})
	}
}

func TestOrderPhasesRejectsContradictions(t *testing.T) {
	if _, err := OrderPhases([]PhasePlan{phase(1, 2), phase(2, 1)}, true); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("cycle: %v", err)
	}
	if _, err := OrderPhases([]PhasePlan{phase(1, 9)}, true); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing: %v", err)
	}
	if _, err := OrderPhases([]PhasePlan{phase(1, 1)}, true); err == nil || !strings.Contains(err.Error(), "itself") {
		t.Fatalf("self: %v", err)
	}
}
