package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"tgate/internal/findings"
	"tgate/internal/gotchas"
	"tgate/internal/loop"
	"tgate/internal/planning"
	"tgate/internal/render"
	"tgate/internal/roles"
	"tgate/internal/state"
	"tgate/internal/tools"
)

// buildPhasePlan runs Builder A to turn a sprint file into a detailed phase
// plan and a gap report. It cross-references the current source, logs any
// plan_gap findings, and marks downstream sprints dirty. It never writes
// source.
func (p *Pipeline) buildPhasePlan(ctx context.Context, ph planning.PhasePlan) (planning.PhasePlan, error) {
	profile, err := roles.ProfileFor(p.cfg, roles.BuilderA)
	if err != nil {
		return ph, err
	}
	reg, err := roles.Registry(p.cfg, p.root, p.sprintDir, p.planDir)
	if err != nil {
		return ph, err
	}
	relPlanDir := relOrAbs(p.root, p.planDir)
	targetRel := filepath.ToSlash(filepath.Join(relPlanDir,
		fmt.Sprintf("sprint_%d_phase_%d.md", p.opts.Sprint, ph.Phase)))
	gapRel := filepath.ToSlash(filepath.Join(relPlanDir,
		fmt.Sprintf("sprint_%d_phase_%d.gaps.json", p.opts.Sprint, ph.Phase)))
	targetAbs := filepath.Join(p.root, filepath.FromSlash(targetRel))
	gapAbs := filepath.Join(p.root, filepath.FromSlash(gapRel))

	var lessonList []gotchas.Gotcha
	if p.gotchaDB != nil {
		lessonList, _ = p.gotchaDB.Search(ctx, p.techStack, ph.Text, p.cfg.Gotchas.MaxPerPlan)
	}
	prompt, err := p.render.BuilderA(render.BuilderAData{
		SprintPlan: ph.Text,
		Sprint:     p.opts.Sprint,
		Phase:      ph.Phase,
		Source:     p.sourceContext(ph.Manifest.AllPaths()),
		Gotchas:    gotchas.Format(lessonList),
		TargetPath: targetRel,
		GapPath:    gapRel,
		ChunkLines: p.cfg.Pipeline.ChunkSizeLines,
	})
	if err != nil {
		return ph, err
	}

	lastProblem := ""
	var manifest *planning.Manifest
	var review findings.Review
	for attempt := 1; attempt <= 2; attempt++ {
		_ = os.Remove(targetAbs)
		_ = os.Remove(gapAbs)
		lp := &loop.Loop{
			Client:      p.chat,
			Log:         p.log,
			Role:        string(roles.BuilderA),
			Model:       profile.Model,
			Temperature: profile.Temperature,
			Thinking:    profile.Thinking,
			MaxTokens:   p.cfg.LLM.MaxTokens,
			Tools:       reg[string(roles.BuilderA)],
			ToolsForTurn: func(turn int) []tools.Tool {
				if turn <= 3 {
					return reg[string(roles.BuilderA)]
				}
				return onlyWrite(reg[string(roles.BuilderA)])
			},
			Phase:      ph.Phase,
			MaxTurns:   p.builderTurns(),
			Checkpoint: p.checkpoint,
			Steer:      p.takeSteer,
		}
		if _, err := lp.Run(ctx, prompt.System, prompt.User); err != nil {
			if errors.Is(err, ErrPaused) || ctx.Err() != nil {
				return ph, err
			}
			return ph, p.intervene(ctx, ph.Phase, EnvironmentFail, map[string]any{
				"stage": "builder_a", "error": err.Error(),
			}, "Builder A loop failed: "+err.Error())
		}
		manifest, review, err = p.validateBuilderAOutput(targetAbs, gapAbs)
		if err == nil {
			break
		}
		lastProblem = err.Error()
		if attempt == 1 {
			prompt.User += "\n\nYour previous output was rejected: " + lastProblem +
				"\nRewrite both files completely: a valid tgate:plan phase plan and a valid gap report."
		}
	}
	if manifest == nil {
		return ph, p.intervene(ctx, ph.Phase, OutputMalformed, map[string]any{
			"stage": "builder_a", "error": lastProblem,
		}, "Builder A failed validation twice: "+lastProblem)
	}

	planText, err := os.ReadFile(targetAbs)
	if err != nil {
		return ph, err
	}
	// Normalize an omitted type to plan_gap: this report is Builder A's, so
	// every finding in it is a plan gap by construction.
	for i := range review.Findings {
		if review.Findings[i].Type == "" {
			review.Findings[i].Type = "plan_gap"
		}
	}
	if _, err := p.log.Append(state.Findings, ph.Phase, string(roles.BuilderA), map[string]any{
		"kind":   "plan_gap",
		"review": review,
		"areas":  review.AreasReviewed,
		"count":  len(review.Findings),
	}); err != nil {
		return ph, err
	}
	if len(review.Findings) > 0 {
		ids := findingIDs(review.Findings)
		downstream, derr := planning.MarkDirty(p.outDir, p.planDir,
			fmt.Sprintf("sprint_%d", p.opts.Sprint), "plan_gap "+strings.Join(ids, ","))
		if derr != nil {
			return ph, derr
		}
		if _, err := p.log.Append(state.PlanRendered, ph.Phase, string(roles.BuilderA), map[string]any{
			"path":      targetRel,
			"sprint":    p.opts.Sprint,
			"phase":     ph.Phase,
			"spec_hash": p.currentSpecHash(),
			"manifest":  *manifest,
			"trigger":   "builder_a",
			"dirty":     downstream,
			"gaps":      ids,
		}); err != nil {
			return ph, err
		}
	} else {
		if _, err := p.log.Append(state.PlanRendered, ph.Phase, string(roles.BuilderA), map[string]any{
			"path":      targetRel,
			"sprint":    p.opts.Sprint,
			"phase":     ph.Phase,
			"spec_hash": p.currentSpecHash(),
			"manifest":  *manifest,
			"trigger":   "builder_a",
		}); err != nil {
			return ph, err
		}
	}
	return planning.PhasePlan{
		Phase:    ph.Phase,
		Path:     targetAbs,
		Manifest: *manifest,
		Text:     string(planText),
	}, nil
}

