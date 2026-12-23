// Package pipeline is the state machine: the seat that must not drift,
// implemented in code, not in a model (Decision 1). Models generate
// content; every transition here is deterministic, logged, and resumable.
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

	"tgate/internal/capabilities"
	"tgate/internal/config"
	"tgate/internal/gotchas"
	"tgate/internal/llm"
	"tgate/internal/planning"
	"tgate/internal/render"
	"tgate/internal/state"
)

type State string

const (
	Planning          State = "PLANNING"
	BuildPlanA        State = "BUILD_PLAN_A"
	Executing         State = "EXECUTING"
	GateSoft          State = "GATE_SOFT"
	Reviewing         State = "REVIEWING"
	Confirming        State = "CONFIRMING"
	FixB              State = "FIX_B"
	NextPhase         State = "NEXT_PHASE"
	GateExhausted     State = "GATE_EXHAUSTED"
	HumanIntervention State = "HUMAN_INTERVENTION"
)

// transitions is the v0.0 state machine: deterministic checks before
// probabilistic ones (GATE_SOFT precedes REVIEWING so nothing reviews code
// that does not compile), verdicts derived from schema-validated findings,
// and one fix channel through Builder B.
var transitions = map[State][]State{
	Planning:      {BuildPlanA, Executing},
	BuildPlanA:    {Executing},
	Executing:     {GateSoft},
	GateSoft:      {Reviewing, Confirming, FixB, GateExhausted},
	Reviewing:     {NextPhase, FixB, GateExhausted},
	Confirming:    {NextPhase, FixB, GateExhausted},
	FixB:          {Executing},
	NextPhase:     {Planning},
	GateExhausted: {HumanIntervention},
}

// Legal reports whether a transition is allowed. Everything the state
// machine does is inspectable: no hidden paths.
func Legal(from, to State) bool {
	if from == "" {
		return to == Planning || to == Executing
	}
	for _, t := range transitions[from] {
		if t == to {
			return true
		}
	}
	return false
}

// ErrPaused is a cooperative stop. State is whatever the log says; resume
// replays and continues. Pause is never taken inside a tool call.
var ErrPaused = errors.New("pipeline: paused")

// Intervention is a clean stop that needs a human. It is not a crash: the
// event log is complete and resume re-enters the interrupted stage.
type Intervention struct {
	Type    string
	Summary string
}

func (e *Intervention) Error() string {
	return fmt.Sprintf("intervention %s: %s", e.Type, e.Summary)
}

// Intervention types from the spec.
const (
	GateFailExhausted = "GATE_FAIL_EXHAUSTED"
	LoopDetected      = "LOOP_DETECTED"
	WrongDirection    = "WRONG_DIRECTION"
	PlanContradiction = "PLAN_CONTRADICTION"
	ScopeCreep        = "SCOPE_CREEP"
	EnvironmentFail   = "ENVIRONMENT_FAILURE"
	HumanOverride     = "HUMAN_OVERRIDE"
	OutputMalformed   = "OUTPUT_MALFORMED"
)

// maxTurns bounds one role loop. Hitting it is a harness stop, not a model
// verdict; the event log shows every turn that ran.
const maxTurns = 80

// Options select a sprint and an optional single phase.
type Options struct {
	Sprint     int
	Phase      int      // 0 = every phase in order
	ReviewTemp *float64 // CLI detection-temperature override (Decision 7)
}

// Pipeline runs one sprint. It owns dispatch; the TUI (v0.2) will only read
// the events it appends.
type Pipeline struct {
	cfg    *config.Config
	chat   llm.Streamer
	render *render.Renderer
	opts   Options

	root      string
	outDir    string
	sprintDir string
	planDir   string
	log       *state.Log
	events    string
	pauseFile string
	techStack string
	gotchaDB  *gotchas.DB
}

// New builds the real pipeline. Each role gets its own transport, so the
// planner can use a hosted API while the executor stays local.
func New(cfg *config.Config, opts Options) (*Pipeline, error) {
	router, err := modelRouter(cfg)
	if err != nil {
		return nil, err
	}
	return newPipeline(cfg, router, opts)
}

