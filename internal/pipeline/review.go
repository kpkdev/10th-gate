package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tgate/internal/findings"
	"tgate/internal/loop"
	"tgate/internal/planning"
	"tgate/internal/render"
	"tgate/internal/roles"
	"tgate/internal/state"
)

// review runs the two passes (Decision 7) and derives the verdict in code
// (Decision 8). Detection samples; adjudication is greedy; nothing here
// trusts a model's opinion of its own output.
func (p *Pipeline) review(ctx context.Context, ph planning.PhasePlan) (string, error) {
	samples := p.cfg.Review.DetectionSamples
	if samples < 1 {
		samples = 1
	}
	var union []findings.Finding
	var areas []string
	for sample := 0; sample < samples; sample++ {
		detected, err := p.detectionPass(ctx, ph, sample)
		if err != nil {
			return "", err
		}
		union = mergeCandidates(union, detected.Findings)
		areas = mergeAreas(areas, detected.AreasReviewed)
	}
	detection := findings.Review{AreasReviewed: areas, Findings: union}
	if _, err := p.log.Append(state.Findings, ph.Phase, string(roles.Reviewer), map[string]any{
		"kind":    "candidate_union",
		"samples": samples,
		"review":  detection,
		"areas":   areas,
		"count":   len(union),
	}); err != nil {
		return "", err
	}
	confirmed := detection
	var err error
	if len(detection.Findings) > 0 {
		confirmed, err = p.adjudicationPass(ctx, ph, detection)
		if err != nil {
			return "", err
		}
	} else {
		// The attestation is present and the candidate list is empty. Log a
		// confirmed-empty review so the degenerate-empty rate is measurable.
		if err := p.logFindings(ph.Phase, "confirmed", detection); err != nil {
			return "", err
		}
	}
	if len(confirmed.Findings) > 0 {
		before := len(confirmed.Findings)
		confirmed.Findings = dedupeSameLocation(confirmed.Findings)
		if removed := before - len(confirmed.Findings); removed > 0 {
			if _, err := p.log.Append(state.Findings, ph.Phase, string(roles.Reviewer), map[string]any{
				"kind":    "deduped",
				"removed": removed,
				"review":  confirmed,
				"count":   len(confirmed.Findings),
			}); err != nil {
				return "", err
			}
		}
	}
	verdict := findings.DeriveVerdict(confirmed, p.cfg.Review.FailOn)
	blocking := findings.Blocking(confirmed, p.cfg.Review.FailOn)
	ids := make([]string, 0, len(blocking))
	for _, f := range blocking {
		ids = append(ids, f.ID)
	}
	if _, err := p.log.Append(state.Verdict, ph.Phase, "", map[string]any{
		"result":          verdict,
		"fail_on":         p.cfg.Review.FailOn,
		"blocking":        ids,
		"confirmed_count": len(confirmed.Findings),
		"stage":           "review",
		"adjudication":    adjudicationMode(detection, confirmed),
	}); err != nil {
		return "", err
	}
	return verdict, nil
}

func adjudicationMode(detection, confirmed findings.Review) string {
	if len(detection.Findings) == 0 {
		return "skipped_no_candidates"
	}
	return "run"
}

func (p *Pipeline) detectionPass(ctx context.Context, ph planning.PhasePlan, sample int) (findings.Review, error) {
	profile, err := roles.ProfileFor(p.cfg, roles.Reviewer)
	if err != nil {
		return findings.Review{}, err
	}
	passIndex := p.reviewCycleCount(ph.Phase)
	temp, seed, err := p.resolveDetectionTemp(ctx, ph.Phase, passIndex)
	if err != nil {
		return findings.Review{}, err
	}
	if p.cfg.Review.DetectionSeed != 0 {
		seed = p.cfg.Review.DetectionSeed + sample
	}
	prompt, err := p.render.Detection(render.DetectionData{
		Plan:         ph.Text,
		Paths:        ph.Manifest.AllPaths(),
		ExitCriteria: ph.Manifest.ExitCriteria,
		GateResults:  p.gateResultsText(ph.Phase),
		Requirements: traceabilityText(checkRequirements(p.root, ph.Manifest.AllPaths(), extractRequirements(ph.Text))),
		Source:       p.sourceContext(ph.Manifest.AllPaths()),
		MaxFindings:  p.cfg.Review.MaxFindings,
		LineProtocol: p.lineProtocol(),
	})
	if err != nil {
		return findings.Review{}, err
	}
	return p.structuredReview(ctx, ph.Phase, profile, prompt, temp, seed, "candidate")
}

