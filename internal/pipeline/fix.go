package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"tgate/internal/findings"
	"tgate/internal/loop"
	"tgate/internal/planning"
	"tgate/internal/render"
	"tgate/internal/roles"
	"tgate/internal/state"
	"tgate/internal/tools"
)

// buildFixPlan has Builder B author a fix plan into the sprint's artifacts
// directory. The role can only write there; it cannot touch source. The plan
// must mention every finding ID it was given (deterministic check, not a
// judgment).
func (p *Pipeline) buildFixPlan(ctx context.Context, ph planning.PhasePlan, attempt int) (string, error) {
	profile, err := roles.ProfileFor(p.cfg, roles.BuilderB)
	if err != nil {
		return "", err
	}
	reg, err := roles.Registry(p.cfg, p.root, p.sprintDir, p.planDir)
	if err != nil {
		return "", err
	}
	prior := p.lastFindings(ph.Phase, "confirmed", "confirmation")
	rel := filepath.ToSlash(filepath.Join(relOrAbs(p.root, p.sprintDir), "artifacts",
		fmt.Sprintf("fix_plan_phase_%d_attempt_%d.md", ph.Phase, attempt)))
	prompt, err := p.render.BuilderB(render.BuilderBData{
		Plan:         ph.Text,
		Findings:     prior.Findings,
		GateResults:  p.gateResultsText(ph.Phase),
		ArtifactPath: rel,
		Attempt:      attempt,
	})
	if err != nil {
		return "", err
	}

	lastProblem := ""
	for try := 1; try <= 2; try++ {
		lp := &loop.Loop{
			Client:      p.chat,
			Log:         p.log,
			Role:        string(roles.BuilderB),
			Model:       profile.Model,
			Temperature: profile.Temperature,
			Thinking:    profile.Thinking,
			MaxTokens:   p.cfg.LLM.MaxTokens,
			Tools:       reg[string(roles.BuilderB)],
			ToolsForTurn: func(turn int) []tools.Tool {
				if turn <= 3 {
					return reg[string(roles.BuilderB)]
				}
				return onlyWrite(reg[string(roles.BuilderB)])
			},
			Phase:      ph.Phase,
			MaxTurns:   p.fixTurns(),
			Checkpoint: p.checkpoint,
			Steer:      p.takeSteer,
		}
		if _, err := lp.Run(ctx, prompt.System, prompt.User); err != nil {
			if errors.Is(err, ErrPaused) || ctx.Err() != nil {
				return "", err
			}
			return "", p.intervene(ctx, ph.Phase, EnvironmentFail, map[string]any{
				"stage": "fix_plan", "error": err.Error(),
			}, "builder B loop failed: "+err.Error())
		}
		text, err := os.ReadFile(filepath.Join(p.root, filepath.FromSlash(rel)))
		if err == nil && len(bytes.TrimSpace(text)) == 0 {
			err = fmt.Errorf("fix plan is empty")
		}
		if err == nil && len(prior.Findings) > 0 {
			for _, f := range prior.Findings {
				// Word-boundary match: mentioning "F10" must not count as "F1".
				idRe := regexp.MustCompile(`(^|[^0-9])` + regexp.QuoteMeta(f.ID) + `([^0-9]|$)`)
				if !idRe.Match(text) {
					err = fmt.Errorf("fix plan does not mention finding %s", f.ID)
					break
				}
			}
		}
		if err == nil {
			if _, logErr := p.log.Append(state.FixPlan, ph.Phase, string(roles.BuilderB), map[string]any{
				"path":     rel,
				"attempt":  attempt,
				"findings": findingIDs(prior.Findings),
				"bytes":    len(text),
			}); logErr != nil {
				return "", logErr
			}
			return rel, nil
		}
		lastProblem = err.Error()
		if _, logErr := p.log.Append(state.Findings, ph.Phase, string(roles.BuilderB), map[string]any{
			"kind":    "fix_plan_malformed",
			"attempt": try,
			"error":   lastProblem,
		}); logErr != nil {
			return "", logErr
		}
		if try == 1 {
			prompt.User += "\n\nThe previous fix plan was rejected: " + lastProblem +
				"\nWrite the complete corrected plan to the artifact path."
		}
	}
	return "", p.intervene(ctx, ph.Phase, OutputMalformed, map[string]any{
		"stage": "fix_plan", "error": lastProblem,
	}, "fix plan failed validation twice: "+lastProblem)
}