func modelRouter(cfg *config.Config) (*llm.RoleRouter, error) {
	roles := []string{"architect", "builder_a", "builder_b", "executor", "reviewer"}
	clients := make(map[string]llm.Streamer, len(roles))
	byModel := map[string]llm.Streamer{}
	for _, role := range roles {
		key, err := cfg.ResolveAPIKeyFor(role)
		if err != nil {
			return nil, err
		}
		client := llm.NewWithKey(cfg.EndpointFor(role), key)
		clients[role] = client
		if model := cfg.ModelFor(role); model != "" {
			if _, exists := byModel[model]; !exists {
				byModel[model] = client
			}
		}
	}
	return &llm.RoleRouter{Clients: clients, ByModel: byModel, Default: clients["executor"]}, nil
}

// NewWithChat injects the model transport. Tests use scripted doubles; the
// pipeline cannot tell the difference, which is the point.
func NewWithChat(cfg *config.Config, chat llm.Streamer, opts Options) (*Pipeline, error) {
	return newPipeline(cfg, chat, opts)
}

func newPipeline(cfg *config.Config, chat llm.Streamer, opts Options) (*Pipeline, error) {
	if chat == nil {
		return nil, fmt.Errorf("pipeline: model transport is required")
	}
	if err := cfg.ValidateForRun(); err != nil {
		return nil, err
	}
	root, err := cfg.ProjectRoot()
	if err != nil {
		return nil, fmt.Errorf("pipeline: project root: %w", err)
	}
	techStack, err := cfg.TechStack()
	if err != nil {
		return nil, err
	}
	if cache, cacheErr := capabilities.Load(); cacheErr == nil {
		for _, role := range []string{"architect", "builder_a", "builder_b", "executor", "reviewer"} {
			if err := capabilities.CheckRole(cache, role, cfg.EndpointFor(role), cfg.ModelFor(role)); err != nil {
				return nil, err
			}
		}
	}
	outDir := cfg.Output.Dir
	if !filepath.IsAbs(outDir) {
		outDir = filepath.Join(root, outDir)
	}
	outDir = filepath.Clean(outDir)
	rel, relErr := filepath.Rel(root, outDir)
	if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("pipeline: output dir %s must live inside the project root %s", outDir, root)
	}
	sprintDir := filepath.Join(outDir, fmt.Sprintf("sprint_%d", opts.Sprint))
	return &Pipeline{
		cfg:       cfg,
		chat:      chat,
		render:    render.New(root),
		opts:      opts,
		root:      root,
		outDir:    outDir,
		sprintDir: sprintDir,
		planDir:   filepath.Join(outDir, "plan"),
		events:    filepath.Join(sprintDir, "events.jsonl"),
		pauseFile: filepath.Join(sprintDir, "pause"),
		techStack: techStack,
	}, nil
}