// reviewCycleCount counts completed review verdicts for the phase. It keeps
// the temperature schedule on review attempts, not on ensemble samples.
func (p *Pipeline) reviewCycleCount(phase int) int {
	events, err := p.phaseEvents(phase)
	if err != nil {
		return 0
	}
	n := 0
	for _, ev := range events {
		if ev.Type != state.Verdict {
			continue
		}
		var data struct {
			Stage string `json:"stage"`
		}
		if json.Unmarshal(ev.Data, &data) == nil && data.Stage == "review" {
			n++
		}
	}
	return n
}

func mergeCandidates(union, sample []findings.Finding) []findings.Finding {
	seen := make(map[string]bool, len(union))
	for _, f := range union {
		seen[f.Location+"\x00"+f.Claim] = true
	}
	for _, f := range sample {
		key := f.Location + "\x00" + f.Claim
		if seen[key] {
			continue
		}
		seen[key] = true
		f.ID = fmt.Sprintf("F%d", len(union)+1)
		union = append(union, f)
	}
	return union
}

func mergeAreas(areas, add []string) []string {
	seen := make(map[string]bool, len(areas))
	for _, a := range areas {
		seen[a] = true
	}
	for _, a := range add {
		if !seen[a] {
			seen[a] = true
			areas = append(areas, a)
		}
	}
	return areas
}

func (p *Pipeline) adjudicationPass(ctx context.Context, ph planning.PhasePlan, detection findings.Review) (findings.Review, error) {
	profile, err := roles.ProfileFor(p.cfg, roles.Reviewer)
	if err != nil {
		return findings.Review{}, err
	}
	prompt, err := p.render.Adjudication(render.AdjudicationData{
		Plan:         ph.Text,
		Candidates:   detection.Findings,
		GateResults:  p.gateResultsText(ph.Phase),
		Requirements: traceabilityText(checkRequirements(p.root, ph.Manifest.AllPaths(), extractRequirements(ph.Text))),
		Source:       p.sourceContext(ph.Manifest.AllPaths()),
		MaxFindings:  p.cfg.Review.MaxFindings,
		LineProtocol: p.lineProtocol(),
	})
	if err != nil {
		return findings.Review{}, err
	}
	seed := p.cfg.Review.DetectionSeed
	if seed == 0 {
		seed = 1
	}
	return p.structuredReview(ctx, ph.Phase, profile, prompt, 0, seed, "confirmed")
}

