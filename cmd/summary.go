package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"tgate/internal/state"
)

type metricsView struct {
	Phase                int      `json:"phase"`
	Passed               bool     `json:"passed"`
	Attempts             int      `json:"attempts"`
	BudgetMax            int      `json:"budget_max"`
	FixCycles            int      `json:"fix_cycles"`
	GateFailures         int      `json:"gate_failures"`
	DetectionPasses      int      `json:"detection_passes"`
	DegenerateEmpty      int      `json:"degenerate_empty"`
	Candidates           int      `json:"candidates"`
	Confirmed            int      `json:"confirmed"`
	Blocking             int      `json:"blocking"`
	VerdictHistory       []string `json:"verdict_history"`
	UnresolvedPerConfirm []int    `json:"unresolved_per_confirmation"`
	GenerationMS         int64    `json:"generation_ms"`
	ReviewMS             int64    `json:"review_ms"`
	GateMS               int64    `json:"gate_ms"`
	TotalMS              int64    `json:"total_ms"`
}

// printSprintSummary is the v0.0 dashboard's closing line: the numbers T1.18
// asks to record, read back out of the event log rather than stored twice.
func printSprintSummary(sprintDir string) {
	f, err := os.Open(filepath.Join(sprintDir, "events.jsonl"))
	if err != nil {
		return
	}
	defer f.Close()
	events, torn, err := state.ScanTolerant(f)
	if err != nil {
		return
	}
	if torn {
		fmt.Fprintln(os.Stderr, "warning: event log ends in a torn line; earlier events are intact")
	}
	d := state.Derive(events)
	fmt.Printf("sprint complete: events=%d phases=%d\n", d.Events, d.Phase)
	for _, ev := range events {
		if ev.Type != state.Metrics {
			continue
		}
		var m metricsView
		if json.Unmarshal(ev.Data, &m) != nil {
			continue
		}
		verdict := "PASSED"
		if !m.Passed {
			verdict = "FAILED"
		}
		fmt.Printf("  phase %d: %s  attempts=%d/%d fix_cycles=%d gate_failures=%d\n",
			m.Phase, verdict, m.Attempts, m.BudgetMax, m.FixCycles, m.GateFailures)
		fmt.Printf("    reviews=%d degenerate_empty=%d candidates=%d confirmed=%d blocking=%d verdicts=%v\n",
			m.DetectionPasses, m.DegenerateEmpty, m.Candidates, m.Confirmed, m.Blocking, m.VerdictHistory)
		if len(m.UnresolvedPerConfirm) > 0 {
			fmt.Printf("    unresolved per confirmation=%v\n", m.UnresolvedPerConfirm)
		}
		fmt.Printf("    wall: generation=%dms gates=%dms reviews=%dms total=%dms\n",
			m.GenerationMS, m.GateMS, m.ReviewMS, m.TotalMS)
	}
}
