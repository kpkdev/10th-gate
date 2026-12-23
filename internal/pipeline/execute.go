package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"tgate/internal/findings"
	"tgate/internal/gates"
	"tgate/internal/loop"
	"tgate/internal/planning"
	"tgate/internal/render"
	"tgate/internal/roles"
	"tgate/internal/state"
)

func (p *Pipeline) preflight(ctx context.Context, ph planning.PhasePlan) error {
	plannedHash := p.plannedSpecHash()
	currentHash := p.currentSpecHash()
	result := planning.Preflight(p.root, &ph.Manifest, p.sprintCompleted, currentHash, plannedHash)
	data := map[string]any{
		"phase":             ph.Phase,
		"paths":             ph.Manifest.AllPaths(),
		"create":            ph.Manifest.Create,
		"modify":            ph.Manifest.Modify,
		"problems":          result.Problems,
		"dirty":             result.Dirty(),
		"spec_hash":         currentHash,
		"planned_spec_hash": plannedHash,
	}
	if _, err := p.log.Append(state.PlanPreflightResult, ph.Phase, "", data); err != nil {
		return err
	}
	if result.Dirty() {
		return p.intervene(ctx, ph.Phase, PlanContradiction, data,
			"L0 preflight failed: "+strings.Join(result.Problems, "; "))
	}
	return nil
}

// currentSpecHash hashes the spec the planner read. An absent spec is not an
// error: hand-written phase plans predate the planner and stay valid.
func (p *Pipeline) currentSpecHash() string {
	path := p.cfg.SpecPath()
	if !filepath.IsAbs(path) {
		path = filepath.Join(p.root, path)
	}
	blob, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(blob)
	return hex.EncodeToString(sum[:])
}

// plannedSpecHash reads the hash recorded by the latest plan_rendered event
// for this sprint. No event means no comparable plan; the check is skipped.
func (p *Pipeline) plannedSpecHash() string {
	events, err := p.allEvents()
	if err != nil {
		return ""
	}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type != state.PlanRendered {
			continue
		}
		var data struct {
			SpecHash string `json:"spec_hash"`
		}
		if json.Unmarshal(events[i].Data, &data) == nil && data.SpecHash != "" {
			return data.SpecHash
		}
	}
	return ""
}

func (p *Pipeline) allEvents() ([]state.Event, error) {
	f, err := os.Open(p.events)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	events, _, err := state.ScanTolerant(f)
	return events, err
}

func (p *Pipeline) sprintCompleted(sprint string) bool {
	path := filepath.Join(p.outDir, sprint, "events.jsonl")
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	events, _, err := state.ScanTolerant(f)
	if err != nil {
		return false
	}
	return state.Derive(events).SprintEnd
}

// execute runs the Executor for one phase pass. kind is "initial" or "fix".
// The tool registry already limits it to the single-writer set; the scope
// check afterwards is a deterministic diff, not a judgment call.
func (p *Pipeline) execute(ctx context.Context, ph planning.PhasePlan, kind string) error {
	profile, err := roles.ProfileFor(p.cfg, roles.Executor)
	if err != nil {
		return err
	}
	reg, err := roles.Registry(p.cfg, p.root, p.sprintDir, p.planDir)
	if err != nil {
		return err
	}
	var prompt render.Prompt
	if kind == "fix" {
		plan, err := p.latestFixPlan(ph.Phase)
		if err != nil {
			return p.intervene(ctx, ph.Phase, EnvironmentFail, map[string]any{"error": err.Error()},
				"fix plan is missing; cannot apply the fix cycle")
		}
		found := p.lastFindings(ph.Phase, "confirmed", "confirmation")
		data := render.ExecutorFixData{
			FixPlan:      plan.Text,
			Findings:     found.Findings,
			Paths:        ph.Manifest.AllPaths(),
			ExitCriteria: ph.Manifest.ExitCriteria,
			GateCommands: p.gateCommands(),
			ChunkLines:   p.cfg.Pipeline.ChunkSizeLines,
			Attempt:      p.lastFixAttempt(ph.Phase),
		}
		prompt, err = p.render.ExecutorFix(data)
		if err != nil {
			return err
		}
	} else {
		resumed := p.countTurnStarts(ph.Phase, "executor") > 0
		prompt, err = p.render.ExecutorInitial(render.ExecutorData{
			Plan:         ph.Text,
			Paths:        ph.Manifest.AllPaths(),
			ExitCriteria: ph.Manifest.ExitCriteria,
			GateCommands: p.gateCommands(),
			ChunkLines:   p.cfg.Pipeline.ChunkSizeLines,
			Resumed:      resumed,
		})
		if err != nil {
			return err
		}
	}

	maxTurns := p.cfg.Pipeline.MaxExecutorTurns
	if maxTurns <= 0 {
		maxTurns = 80
	}
	lp := &loop.Loop{
		Client:      p.chat,
		Log:         p.log,
		Role:        string(roles.Executor),
		Model:       profile.Model,
		Temperature: profile.Temperature,
		Thinking:    profile.Thinking,
		MaxTokens:   p.cfg.LLM.MaxTokens,
		Tools:       reg[string(roles.Executor)],
		Phase:       ph.Phase,
		MaxTurns:    maxTurns,
		Checkpoint:  p.checkpoint,
		Steer:       p.takeSteer,
	}
	res, err := lp.Run(ctx, prompt.System, prompt.User)
	if err != nil {
		if errors.Is(err, ErrPaused) || ctx.Err() != nil {
			return err
		}
		if errors.Is(err, loop.ErrLoop) {
			return p.intervene(ctx, ph.Phase, LoopDetected, map[string]any{"stage": kind, "error": err.Error()},
				"executor repeated the same tool calls: "+err.Error())
		}
		return p.intervene(ctx, ph.Phase, EnvironmentFail, map[string]any{"stage": kind, "error": err.Error()},
			"executor loop failed: "+err.Error())
	}
	return p.scopeCheck(ctx, ph, res, kind)
}

