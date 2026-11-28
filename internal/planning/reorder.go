package planning

import (
	"fmt"
	"sort"
)

// OrderPhases applies the reorder phase when enabled. `after` is an optional
// phase-level dependency: phase 3 with after=[1] must run after phase 1 even
// if numeric order says otherwise. A cycle or a reference to a missing phase
// is a dependency contradiction.
func OrderPhases(phases []PhasePlan, enabled bool) ([]PhasePlan, error) {
	byNum := map[int]PhasePlan{}
	for _, ph := range phases {
		if _, ok := byNum[ph.Phase]; ok {
			return nil, fmt.Errorf("planning: duplicate phase %d", ph.Phase)
		}
		byNum[ph.Phase] = ph
	}
	for _, ph := range phases {
		for _, after := range ph.Manifest.After {
			if after == ph.Phase {
				return nil, fmt.Errorf("planning: phase %d depends on itself", ph.Phase)
			}
			if _, ok := byNum[after]; !ok {
				return nil, fmt.Errorf("planning: phase %d depends on missing phase %d", ph.Phase, after)
			}
		}
	}
	if !enabled {
		out := append([]PhasePlan{}, phases...)
		sort.Slice(out, func(i, j int) bool { return out[i].Phase < out[j].Phase })
		return out, nil
	}

	// Deterministic Kahn topological sort, numeric tie-break.
	visiting := map[int]bool{}
	done := map[int]bool{}
	var order []PhasePlan
	var visit func(int) error
	visit = func(n int) error {
		if done[n] {
			return nil
		}
		if visiting[n] {
			return fmt.Errorf("planning: phase dependency cycle at phase %d", n)
		}
		visiting[n] = true
		ph := byNum[n]
		deps := append([]int{}, ph.Manifest.After...)
		sort.Ints(deps)
		for _, d := range deps {
			if err := visit(d); err != nil {
				return err
			}
		}
		visiting[n] = false
		done[n] = true
		order = append(order, ph)
		return nil
	}
	nums := make([]int, 0, len(byNum))
	for n := range byNum {
		nums = append(nums, n)
	}
	sort.Ints(nums)
	for _, n := range nums {
		if err := visit(n); err != nil {
			return nil, err
		}
	}
	return order, nil
}
