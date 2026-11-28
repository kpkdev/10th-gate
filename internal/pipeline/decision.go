package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"tgate/internal/planning"
	"tgate/internal/state"
)

// ErrDecisionAbort is a clean human stop, not a crash.
var ErrDecisionAbort = errors.New("pipeline: aborted by human decision")

// Decision is the decision.json sidecar schema shared by the CLI and TUI.
type Decision struct {
	Intervention string `json:"intervention"`
	Decision     string `json:"decision"` // retry | abort | accept
	Note         string `json:"note,omitempty"`
	SignedBy     string `json:"signed_by,omitempty"`
}

// WriteDecision writes the sidecar for a sprint. It never touches the pipeline.
func WriteDecision(sprintDir string, d Decision) error {
	if d.Decision != "retry" && d.Decision != "abort" && d.Decision != "accept" {
		return fmt.Errorf("decision must be retry, abort or accept")
	}
	if err := os.MkdirAll(sprintDir, 0o755); err != nil {
		return err
	}
	blob, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(sprintDir, "decision.json"), append(blob, '\n'), 0o644)
}

// applyDecision consumes decision.json before the next stage, logging the
// human response. retry resets the budget after exhaustion; accept applies a
// replan proposal; abort stops cleanly.
func (p *Pipeline) applyDecision(ctx context.Context, d *state.DerivedState) error {
	path := filepath.Join(p.sprintDir, "decision.json")
	blob, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var decision Decision
	if err := json.Unmarshal(blob, &decision); err != nil {
		return fmt.Errorf("pipeline: malformed decision.json: %w", err)
	}
	if decision.Decision != "retry" && decision.Decision != "abort" && decision.Decision != "accept" {
		return fmt.Errorf("pipeline: decision must be retry, abort or accept, got %q", decision.Decision)
	}
	last, ok := p.lastIntervention()
	if !ok {
		return fmt.Errorf("pipeline: decision.json exists but there is no intervention to answer")
	}
	if decision.Intervention != "" && decision.Intervention != last.Type {
		return fmt.Errorf("pipeline: decision targets %s but the last intervention was %s", decision.Intervention, last.Type)
	}
	decision.Intervention = last.Type
	if _, err := p.log.Append(state.Decision, last.Phase, "human", map[string]any{
		"intervention": decision.Intervention,
		"decision":     decision.Decision,
		"note":         decision.Note,
		"signed_by":    decision.SignedBy,
	}); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}

	switch decision.Decision {
	case "abort":
		return ErrDecisionAbort
	case "retry":
		if last.Type == GateFailExhausted || d.Stage == string(GateExhausted) {
			// Continue the fix loop from the findings that exhausted the
			// budget. Restarting at Planning re-runs detection and invents a
			// new finding set, which is churn, not convergence.
			d.Attempts = 0
			d.Stage = string(FixB)
			d.StageKind = "retry"
		}
		return nil
	case "accept":
		if last.Proposal == "" {
			return fmt.Errorf("pipeline: decision accept requires an intervention with a proposal")
		}
		if err := p.applyProposal(last.Proposal, last.Phase); err != nil {
			return err
		}
		d.Attempts = 0
		d.Stage = string(Planning)
		d.StageKind = ""
		return nil
	}
	return nil
}

type interventionFact struct {
	Type     string
	Phase    int
	Proposal string
}

func (p *Pipeline) lastIntervention() (interventionFact, bool) {
	events, err := p.allEvents()
	if err != nil {
		return interventionFact{}, false
	}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type != state.Intervention {
			continue
		}
		var data struct {
			Type     string `json:"type"`
			Proposal string `json:"proposal"`
		}
		if json.Unmarshal(events[i].Data, &data) != nil {
			continue
		}
		return interventionFact{Type: data.Type, Phase: events[i].Phase, Proposal: data.Proposal}, true
	}
	return interventionFact{}, false
}

// applyProposal promotes a replan proposal to the sprint file and clears the
// dirty mark with a replan plan_rendered event.
func (p *Pipeline) applyProposal(proposal string, phase int) error {
	abs := proposal
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(p.root, filepath.FromSlash(proposal))
	}
	blob, err := os.ReadFile(abs)
	if err != nil {
		return fmt.Errorf("pipeline: cannot read proposal %s: %w", proposal, err)
	}
	text := string(blob)
	manifest, err := planning.ParseManifestText(text)
	if err != nil {
		return fmt.Errorf("pipeline: proposal manifest: %w", err)
	}
	target := filepath.Join(p.planDir, fmt.Sprintf("sprint_%d.md", p.opts.Sprint))
	if err := os.WriteFile(target, blob, 0o644); err != nil {
		return err
	}
	_, err = p.log.Append(state.PlanRendered, phase, "human", map[string]any{
		"path":      filepath.ToSlash(filepath.Join(relOrAbs(p.root, p.planDir), fmt.Sprintf("sprint_%d.md", p.opts.Sprint))),
		"sprint":    p.opts.Sprint,
		"spec_hash": p.currentSpecHash(),
		"manifest":  manifest,
		"trigger":   "replan",
		"decision":  "accept",
	})
	return err
}