// confirm runs the confirmation-scoped re-review: for every prior finding ID,
// resolved / unresolved / regressed, plus new findings only from patches.
func (p *Pipeline) confirm(ctx context.Context, ph planning.PhasePlan) (string, error) {
	profile, err := roles.ProfileFor(p.cfg, roles.Reviewer)
	if err != nil {
		return "", err
	}
	reg, err := roles.Registry(p.cfg, p.root, p.sprintDir, p.planDir)
	if err != nil {
		return "", err
	}
	prior := p.lastFindings(ph.Phase, "confirmed", "confirmation")
	expected := findingIDs(prior.Findings)
	fix, err := p.latestFixPlan(ph.Phase)
	if err != nil {
		return "", p.intervene(ctx, ph.Phase, EnvironmentFail, map[string]any{"error": err.Error()},
			"confirmation pass has no fix plan to confirm")
	}
	prompt, err := p.render.Confirmation(render.ConfirmationData{
		Findings:     prior.Findings,
		FixPlan:      fix.Text,
		GateResults:  p.gateResultsText(ph.Phase),
		Source:       p.sourceContext(ph.Manifest.AllPaths()),
		MaxFindings:  p.cfg.Review.MaxFindings,
		LineProtocol: p.lineProtocol(),
	})
	if err != nil {
		return "", err
	}
	seed := p.cfg.Review.DetectionSeed
	if seed == 0 {
		seed = 1
	}
	modes := p.structuredModes()
	baseUser := prompt.User
	lastErr := ""
	raw := ""
	for mi, mode := range modes {
		formatFallback := false
		var schema []byte
		if mode != "line" {
			schema = findings.ConfirmationSchema()
		}
		user := baseUser
		switch mode {
		case "line":
			if !strings.Contains(user, "Respond ONLY in this line protocol") {
				user += "\n\n" + findings.ConfirmationLineProtocol
			}
		case "json_object":
			user += "\n\n" + findings.ConfirmationJSONProtocol
		}
		for attempt := 1; attempt <= 2; attempt++ {
			lp := &loop.Loop{
				Client:      p.chat,
				Log:         p.log,
				Role:        string(roles.Reviewer),
				Model:       profile.Model,
				Temperature: 0,
				Seed:        seed,
				Thinking:    profile.Thinking,
				MaxTokens:   p.cfg.LLM.MaxTokens,
				Tools:       reg[string(roles.Reviewer)],
				Phase:       ph.Phase,
				MaxTurns:    p.reviewerTurns(),
				Schema:      schema,
				SchemaMode:  mode,
				SchemaName:  "tgate_confirmation",
				Checkpoint:  p.checkpoint,
				Steer:       p.takeSteer,
			}
			res, err := lp.Run(ctx, prompt.System, user)
			if err != nil {
				if errors.Is(err, ErrPaused) || ctx.Err() != nil {
					return "", err
				}
				if isFormatUnsupported(err) && mi < len(modes)-1 {
					if _, logErr := p.log.Append(state.Findings, ph.Phase, string(roles.Reviewer), map[string]any{
						"kind": "schema_fallback", "from": mode, "to": modes[mi+1], "error": truncate(err.Error(), 512),
					}); logErr != nil {
						return "", logErr
					}
					formatFallback = true
					break
				}
				return "", p.intervene(ctx, ph.Phase, EnvironmentFail, map[string]any{
					"stage": "confirmation", "error": err.Error(), "mode": mode,
				}, "confirmation loop failed: "+err.Error())
			}
			raw = res.Text
			pass, err := findings.ParseConfirmation(raw)
			if err == nil {
				err = pass.ValidateComplete(expected, p.cfg.Review.MaxFindings)
			}
			if err == nil {
				merged := pass.ReviewOf(prior)
				verdict := findings.DeriveVerdict(merged, p.cfg.Review.FailOn)
				blocking := findings.Blocking(merged, p.cfg.Review.FailOn)
				ids := make([]string, 0, len(blocking))
				for _, f := range blocking {
					ids = append(ids, f.ID)
				}
				if _, err := p.log.Append(state.Confirmation, ph.Phase, string(roles.Reviewer), map[string]any{
					"pass": pass, "expected": expected, "verdict": verdict, "review": merged,
				}); err != nil {
					return "", err
				}
				if err := p.logFindings(ph.Phase, "confirmation", merged); err != nil {
					return "", err
				}
				if _, err := p.log.Append(state.Verdict, ph.Phase, "", map[string]any{
					"result": verdict, "fail_on": p.cfg.Review.FailOn, "blocking": ids,
					"confirmed_count": len(merged.Findings), "stage": "confirmation",
				}); err != nil {
					return "", err
				}
				return verdict, nil
			}
			lastErr = err.Error()
			if _, logErr := p.log.Append(state.Findings, ph.Phase, string(roles.Reviewer), map[string]any{
				"kind": "confirmation_malformed", "attempt": attempt, "mode": mode, "error": lastErr, "raw": truncate(raw, 2048),
			}); logErr != nil {
				return "", logErr
			}
			if attempt == 1 {
				user = baseUser + "\n\nYour previous confirmation failed validation:\n" + lastErr +
					"\nEvery prior finding ID needs exactly one decision. Return corrected output only."
			}
		}
		if !formatFallback {
			if mode == "json_object" || mode == "guided_json" {
				continue
			}
			break
		}
	}

	return "", p.intervene(ctx, ph.Phase, OutputMalformed, map[string]any{
		"stage": "confirmation", "error": lastErr, "raw": truncate(raw, 4096),
	}, "confirmation output failed validation twice: "+lastErr)
}

func findingIDs(list []findings.Finding) []string {
	out := make([]string, 0, len(list))
	for _, f := range list {
		out = append(out, f.ID)
	}
	return out
}

func relOrAbs(root, p string) string {
	rel, err := filepath.Rel(root, p)
	if err != nil || strings.HasPrefix(rel, "..") {
		return p
	}
	return rel
}