// Run executes the sprint. On pause it returns ErrPaused; on an intervention
// it returns *Intervention. Both leave a complete, replayable log.
func (p *Pipeline) Run(ctx context.Context) error {
	if p.opts.Sprint < 1 {
		return fmt.Errorf("pipeline: sprint number must be positive")
	}
	if err := os.MkdirAll(filepath.Join(p.sprintDir, "artifacts"), 0o755); err != nil {
		return err
	}
	if p.cfg.Gotchas.Enabled {
		dbPath, err := p.cfg.GotchasDBPath()
		if err != nil {
			return err
		}
		db, err := gotchas.Open(dbPath)
		if err != nil {
			return fmt.Errorf("pipeline: gotchas: %w", err)
		}
		p.gotchaDB = db
		defer db.Close()
	}
	phases, err := planning.DiscoverPhases(p.planDir, p.opts.Sprint)
	if err != nil {
		return err
	}
	ordered, err := planning.OrderPhases(phases, p.cfg.Pipeline.Reorder())
	if err != nil {
		return fmt.Errorf("pipeline: reorder: %w", err)
	}
	phases = ordered
	if p.opts.Phase > 0 {
		var selected []planning.PhasePlan
		for _, ph := range phases {
			if ph.Phase == p.opts.Phase {
				selected = append(selected, ph)
			}
		}
		if len(selected) == 0 {
			return fmt.Errorf("pipeline: sprint %d has no phase %d", p.opts.Sprint, p.opts.Phase)
		}
		phases = selected
	}

	log, err := state.Open(p.events)
	if err != nil {
		return err
	}
	if log.TornTail {
		return fmt.Errorf("pipeline: %s ends in a torn event line; refusing to resume (inspect the log first)", p.events)
	}
	p.log = log
	d, err := p.derive()
	if err != nil {
		return err
	}
	if d.SprintEnd {
		fmt.Printf("sprint %d is already complete (%d events)\n", p.opts.Sprint, d.Events)
		return nil
	}
	if err := p.applyDecision(ctx, d); err != nil {
		return err
	}
	if !d.SprintStart {
		if _, err := p.log.Append(state.SprintStart, 0, "", map[string]any{
			"schema_version": state.SchemaVersion,
			"sprint":         p.opts.Sprint,
			"mode":           p.cfg.Pipeline.Mode,
		}); err != nil {
			return err
		}
	}
	if err := p.checkpoint(ctx); err != nil {
		return err
	}

	for _, ph := range phases {
		if d.SprintEnd {
			break
		}
		if d.Phase > ph.Phase {
			continue
		}
		if d.Phase == ph.Phase && d.PhaseDone {
			continue
		}
		if d.Phase != ph.Phase {
			if _, err := p.log.Append(state.PhaseStart, ph.Phase, "", map[string]any{
				"file": filepath.Base(ph.Path),
			}); err != nil {
				return err
			}
			d.Phase = ph.Phase
			d.PhaseActive = true
			d.PhaseDone = false
			d.Stage = ""
			d.StageKind = ""
			d.Attempts = 0
		}
		if err := p.runPhase(ctx, ph, d); err != nil {
			var iv *Intervention
			if errors.As(err, &iv) {
				// A terminal intervention is a recorded outcome too: "failed
				// cleanly" is a pass per the acceptance criteria.
				p.recordHistory(ctx, false, iv.Type)
			}
			return err
		}
		d.PhaseDone = true
		d.Stage = ""
		d.StageKind = ""
	}
	if p.opts.Phase > 0 {
		return nil // a selected phase is not the whole sprint
	}
	if _, err := p.log.Append(state.SprintEnd, 0, "", map[string]any{
		"schema_version": state.SchemaVersion,
		"sprint":         p.opts.Sprint,
		"phases":         len(phases),
	}); err != nil {
		return err
	}
	p.recordHistory(ctx, true, "passed")
	return nil
}