// structuredReview runs one schema-constrained review pass with exactly one
// regeneration on validation failure, then OUTPUT_MALFORMED. The pipeline
// never sees raw model text.
func (p *Pipeline) structuredReview(ctx context.Context, phase int, profile roles.Profile, prompt render.Prompt, temp float64, seed int, kind string) (findings.Review, error) {
	reg, err := roles.Registry(p.cfg, p.root, p.sprintDir, p.planDir)
	if err != nil {
		return findings.Review{}, err
	}
	modes := p.structuredModes()
	lastErr := ""
	raw := ""
	baseUser := prompt.User
	for mi, mode := range modes {
		formatFallback := false
		var schema []byte
		if mode != "line" {
			schema = findings.ReviewSchema()
		}
		user := baseUser
		switch mode {
		case "line":
			if !strings.Contains(user, "Respond ONLY in this line protocol") {
				user += "\n\n" + findings.ReviewLineProtocol
			}
		case "json_object":
			user += "\n\n" + findings.ReviewJSONProtocol
		}
		for attempt := 1; attempt <= 2; attempt++ {
			lp := &loop.Loop{
				Client:      p.chat,
				Log:         p.log,
				Role:        string(roles.Reviewer),
				Model:       profile.Model,
				Temperature: temp,
				Seed:        seed,
				Thinking:    profile.Thinking,
				MaxTokens:   p.cfg.LLM.MaxTokens,
				Tools:       reg[string(roles.Reviewer)],
				Phase:       phase,
				MaxTurns:    p.reviewerTurns(),
				Schema:      schema,
				SchemaMode:  mode,
				SchemaName:  "tgate_review",
				Checkpoint:  p.checkpoint,
				Steer:       p.takeSteer,
			}
			res, err := lp.Run(ctx, prompt.System, user)
			if err != nil {
				if errors.Is(err, ErrPaused) || ctx.Err() != nil {
					return findings.Review{}, err
				}
				if isFormatUnsupported(err) && mi < len(modes)-1 {
					if _, logErr := p.log.Append(state.Findings, phase, string(roles.Reviewer), map[string]any{
						"kind": "schema_fallback", "from": mode, "to": modes[mi+1], "error": truncate(err.Error(), 512),
					}); logErr != nil {
						return findings.Review{}, logErr
					}
					formatFallback = true
					break
				}
				return findings.Review{}, p.intervene(ctx, phase, EnvironmentFail, map[string]any{
					"stage": "review", "error": err.Error(), "mode": mode,
				}, "reviewer loop failed: "+err.Error())
			}
			raw = res.Text
			review, err := findings.ParseReview(raw)
			if err == nil {
				err = review.Validate(p.cfg.Review.MaxFindings)
			}
			if err == nil {
				if logErr := p.logFindings(phase, kind, review); logErr != nil {
					return findings.Review{}, logErr
				}
				return review, nil
			}
			lastErr = err.Error()
			if _, logErr := p.log.Append(state.Findings, phase, string(roles.Reviewer), map[string]any{
				"kind": "malformed", "attempt": attempt, "mode": mode, "error": lastErr, "raw": truncate(raw, 2048),
			}); logErr != nil {
				return findings.Review{}, logErr
			}
			if attempt == 1 {
				user = baseUser + "\n\nYour previous output failed semantic validation:\n" +
					lastErr + "\nReturn the corrected output only, in the required format."
			}
		}
		if !formatFallback {
			// A json_object endpoint may ignore the format and return prose;
			// let the next mode (line) try. A schema failure stops, preserving
			// the one-regeneration contract and the existing test budget.
			if mode == "json_object" || mode == "guided_json" {
				continue
			}
			break
		}
	}
	return findings.Review{}, p.intervene(ctx, phase, OutputMalformed, map[string]any{
		"stage": "review", "kind": kind, "error": lastErr, "raw": truncate(raw, 4096),
	}, "structured output failed validation: "+lastErr)
}

func (p *Pipeline) structuredModes() []string {
	switch p.cfg.LLM.StructuredOutput {
	case "line":
		return []string{"line"}
	case "json_object":
		return []string{"json_object", "line"}
	case "guided_json":
		return []string{"guided_json", "json_object", "line"}
	case "require", "json_schema":
		return []string{"json_schema", "line"}
	default: // auto
		return []string{"json_schema", "json_object", "line"}
	}
}

func isFormatUnsupported(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "response_format") ||
		strings.Contains(msg, "json_schema") ||
		strings.Contains(msg, "guided_json") ||
		strings.Contains(msg, "peg-native") ||
		strings.Contains(msg, "expected peg") ||
		strings.Contains(msg, "structured output") ||
		(strings.Contains(msg, "unsupported") && strings.Contains(msg, "format"))
}

func (p *Pipeline) logFindings(phase int, kind string, review findings.Review) error {
	_, err := p.log.Append(state.Findings, phase, string(roles.Reviewer), map[string]any{
		"kind":   kind,
		"review": review,
		"areas":  review.AreasReviewed,
		"count":  len(review.Findings),
	})
	return err
}