// gateCommands are the only external commands the Executor may invoke besides
// the project allowlist. The allowlist enforces them exactly; the prompt only
// tells the model what is available.
func (p *Pipeline) gateCommands() []string {
	return []string{
		strings.Join(p.cfg.Gates.Compile, " "),
		strings.Join(p.cfg.Gates.Test, " "),
	}
}

func (p *Pipeline) scopeCheck(ctx context.Context, ph planning.PhasePlan, res *loop.Result, kind string) error {
	// The scope check is a diff, not a judgment: the executor's successful
	// write/edit calls, unioned with the work tree's actual git status, so a
	// change that arrived through an allowlisted build command is still seen.
	changed := changedSourcePaths(res.ToolCalls, p.root, p.outDir)
	changed = unionStrings(changed, gitChangedPaths(p.root, p.outDir))
	violations := planning.ScopeViolations(p.root, ph.Manifest.AllPaths(), changed)
	data := map[string]any{
		"stage":      kind,
		"changed":    changed,
		"violations": violations,
		"passed":     len(violations) == 0,
	}
	if _, err := p.log.Append(state.ScopeCheck, ph.Phase, "", data); err != nil {
		return err
	}
	if len(violations) > 0 {
		return p.intervene(ctx, ph.Phase, ScopeCreep, data,
			"source writes outside the phase manifest: "+strings.Join(violations, ", "))
	}
	return nil
}

func changedSourcePaths(records []loop.ToolRecord, root, outDir string) []string {
	relOut, _ := filepath.Rel(root, outDir)
	relOut = filepath.ToSlash(relOut)
	seen := map[string]bool{}
	var out []string
	for _, rec := range records {
		if rec.Tool != "write" && rec.Tool != "edit" {
			continue
		}
		if rec.Err != "" {
			continue // a refused write changed nothing; don't cry scope creep
		}
		path := rec.Path
		if path == "" {
			continue
		}
		path = filepath.ToSlash(filepath.Clean(path))
		if relOut != "" && !strings.HasPrefix(relOut, "..") &&
			(path == relOut || strings.HasPrefix(path, relOut+"/")) {
			continue // artifacts, not source
		}
		if !seen[path] {
			seen[path] = true
			out = append(out, path)
		}
	}
	sort.Strings(out)
	return out
}