func (p *Pipeline) runPhase(ctx context.Context, ph planning.PhasePlan, d *state.DerivedState) error {
	stage := State(d.Stage)
	kind := d.StageKind
	attempts := d.Attempts
	if stage == "" {
		if err := p.enter(ph.Phase, "", Planning, "", attempts); err != nil {
			return err
		}
		stage = Planning
	}

	for {
		if err := p.checkpoint(ctx); err != nil {
			return err
		}
		switch stage {
		case Planning:
			if p.cfg.Pipeline.Mode == "precise" && ph.FromSprint {
				newPh, err := p.buildPhasePlan(ctx, ph)
				if err != nil {
					return err
				}
				ph = newPh
				if err := p.enter(ph.Phase, Planning, BuildPlanA, "builder_a", attempts); err != nil {
					return err
				}
				stage = BuildPlanA
				continue
			}
			if err := p.preflight(ctx, ph); err != nil {
				return err
			}
			if err := p.enter(ph.Phase, Planning, Executing, "initial", attempts); err != nil {
				return err
			}
			stage, kind = Executing, "initial"

		case BuildPlanA:
			if err := p.preflight(ctx, ph); err != nil {
				return err
			}
			if err := p.enter(ph.Phase, BuildPlanA, Executing, "initial", attempts); err != nil {
				return err
			}
			stage, kind = Executing, "initial"

		case Executing:
			if err := p.execute(ctx, ph, kind); err != nil {
				return err
			}
			if err := p.enter(ph.Phase, Executing, GateSoft, kind, attempts); err != nil {
				return err
			}
			stage = GateSoft

		case GateSoft:
			passed, err := p.runGates(ctx, ph.Phase)
			if err != nil {
				return err
			}
			if !passed {
				if name, tail, repeated := p.repeatedGateFailure(ph.Phase); repeated {
					_ = p.logMetrics(ph.Phase, false, attempts, "FAILED")
					return p.intervene(ctx, ph.Phase, LoopDetected, map[string]any{
						"gate": name, "output_tail": tail, "attempts": attempts,
					}, "the same gate failure repeated; deterministic work belongs to code, not another fix cycle")
				}
				if attempts >= p.cfg.Pipeline.MaxGateAttempts {
					if err := p.enter(ph.Phase, stage, GateExhausted, "gate", attempts); err != nil {
						return err
					}
					stage = GateExhausted
					continue
				}
				attempts++
				if err := p.enter(ph.Phase, stage, FixB, "gate", attempts); err != nil {
					return err
				}
				stage = FixB
				continue
			}
			next := Reviewing
			if kind == "fix" && len(p.lastFindings(ph.Phase, "confirmed", "confirmation").Findings) > 0 {
				next = Confirming
			}
			if err := p.enter(ph.Phase, GateSoft, next, kind, attempts); err != nil {
				return err
			}
			stage = next

		case Reviewing:
			verdict, err := p.review(ctx, ph)
			if err != nil {
				return err
			}
			if verdict == "FAILED" {
				if attempts >= p.cfg.Pipeline.MaxGateAttempts {
					if err := p.enter(ph.Phase, stage, GateExhausted, "review", attempts); err != nil {
						return err
					}
					stage = GateExhausted
					continue
				}
				attempts++
				if err := p.enter(ph.Phase, stage, FixB, "review", attempts); err != nil {
					return err
				}
				stage = FixB
				continue
			}
			if err := p.enter(ph.Phase, Reviewing, NextPhase, "passed", attempts); err != nil {
				return err
			}
			return p.endPhase(ph, true, attempts, verdict)

		case Confirming:
			verdict, err := p.confirm(ctx, ph)
			if err != nil {
				return err
			}
			if verdict == "FAILED" {
				if attempts >= p.cfg.Pipeline.MaxGateAttempts {
					if err := p.enter(ph.Phase, stage, GateExhausted, "confirmation", attempts); err != nil {
						return err
					}
					stage = GateExhausted
					continue
				}
				attempts++
				if err := p.enter(ph.Phase, stage, FixB, "confirmation", attempts); err != nil {
					return err
				}
				stage = FixB
				continue
			}
			if err := p.enter(ph.Phase, Confirming, NextPhase, "passed", attempts); err != nil {
				return err
			}
			return p.endPhase(ph, true, attempts, verdict)

		case FixB:
			if _, err := p.buildFixPlan(ctx, ph, attempts); err != nil {
				return err
			}
			if err := p.enter(ph.Phase, FixB, Executing, "fix", attempts); err != nil {
				return err
			}
			kind = "fix"
			stage = Executing

		case NextPhase:
			// Resume seam: a crash between enter(->NEXT_PHASE) and phase_end
			// lands here on replay; the verdict is already in the log.
			return p.endPhase(ph, true, attempts, d.LastVerdict)

		case GateExhausted:
			if err := p.logMetrics(ph.Phase, false, attempts, "FAILED"); err != nil {
				return err
			}
			return p.intervene(ctx, ph.Phase, GateFailExhausted, map[string]any{
				"attempts": attempts,
				"stage":    string(stage),
			}, fmt.Sprintf("attempt budget exhausted after %d fix cycles", attempts))

		default:
			return fmt.Errorf("pipeline: phase %d: unknown stage %q", ph.Phase, stage)
		}
	}
}

func (p *Pipeline) enter(phase int, from, to State, kind string, attempt int) error {
	if !Legal(from, to) {
		return fmt.Errorf("pipeline: illegal transition %s -> %s", from, to)
	}
	_, err := p.log.Append(state.Stage, phase, "", state.StageData{
		From:    string(from),
		To:      string(to),
		Kind:    kind,
		Attempt: attempt,
	})
	return err
}

func (p *Pipeline) endPhase(ph planning.PhasePlan, passed bool, attempts int, verdict string) error {
	if _, err := p.log.Append(state.PhaseEnd, ph.Phase, "", map[string]any{
		"passed":   passed,
		"attempts": attempts,
		"verdict":  verdict,
		"file":     filepath.Base(ph.Path),
	}); err != nil {
		return err
	}
	return p.logMetrics(ph.Phase, passed, attempts, verdict)
}