func (p *Pipeline) validateBuilderAOutput(planPath, gapPath string) (*planning.Manifest, findings.Review, error) {
	blob, err := os.ReadFile(planPath)
	if err != nil {
		return nil, findings.Review{}, fmt.Errorf("phase plan missing: %w", err)
	}
	manifest, err := planning.ParseManifestText(string(blob))
	if err != nil {
		return nil, findings.Review{}, err
	}
	if err := manifest.Validate(); err != nil {
		return nil, findings.Review{}, err
	}
	gapBlob, err := os.ReadFile(gapPath)
	if err != nil {
		return nil, findings.Review{}, fmt.Errorf("gap report missing: %w", err)
	}
	review, err := findings.ParseReview(string(normalizeGapJSON(gapBlob)))
	if err != nil {
		return nil, findings.Review{}, fmt.Errorf("gap report: %w", err)
	}
	if err := review.Validate(p.cfg.Review.MaxFindings); err != nil {
		return nil, findings.Review{}, fmt.Errorf("gap report: %w", err)
	}
	for _, f := range review.Findings {
		if f.Type == "defect" {
			return nil, findings.Review{}, fmt.Errorf("gap report finding %s must be type plan_gap", f.ID)
		}
	}
	return manifest, review, nil
}

// onlyWrite removes the read/glob/grep tools after Builder A's exploration
// window. Exploration is not a suggestion: once the window closes, the model
// can only write the two required artifacts.
func onlyWrite(list []tools.Tool) []tools.Tool {
	for _, t := range list {
		if t.Name() == "write" {
			return []tools.Tool{t}
		}
	}
	return nil
}

// normalizeGapJSON tolerates the two field drifts local models make in gap
// reports: `path` instead of `location`, and an extra recommendation field.
// The schema is still enforced after normalization; this is not a relaxation
// of validation, only of aliases.
func normalizeGapJSON(blob []byte) []byte {
	var root map[string]any
	if err := json.Unmarshal(blob, &root); err != nil {
		return blob
	}
	findingsRaw, ok := root["findings"].([]any)
	if !ok {
		return blob
	}
	for _, raw := range findingsRaw {
		f, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if _, ok := f["location"]; !ok {
			if p, ok := f["path"].(string); ok {
				f["location"] = p
			}
		}
		delete(f, "path")
		delete(f, "recommendation")
		if sev, ok := f["severity"].(string); ok {
			switch strings.ToLower(sev) {
			case "critical", "blocker":
				f["severity"] = "blocker"
			case "high", "major", "medium":
				f["severity"] = "major"
			case "minor", "low", "info":
				f["severity"] = "minor"
			}
		}
	}
	out, err := json.Marshal(root)
	if err != nil {
		return blob
	}
	return out
}