func unionStrings(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range a {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range b {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// gitChangedPaths returns the work tree's changed paths (staged, unstaged,
// untracked; renames resolve to the new name) via git status. It returns nil
// when git is unavailable or root is not a work tree — the tool-record diff
// above still applies. Harness-side exec of git is not the model tool layer;
// the no-shell law is about model-invoked processes.
func gitChangedPaths(root, outDir string) []string {
	if _, err := exec.LookPath("git"); err != nil {
		return nil
	}
	probe := exec.Command("git", "-C", root, "rev-parse", "--is-inside-work-tree")
	probe.Env = sanitizedEnvList()
	if out, err := probe.Output(); err != nil || strings.TrimSpace(string(out)) != "true" {
		return nil
	}
	cmd := exec.Command("git", "-C", root, "status", "--porcelain=v1", "--untracked-files=all")
	cmd.Env = sanitizedEnvList()
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	relOut, _ := filepath.Rel(root, outDir)
	relOut = filepath.ToSlash(relOut)
	seen := map[string]bool{}
	var paths []string
	for _, line := range strings.Split(string(out), "\n") {
		if len(line) < 4 {
			continue
		}
		p := line[3:]
		if i := strings.Index(p, " -> "); i >= 0 {
			p = p[i+4:] // rename: the new name is what matters
		}
		p = filepath.ToSlash(filepath.Clean(p))
		if p == ".git" || strings.HasPrefix(p, ".git/") {
			continue
		}
		if relOut != "" && !strings.HasPrefix(relOut, "..") &&
			(p == relOut || strings.HasPrefix(p, relOut+"/")) {
			continue // sprint artifacts, not source
		}
		if !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	return paths
}

func sanitizedEnvList() []string {
	keep := []string{"PATH", "HOME", "TMPDIR", "LANG", "LC_ALL", "GIT_CONFIG_NOSYSTEM", "HOME"}
	var env []string
	for _, key := range keep {
		if v, ok := os.LookupEnv(key); ok && v != "" {
			env = append(env, key+"="+v)
		}
	}
	return env
}

// runGates executes compile then test. Exit code is the truth; the output is
// recorded as a label-bearing tail, never parsed for success.
func (p *Pipeline) runGates(ctx context.Context, phase int) (bool, error) {
	for _, gate := range []struct {
		name string
		argv []string
	}{
		{"compile", p.cfg.Gates.Compile},
		{"test", p.cfg.Gates.Test},
	} {
		if err := p.checkpoint(ctx); err != nil {
			return false, err
		}
		if _, err := p.log.Append(state.GateStart, phase, "", map[string]any{
			"name": gate.name,
			"argv": gate.argv,
		}); err != nil {
			return false, err
		}
		res, err := gates.Run(ctx, gate.name, p.root, gate.argv, 0)
		if err != nil {
			if ctx.Err() != nil {
				return false, ctx.Err()
			}
			return false, p.intervene(ctx, phase, EnvironmentFail, map[string]any{
				"gate": gate.name, "error": err.Error(),
			}, "gate failed to execute: "+err.Error())
		}
		if _, err := p.log.Append(state.GateResult, phase, "", map[string]any{
			"name":        gate.name,
			"exit_code":   res.ExitCode,
			"passed":      res.Passed,
			"duration_ms": res.Duration.Milliseconds(),
			"output_tail": res.OutputTail,
			"argv":        gate.argv,
		}); err != nil {
			return false, err
		}
		if !res.Passed {
			if p.cfg.Gotchas.Enabled {
				_, _ = p.captureFailure(ctx, phase, "gate:"+gate.name,
					gate.name+" gate failed with exit "+fmt.Sprint(res.ExitCode)+":\n"+res.OutputTail)
			}
			return false, nil
		}
	}
	return true, nil
}

// --- event-derived facts --------------------------------------------------

type fixPlanEvent struct {
	Path string `json:"path"`
	Text string
}

func (p *Pipeline) latestFixPlan(phase int) (fixPlanEvent, error) {
	events, err := p.phaseEvents(phase)
	if err != nil {
		return fixPlanEvent{}, err
	}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type != state.FixPlan {
			continue
		}
		var data struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(events[i].Data, &data); err != nil {
			return fixPlanEvent{}, err
		}
		abs := data.Path
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(p.root, filepath.FromSlash(data.Path))
		}
		blob, err := os.ReadFile(abs)
		if err != nil {
			return fixPlanEvent{}, fmt.Errorf("fix plan %s: %w", data.Path, err)
		}
		return fixPlanEvent{Path: data.Path, Text: string(blob)}, nil
	}
	return fixPlanEvent{}, fmt.Errorf("no fix_plan event for phase %d", phase)
}

func (p *Pipeline) lastFixAttempt(phase int) int {
	events, err := p.phaseEvents(phase)
	if err != nil {
		return 1
	}
	attempt := 0
	for _, ev := range events {
		if ev.Type != state.FixPlan {
			continue
		}
		var data struct {
			Attempt int `json:"attempt"`
		}
		if json.Unmarshal(ev.Data, &data) == nil && data.Attempt > attempt {
			attempt = data.Attempt
		}
	}
	if attempt == 0 {
		return 1
	}
	return attempt
}

func (p *Pipeline) lastFindings(phase int, kinds ...string) findings.Review {
	events, err := p.phaseEvents(phase)
	if err != nil {
		return findings.Review{}
	}
	want := map[string]bool{}
	for _, k := range kinds {
		want[k] = true
	}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type != state.Findings {
			continue
		}
		var data struct {
			Kind   string          `json:"kind"`
			Review json.RawMessage `json:"review"`
		}
		if json.Unmarshal(events[i].Data, &data) != nil || !want[data.Kind] {
			continue
		}
		var r findings.Review
		if json.Unmarshal(data.Review, &r) == nil {
			return r
		}
	}
	return findings.Review{}
}

func (p *Pipeline) gateResultsText(phase int) string {
	events, err := p.phaseEvents(phase)
	if err != nil {
		return "(no gate results)"
	}
	type res struct {
		name   string
		code   int
		passed bool
		tail   string
	}
	latest := map[string]res{}
	order := []string{}
	for _, ev := range events {
		if ev.Type != state.GateResult {
			continue
		}
		var data struct {
			Name       string `json:"name"`
			ExitCode   int    `json:"exit_code"`
			Passed     bool   `json:"passed"`
			OutputTail string `json:"output_tail"`
		}
		if json.Unmarshal(ev.Data, &data) != nil {
			continue
		}
		if _, ok := latest[data.Name]; !ok {
			order = append(order, data.Name)
		}
		latest[data.Name] = res{data.Name, data.ExitCode, data.Passed, data.OutputTail}
	}
	if len(order) == 0 {
		return "(no gate results)"
	}
	var b strings.Builder
	for _, name := range order {
		r := latest[name]
		if r.passed {
			// A passing gate contributes status, not a wall of build output. The
			// reviewer needs evidence for failures; success is a fact. A short
			// tail (eval fixtures) is still shown, capped small.
			tail := r.tail
			if len(tail) > 512 {
				tail = tail[:512]
			}
			if strings.TrimSpace(tail) != "" {
				fmt.Fprintf(&b, "### %s: exit=%d passed=true\n%s\n", r.name, r.code, tail)
			} else {
				fmt.Fprintf(&b, "### %s: exit=%d passed=true\n", r.name, r.code)
			}
			continue
		}
		tail := r.tail
		if len(tail) > 4096 {
			tail = "..." + tail[len(tail)-4096:]
		}
		fmt.Fprintf(&b, "### %s: exit=%d passed=false\n%s\n", r.name, r.code, tail)
	}
	return b.String()
}

// sourceContext gives the reviewer the changed files, capped. The reviewer
// also has read/glob/grep; this is the starting evidence, not a substitute.
func (p *Pipeline) sourceContext(paths []string) string {
	const totalCap = 96 * 1024
	const fileCap = 48 * 1024
	var b strings.Builder
	remaining := totalCap
	addFile := func(rel string) {
		if remaining <= 0 || b.Len() >= totalCap {
			return
		}
		abs := filepath.Join(p.root, filepath.FromSlash(rel))
		info, err := os.Stat(abs)
		if err != nil || info.IsDir() {
			return
		}
		blob, err := os.ReadFile(abs)
		if err != nil {
			return
		}
		if len(blob) > fileCap {
			blob = blob[:fileCap]
		}
		if len(blob) > remaining {
			blob = blob[:remaining]
		}
		fmt.Fprintf(&b, "### %s\n%s\n", rel, string(blob))
		remaining -= len(blob)
	}
	for _, rel := range paths {
		abs := filepath.Join(p.root, filepath.FromSlash(rel))
		info, err := os.Stat(abs)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			addFile(rel)
			continue
		}
		count := 0
		_ = filepath.WalkDir(abs, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || count >= 40 {
				return nil
			}
			if strings.Contains(path, string(filepath.Separator)+".git"+string(filepath.Separator)) {
				return nil
			}
			relPath, err := filepath.Rel(p.root, path)
			if err != nil {
				return nil
			}
			addFile(filepath.ToSlash(relPath))
			count++
			return nil
		})
	}
	if b.Len() == 0 {
		return "(no files present at the declared paths)"
	}
	return b.String()
}