// resolveDetectionTemp implements the Decision 7 ladder, highest wins:
// live turn_control.json -> CLI -> attempt schedule -> project default. The
// resolved value is logged before detection, and a live override is logged
// as a second review_pending event with the final value.
func (p *Pipeline) resolveDetectionTemp(ctx context.Context, phase, passIndex int) (float64, int, error) {
	temp := p.cfg.DetectionTemp(passIndex)
	source := "default"
	if passIndex < len(p.cfg.Review.DetectionTempSchedule) {
		source = "schedule"
	}
	if p.opts.ReviewTemp != nil {
		temp = *p.opts.ReviewTemp
		source = "cli"
	}
	grace := p.cfg.Review.ReviewPendingGrace
	if _, err := p.log.Append(state.ReviewPending, phase, string(roles.Reviewer), map[string]any{
		"temp":   temp,
		"source": source,
		"grace":  grace,
		"pass":   passIndex,
	}); err != nil {
		return 0, 0, err
	}

	override, err := p.readTurnControl()
	if err != nil {
		return 0, 0, err
	}
	if override == nil && grace > 0 {
		deadline := time.Now().Add(time.Duration(grace) * time.Second)
		for time.Now().Before(deadline) {
			if err := p.checkpoint(ctx); err != nil {
				return 0, 0, err // pause is honored during the grace window
			}
			select {
			case <-ctx.Done():
				return 0, 0, ctx.Err()
			case <-time.After(100 * time.Millisecond):
			}
			override, err = p.readTurnControl()
			if err != nil {
				return 0, 0, err
			}
			if override != nil {
				break
			}
		}
	}
	if override != nil {
		temp = *override
		source = "live"
		if _, err := p.log.Append(state.ReviewPending, phase, string(roles.Reviewer), map[string]any{
			"temp":    temp,
			"source":  source,
			"grace":   grace,
			"pass":    passIndex,
			"updated": true,
		}); err != nil {
			return 0, 0, err
		}
	}

	seed := p.cfg.Review.DetectionSeed
	if seed == 0 {
		seed = int(time.Now().UnixNano() & 0x7fffffff)
		if seed == 0 {
			seed = 1
		}
	}
	return temp, seed, nil
}

// readTurnControl consumes the live sidecar. The file is deleted after any
// read — valid or not: an override applies to exactly one detection pass and
// must not linger and re-apply to later passes.
func (p *Pipeline) readTurnControl() (*float64, error) {
	path := filepath.Join(p.sprintDir, "turn_control.json")
	blob, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	_ = os.Remove(path)
	var data struct {
		DetectionTemp *float64 `json:"detection_temp"`
	}
	if err := json.Unmarshal(blob, &data); err != nil {
		// Invalid sidecars are ignored rather than allowed to corrupt a run;
		// the next review_pending event will show the unmodified temp.
		return nil, nil
	}
	if data.DetectionTemp == nil || *data.DetectionTemp < 0 || *data.DetectionTemp > 2 {
		return nil, nil
	}
	return data.DetectionTemp, nil
}

func (p *Pipeline) lineProtocol() bool {
	return p.cfg.LLM.StructuredOutput == "line"
}

func (p *Pipeline) findingsEvents(phase int, kind string) []state.Event {
	events, err := p.phaseEvents(phase)
	if err != nil {
		return nil
	}
	var out []state.Event
	for _, ev := range events {
		if ev.Type != state.Findings {
			continue
		}
		var data struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal(ev.Data, &data) == nil && data.Kind == kind {
			out = append(out, ev)
		}
	}
	return out
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n<truncated>"
}

// dedupeSameLocation is the enforceable part of root-cause suppression: two
// confirmed findings at the exact same line are one finding. The adjudication
// prompt does the semantic merge; this catches the mechanical duplicate.
func dedupeSameLocation(in []findings.Finding) []findings.Finding {
	rank := map[findings.Severity]int{"minor": 1, "major": 2, "blocker": 3}
	index := make(map[string]int, len(in))
	out := make([]findings.Finding, 0, len(in))
	for _, f := range in {
		key := f.Location
		if i, ok := index[key]; ok {
			if rank[f.Severity] > rank[out[i].Severity] {
				out[i] = f
			}
			continue
		}
		index[key] = len(out)
		out = append(out, f)
	}
	return out
}

func isPegFormatError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "peg-native") || strings.Contains(msg, "expected peg")
}