func (p *Pipeline) intervene(ctx context.Context, phase int, typ string, data map[string]any, summary string) error {
	if data == nil {
		data = map[string]any{}
	}
	data["type"] = typ
	data["summary"] = summary
	switch typ {
	case WrongDirection, PlanContradiction, ScopeCreep:
		downstream, derr := planning.MarkDirty(p.outDir, p.planDir,
			fmt.Sprintf("sprint_%d", p.opts.Sprint), typ+": "+summary)
		if derr != nil {
			data["dirty_error"] = derr.Error()
		} else {
			data["dirty"] = downstream
		}
	}
	if p.cfg.Gotchas.Enabled {
		id, gerr := p.captureFailure(ctx, phase, "intervention:"+typ,
			summary+"\ncontext: "+fmt.Sprintf("%v", data))
		if gerr != nil {
			data["gotcha_error"] = gerr.Error()
		} else if id > 0 {
			data["gotcha_id"] = id
		}
	}
	if _, err := p.log.Append(state.Intervention, phase, "", data); err != nil {
		return err
	}
	return &Intervention{Type: typ, Summary: summary}
}

// captureFailure asks the small summarizer to turn a failure into one durable
// gotcha and records the outcome in the sprint log. Capture is best-effort by
// design: a summarizer outage must not hide the intervention itself, so the
// error is recorded rather than returned.
func (p *Pipeline) captureFailure(ctx context.Context, phase int, source, text string) (int64, error) {
	if !p.cfg.Gotchas.Enabled || p.gotchaDB == nil {
		return 0, nil
	}
	completer, ok := p.chat.(gotchas.Completer)
	if !ok {
		return 0, fmt.Errorf("gotchas: model transport has no non-streaming Complete")
	}
	model := p.cfg.CaptureModel()
	if model == "" {
		return 0, fmt.Errorf("gotchas: no capture model assigned")
	}
	timeout := p.cfg.Gotchas.CaptureTimeoutSeconds
	if timeout <= 0 {
		timeout = 120
	}
	cctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	g, err := p.gotchaDB.Capture(cctx, completer, model, p.techStack,
		fmt.Sprintf("sprint_%d", p.opts.Sprint), source, text)
	data := map[string]any{"source": source}
	if err != nil {
		data["error"] = err.Error()
	} else {
		data["gotcha_id"] = g.ID
		data["what"] = g.What
	}
	if _, logErr := p.log.Append(state.GotchaCaptured, phase, "", data); logErr != nil {
		return 0, logErr
	}
	if err != nil {
		return 0, err
	}
	return g.ID, nil
}

// checkpoint is the cooperative pause seam: between turns, before tool
// calls, and before gates. It is never consulted inside a tool call.
func (p *Pipeline) checkpoint(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := os.Stat(p.pauseFile); err == nil {
		return ErrPaused
	}
	return nil
}

func (p *Pipeline) derive() (*state.DerivedState, error) {
	f, err := os.Open(p.events)
	if err != nil {
		if os.IsNotExist(err) {
			return &state.DerivedState{}, nil
		}
		return nil, err
	}
	defer f.Close()
	events, torn, err := state.ScanTolerant(f)
	if err != nil {
		return nil, err
	}
	if torn {
		return nil, fmt.Errorf("pipeline: torn event tail in %s", p.events)
	}
	d := state.Derive(events)
	return &d, nil
}

// PauseRequest writes the cooperative-pause marker. The pipeline notices it
// at the next checkpoint and stops cleanly.
func PauseRequest(sprintDir string) error {
	if err := os.MkdirAll(sprintDir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(sprintDir, "pause"), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644)
}

// ClearPause removes the marker before a resume.
func ClearPause(sprintDir string) error {
	err := os.Remove(filepath.Join(sprintDir, "pause"))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// takeSteer consumes the human steering sidecar. It is called by each role
// loop just before the next model turn; an idle pipeline leaves the file for
// the next resume.
func (p *Pipeline) takeSteer() string {
	path := filepath.Join(p.sprintDir, "steer.json")
	blob, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	_ = os.Remove(path)
	var d struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(blob, &d) != nil {
		return ""
	}
	return strings.TrimSpace(d.Message)
}

func (p *Pipeline) builderTurns() int {
	if v := p.cfg.Pipeline.MaxBuilderTurns; v > 0 {
		return v
	}
	return 12
}

func (p *Pipeline) fixTurns() int {
	if v := p.cfg.Pipeline.MaxFixTurns; v > 0 {
		return v
	}
	return 8
}

func (p *Pipeline) reviewerTurns() int {
	if v := p.cfg.Pipeline.MaxReviewerTurns; v > 0 {
		return v
	}
	return 8
}