func (p *Pipeline) countTurnStarts(phase int, role string) int {
	events, err := p.phaseEvents(phase)
	if err != nil {
		return 0
	}
	n := 0
	for _, ev := range events {
		if ev.Type == state.TurnStart && ev.Role == role {
			n++
		}
	}
	return n
}

func (p *Pipeline) phaseEvents(phase int) ([]state.Event, error) {
	f, err := os.Open(p.events)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	all, _, err := state.ScanTolerant(f)
	if err != nil {
		return nil, err
	}
	var out []state.Event
	for _, ev := range all {
		if ev.Phase == phase {
			out = append(out, ev)
		}
	}
	return out, nil
}

// repeatedGateFailure detects the same non-empty gate output twice without a
// success in between. That is a loop, not a fix cycle: the state machine
// stops instead of burning another attempt.
func (p *Pipeline) repeatedGateFailure(phase int) (name, tail string, repeated bool) {
	events, err := p.phaseEvents(phase)
	if err != nil {
		return "", "", false
	}
	last := map[string]string{}
	for _, ev := range events {
		if ev.Type != state.GateResult {
			continue
		}
		var data struct {
			Name       string `json:"name"`
			Passed     bool   `json:"passed"`
			OutputTail string `json:"output_tail"`
		}
		if json.Unmarshal(ev.Data, &data) != nil {
			continue
		}
		if data.Passed {
			delete(last, data.Name)
			continue
		}
		if data.OutputTail != "" && last[data.Name] == data.OutputTail {
			return data.Name, data.OutputTail, true
		}
		last[data.Name] = data.OutputTail
	}
	return "", "", false
}
