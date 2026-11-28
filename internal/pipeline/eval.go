package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"tgate/internal/config"
	"tgate/internal/findings"
	"tgate/internal/llm"
	"tgate/internal/planning"
	"tgate/internal/render"
	"tgate/internal/state"
)

// ReviewEvalOptions describe one review-only fixture. The fixture directory is
// the project root: its plan.md declares paths, source lives beside it, and
// gate.txt optionally supplies the gate output the reviewer sees.
type ReviewEvalOptions struct {
	CaseDir    string
	CaseName   string
	WorkDir    string
	GateText   string
	ReviewTemp *float64
	Thinking   *bool
}

// ReviewEvalResult is the reviewer's raw two-pass output for one fixture.
type ReviewEvalResult struct {
	Case       string
	Verdict    string
	Detection  findings.Review
	Confirmed  findings.Review
	EventsPath string
}

// EvaluateReview runs the real detection/adjudication pipeline against a
// fixture without an executor or gates subprocess. It is the measurement seam
// for reviewer evals and corpus scoring.
func EvaluateReview(ctx context.Context, cfg *config.Config, chat llm.Streamer, opts ReviewEvalOptions) (*ReviewEvalResult, error) {
	planFile := filepath.Join(opts.CaseDir, "plan.md")
	blob, err := os.ReadFile(planFile)
	if err != nil {
		return nil, fmt.Errorf("eval: %s: %w", opts.CaseName, err)
	}
	manifest, err := planning.ParseManifestText(string(blob))
	if err != nil {
		return nil, fmt.Errorf("eval: %s: %w", opts.CaseName, err)
	}
	if err := manifest.Validate(); err != nil {
		return nil, fmt.Errorf("eval: %s: %w", opts.CaseName, err)
	}
	root, err := filepath.Abs(opts.CaseDir)
	if err != nil {
		return nil, err
	}
	work := opts.WorkDir
	if work == "" {
		work = filepath.Join(os.TempDir(), "tgate-eval-"+opts.CaseName)
	}
	if err := os.MkdirAll(filepath.Join(work, "sprint_1"), 0o755); err != nil {
		return nil, err
	}
	pcfg := *cfg
	pcfg.Project.Root = root
	if opts.Thinking != nil {
		if pcfg.Roles == nil {
			pcfg.Roles = map[string]bool{}
		}
		pcfg.Roles["reviewer_thinking"] = *opts.Thinking
	}
	p, err := newPipeline(&pcfg, chat, Options{Sprint: 1, ReviewTemp: opts.ReviewTemp})
	if err != nil {
		return nil, err
	}
	// Override derived paths for the fixture workspace, keeping the project
	// root at the fixture so source reads and tool sandboxes are real.
	p.root = root
	p.outDir = work
	p.sprintDir = filepath.Join(work, "sprint_1")
	p.planDir = filepath.Join(work, "plan")
	p.events = filepath.Join(p.sprintDir, "events.jsonl")
	p.pauseFile = filepath.Join(p.sprintDir, "pause")
	p.render = render.New(root)
	if err := os.MkdirAll(filepath.Join(p.sprintDir, "artifacts"), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(p.planDir, 0o755); err != nil {
		return nil, err
	}
	log, err := state.Open(p.events)
	if err != nil {
		return nil, err
	}
	p.log = log
	if opts.GateText != "" {
		if _, err := log.Append(state.GateResult, 1, "", map[string]any{
			"name": "fixture", "exit_code": 0, "passed": true, "output_tail": opts.GateText,
		}); err != nil {
			return nil, err
		}
	}
	ph := planning.PhasePlan{Phase: 1, Path: planFile, Manifest: *manifest, Text: string(blob)}
	verdict, err := p.review(ctx, ph)
	if err != nil {
		return nil, err
	}
	detection := p.lastFindings(1, "candidate_union")
	confirmed := p.lastFindings(1, "confirmed")
	if deduped := p.lastFindings(1, "deduped"); len(deduped.Findings) > 0 {
		confirmed = deduped
	}
	return &ReviewEvalResult{
		Case:       opts.CaseName,
		Verdict:    verdict,
		Detection:  detection,
		Confirmed:  confirmed,
		EventsPath: p.events,
	}, nil
}
