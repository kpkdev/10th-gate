package pipeline

import (
	"context"
	"encoding/json"

	"tgate/internal/history"
	"tgate/internal/state"
)

// recordHistory appends one row to the global sprint-history DB
// (~/.tgate/history.db). Best-effort by design: a history outage must not
// fail or alter a sprint, so errors are swallowed here — the event log
// remains the authoritative record. Disabled unless [history] enabled.
func (p *Pipeline) recordHistory(ctx context.Context, passed bool, outcome string) {
	if !p.cfg.History.Enabled {
		return
	}
	dbPath, err := p.cfg.HistoryDBPath()
	if err != nil {
		return
	}
	db, err := history.Open(dbPath)
	if err != nil {
		return
	}
	defer db.Close()
	events, err := p.allEvents()
	if err != nil {
		return
	}
	entry := history.Entry{
		ProjectRoot:  p.root,
		TechStack:    p.techStack,
		Sprint:       p.opts.Sprint,
		Passed:       passed,
		Outcome:      outcome,
		Events:       len(events),
		Models:       map[string]string{"architect": p.cfg.ModelFor("architect"), "builder": p.cfg.ModelFor("builder"), "executor": p.cfg.ModelFor("executor"), "reviewer": p.cfg.ModelFor("reviewer")},
		Verdicts:     []string{},
		PhaseMetrics: nil,
	}
	if entry.Outcome == "" {
		if passed {
			entry.Outcome = "passed"
		} else {
			entry.Outcome = "unknown"
		}
	}
	for _, ev := range events {
		switch ev.Type {
		case state.SprintStart:
			var d struct {
				SchemaVersion string `json:"schema_version"`
			}
			if json.Unmarshal(ev.Data, &d) == nil {
				entry.SchemaVersion = d.SchemaVersion
			}
		case state.PlanRendered:
			var d struct {
				SpecHash string `json:"spec_hash"`
			}
			if json.Unmarshal(ev.Data, &d) == nil && d.SpecHash != "" {
				entry.SpecHash = d.SpecHash
			}
		case state.PhaseStart:
			entry.Phases++
		case state.Stage:
			var sd state.StageData
			if json.Unmarshal(ev.Data, &sd) == nil && sd.To == "FIX_B" {
				entry.FixCycles++
			}
		case state.GateResult:
			var gr struct {
				Passed bool `json:"passed"`
			}
			if json.Unmarshal(ev.Data, &gr) == nil && !gr.Passed {
				entry.GateFailures++
			}
		case state.Verdict:
			var v struct {
				Result   string   `json:"result"`
				Blocking []string `json:"blocking"`
			}
			if json.Unmarshal(ev.Data, &v) == nil {
				entry.Reviews++
				entry.Verdicts = append(entry.Verdicts, v.Result)
				entry.BlockingFindings += len(v.Blocking)
			}
		case state.Intervention:
			entry.Interventions++
		case state.Metrics:
			var m struct {
				DetectionPasses int   `json:"detection_passes"`
				DegenerateEmpty int   `json:"degenerate_empty"`
				GenerationMS    int64 `json:"generation_ms"`
				ReviewMS        int64 `json:"review_ms"`
				GateMS          int64 `json:"gate_ms"`
				TotalMS         int64 `json:"total_ms"`
			}
			if json.Unmarshal(ev.Data, &m) == nil {
				entry.DegenerateEmpty += m.DegenerateEmpty
				entry.GenerationMS += m.GenerationMS
				entry.ReviewMS += m.ReviewMS
				entry.GateMS += m.GateMS
				entry.TotalMS += m.TotalMS
			}
			entry.PhaseMetrics = append(entry.PhaseMetrics, ev.Data)
		}
	}
	_, _ = db.Record(ctx, entry)
}
