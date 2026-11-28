package pipeline

import (
	"encoding/json"
	"time"

	"tgate/internal/state"
)

// phaseMetrics is the convergence instrumentation (T1.15): everything needed
// to plot fix cycles, unresolved counts, budget consumption, verdict history
// and the wall-time split, derived from the event log rather than stored
// separately.
type phaseMetrics struct {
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
	RoleSwitches         int      `json:"role_switches"`
}

func (p *Pipeline) logMetrics(phase int, passed bool, attempts int, verdict string) error {
	events, err := p.phaseEvents(phase)
	if err != nil {
		return err
	}
	m := computePhaseMetrics(events)
	m.Phase = phase
	m.Passed = passed
	m.Attempts = attempts
	m.BudgetMax = p.cfg.Pipeline.MaxGateAttempts
	if len(m.VerdictHistory) == 0 && verdict != "" {
		m.VerdictHistory = []string{verdict}
	}
	_, err = p.log.Append(state.Metrics, phase, "", m)
	return err
}

func computePhaseMetrics(events []state.Event) phaseMetrics {
	var m phaseMetrics
	var start, end time.Time
	lastRole := ""
	for _, ev := range events {
		switch ev.Type {
		case state.PhaseStart:
			start = ev.TS
		case state.PhaseEnd:
			end = ev.TS
		case state.Stage:
			var sd state.StageData
			if json.Unmarshal(ev.Data, &sd) == nil && sd.To == "FIX_B" {
				m.FixCycles++
			}
		case state.GateResult:
			var gr struct {
				Passed     bool  `json:"passed"`
				DurationMS int64 `json:"duration_ms"`
			}
			if json.Unmarshal(ev.Data, &gr) == nil {
				if !gr.Passed {
					m.GateFailures++
				}
				m.GateMS += gr.DurationMS
			}
		case state.LLMEnd:
			var le struct {
				DurationMS int64 `json:"duration_ms"`
			}
			if json.Unmarshal(ev.Data, &le) == nil {
				switch ev.Role {
				case "executor", "builder_b":
					m.GenerationMS += le.DurationMS
				case "reviewer":
					m.ReviewMS += le.DurationMS
				}
			}
		case state.LLMStart:
			if lastRole != "" && ev.Role != lastRole {
				m.RoleSwitches++
			}
			lastRole = ev.Role
		case state.Findings:
			var fd struct {
				Kind   string          `json:"kind"`
				Review json.RawMessage `json:"review"`
			}
			if json.Unmarshal(ev.Data, &fd) != nil {
				continue
			}
			switch fd.Kind {
			case "candidate_union":
				var r struct {
					Findings []json.RawMessage `json:"findings"`
				}
				if json.Unmarshal(fd.Review, &r) == nil {
					m.DetectionPasses++
					m.Candidates += len(r.Findings)
					if len(r.Findings) == 0 {
						m.DegenerateEmpty++
					}
				}
			case "confirmed", "confirmation":
				var r struct {
					Findings []json.RawMessage `json:"findings"`
				}
				if json.Unmarshal(fd.Review, &r) == nil {
					m.Confirmed = len(r.Findings)
				}
			}
		case state.Verdict:
			var v struct {
				Result   string   `json:"result"`
				Blocking []string `json:"blocking"`
			}
			if json.Unmarshal(ev.Data, &v) == nil {
				m.VerdictHistory = append(m.VerdictHistory, v.Result)
				m.Blocking = len(v.Blocking)
			}
		case state.Confirmation:
			var c struct {
				Pass struct {
					Confirmations []struct {
						Status string `json:"status"`
					} `json:"confirmations"`
				} `json:"pass"`
			}
			if json.Unmarshal(ev.Data, &c) == nil {
				unresolved := 0
				for _, conf := range c.Pass.Confirmations {
					if conf.Status != "resolved" {
						unresolved++
					}
				}
				m.UnresolvedPerConfirm = append(m.UnresolvedPerConfirm, unresolved)
			}
		}
	}
	if !start.IsZero() {
		if end.IsZero() {
			end = time.Now().UTC()
		}
		m.TotalMS = end.Sub(start).Milliseconds()
	}
	return m
}
