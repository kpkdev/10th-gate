package planning

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"tgate/internal/config"
	"tgate/internal/gotchas"
	"tgate/internal/llm"
	"tgate/internal/loop"
	"tgate/internal/render"
	"tgate/internal/roles"
	"tgate/internal/state"
)

// ReplanOptions select the sprint file to revise.
type ReplanOptions struct {
	Sprint   int
	SpecPath string
}

// PlanDelta is the auditable difference between the old and revised manifest.
type PlanDelta struct {
	PathsAdded          []string `json:"paths_added,omitempty"`
	PathsRemoved        []string `json:"paths_removed,omitempty"`
	CreateAdded         []string `json:"create_added,omitempty"`
	CreateRemoved       []string `json:"create_removed,omitempty"`
	ModifyAdded         []string `json:"modify_added,omitempty"`
	ModifyRemoved       []string `json:"modify_removed,omitempty"`
	ExitCriteriaAdded   []string `json:"exit_criteria_added,omitempty"`
	ExitCriteriaRemoved []string `json:"exit_criteria_removed,omitempty"`
	DependsAdded        []string `json:"depends_on_added,omitempty"`
	DependsRemoved      []string `json:"depends_on_removed,omitempty"`
}

// BindingChanged reports whether a human must approve the delta.
func (d PlanDelta) BindingChanged() bool {
	return len(d.ExitCriteriaAdded)+len(d.ExitCriteriaRemoved)+len(d.DependsAdded)+len(d.DependsRemoved) > 0
}

func (d PlanDelta) Empty() bool {
	return len(d.PathsAdded)+len(d.PathsRemoved)+len(d.CreateAdded)+len(d.CreateRemoved)+
		len(d.ModifyAdded)+len(d.ModifyRemoved)+len(d.ExitCriteriaAdded)+len(d.ExitCriteriaRemoved)+
		len(d.DependsAdded)+len(d.DependsRemoved) == 0
}

// ReplanResult is what the CLI reports.
type ReplanResult struct {
	Sprint         int
	Path           string
	ProposalPath   string
	Manifest       Manifest
	Delta          PlanDelta
	BindingChanged bool
}

// Replan regenerates one sprint file under the Decision 9 precedence. A
// binding delta is written as a proposal and routed to PLAN_CONTRADICTION;
// advisory changes self-heal.
func Replan(ctx context.Context, cfg *config.Config, chat llm.Streamer, opts ReplanOptions) (*ReplanResult, error) {
	if chat == nil {
		return nil, fmt.Errorf("planning: model transport is required")
	}
	if err := cfg.ValidateForPlan(); err != nil {
		return nil, err
	}
	if opts.Sprint < 1 {
		return nil, fmt.Errorf("planning: sprint must be positive")
	}
	root, err := cfg.ProjectRoot()
	if err != nil {
		return nil, err
	}
	outDir := cfg.Output.Dir
	if !filepath.IsAbs(outDir) {
		outDir = filepath.Join(root, outDir)
	}
	planDir := filepath.Join(outDir, "plan")
	targetAbs := filepath.Join(planDir, fmt.Sprintf("sprint_%d.md", opts.Sprint))
	original, err := os.ReadFile(targetAbs)
	if err != nil {
		return nil, fmt.Errorf("planning: cannot read %s: %w", targetAbs, err)
	}
	oldManifest, err := ParseManifestText(string(original))
	if err != nil {
		return nil, fmt.Errorf("planning: %s: %w", targetAbs, err)
	}
	specPath := opts.SpecPath
	if specPath == "" {
		specPath = cfg.SpecPath()
	}
	if !filepath.IsAbs(specPath) {
		specPath = filepath.Join(root, specPath)
	}
	specBlob, err := os.ReadFile(specPath)
	if err != nil {
		return nil, fmt.Errorf("planning: cannot read spec %s: %w", specPath, err)
	}
	sum := sha256.Sum256(specBlob)
	specHash := hex.EncodeToString(sum[:])
	if len(specBlob) > 96*1024 {
		specBlob = specBlob[:96*1024]
	}

	proposalRel := filepath.ToSlash(filepath.Join(relOrRoot(root, planDir), fmt.Sprintf("sprint_%d.replan.md", opts.Sprint)))
	proposalAbs := filepath.Join(root, filepath.FromSlash(proposalRel))

	// The stack comes from the project file (cfg.TechStack), not the legacy
	// [project] tech_stack TOML field, which the loader never populates.
	techStack, err := cfg.TechStack()
	if err != nil {
		return nil, err
	}
	var lessons []gotchas.Gotcha
	if cfg.Gotchas.Enabled {
		dbPath, err := cfg.GotchasDBPath()
		if err != nil {
			return nil, err
		}
		db, err := gotchas.Open(dbPath)
		if err != nil {
			return nil, err
		}
		defer db.Close()
		lessons, err = db.Search(ctx, techStack, string(original)+"\n"+string(specBlob), cfg.Gotchas.MaxPerPlan)
		if err != nil {
			return nil, err
		}
	}
	gotchaIDs := make([]int64, 0, len(lessons))
	for _, g := range lessons {
		gotchaIDs = append(gotchaIDs, g.ID)
	}

	profile, err := roles.ProfileFor(cfg, roles.Architect)
	if err != nil {
		return nil, err
	}
	reg, err := roles.Registry(cfg, root, filepath.Join(outDir, fmt.Sprintf("sprint_%d", opts.Sprint)), planDir)
	if err != nil {
		return nil, err
	}
	prompt, err := render.New(root).Replan(render.ReplanData{
		Sprint:     opts.Sprint,
		Spec:       string(specBlob),
		RepoFacts:  repoFacts(root, string(original)),
		Original:   string(original),
		Events:     eventSlice(outDir, opts.Sprint),
		Gotchas:    gotchas.Format(lessons),
		TargetPath: proposalRel,
		ChunkLines: cfg.Pipeline.ChunkSizeLines,
	})
	if err != nil {
		return nil, err
	}
	_ = os.Remove(proposalAbs)
	log, err := state.Open(filepath.Join(outDir, fmt.Sprintf("sprint_%d", opts.Sprint), "events.jsonl"))
	if err != nil {
		return nil, err
	}
	lastProblem := ""
	var newManifest *Manifest
	for attempt := 1; attempt <= 2; attempt++ {
		lp := &loop.Loop{
			Client:      chat,
			Log:         log,
			Role:        string(roles.Architect),
			Model:       profile.Model,
			Temperature: profile.Temperature,
			Thinking:    profile.Thinking,
			Tools:       reg[string(roles.Architect)],
			MaxTurns:    40,
			Checkpoint:  func(ctx context.Context) error { return ctx.Err() },
		}
		if _, err := lp.Run(ctx, prompt.System, prompt.User); err != nil {
			return nil, fmt.Errorf("planning: replan loop: %w", err)
		}
		newManifest, err = validateSprintFile(proposalAbs, opts.Sprint, planDir)
		if err == nil {
			break
		}
		lastProblem = err.Error()
		if attempt == 1 {
			prompt.User += "\n\nThe previous revision was rejected: " + lastProblem +
				"\nRewrite the complete file at the proposal path."
		}
	}
	if newManifest == nil {
		return nil, fmt.Errorf("planning: replan failed validation twice: %s", lastProblem)
	}
	delta := DiffManifests(oldManifest, newManifest)
	result := &ReplanResult{
		Sprint:         opts.Sprint,
		Path:           filepath.ToSlash(filepath.Join(relOrRoot(root, planDir), fmt.Sprintf("sprint_%d.md", opts.Sprint))),
		ProposalPath:   proposalRel,
		Manifest:       *newManifest,
		Delta:          delta,
		BindingChanged: delta.BindingChanged(),
	}

	if result.BindingChanged {
		if err := appendPlanRendered(log, result, "replan_proposal", specHash, gotchaIDs, proposalRel); err != nil {
			return nil, err
		}
		if _, err := log.Append(state.Intervention, 0, "", map[string]any{
			"type":     "PLAN_CONTRADICTION",
			"summary":  "replan proposes a binding-field change; human approval required",
			"delta":    delta,
			"proposal": proposalRel,
		}); err != nil {
			return nil, err
		}
		if _, err := MarkDirty(outDir, planDir, fmt.Sprintf("sprint_%d", opts.Sprint),
			"replan proposed a binding change"); err != nil {
			return nil, err
		}
		return result, nil
	}

	if err := os.Rename(proposalAbs, targetAbs); err != nil {
		return nil, err
	}
	if err := appendPlanRendered(log, result, "replan", specHash, gotchaIDs, result.Path); err != nil {
		return nil, err
	}
	return result, nil
}

func appendPlanRendered(log *state.Log, result *ReplanResult, trigger, specHash string, gotchaIDs []int64, path string) error {
	_, err := log.Append(state.PlanRendered, 0, "", map[string]any{
		"path":      path,
		"sprint":    result.Sprint,
		"spec_hash": specHash,
		"gotchas":   gotchaIDs,
		"manifest":  result.Manifest,
		"trigger":   trigger,
		"delta":     result.Delta,
	})
	return err
}

// DiffManifests compares advisory and binding fields as sets.
func DiffManifests(old, new *Manifest) PlanDelta {
	return PlanDelta{
		PathsAdded:          missingFrom(new.Paths, old.Paths),
		PathsRemoved:        missingFrom(old.Paths, new.Paths),
		CreateAdded:         missingFrom(new.Create, old.Create),
		CreateRemoved:       missingFrom(old.Create, new.Create),
		ModifyAdded:         missingFrom(new.Modify, old.Modify),
		ModifyRemoved:       missingFrom(old.Modify, new.Modify),
		ExitCriteriaAdded:   missingFrom(new.ExitCriteria, old.ExitCriteria),
		ExitCriteriaRemoved: missingFrom(old.ExitCriteria, new.ExitCriteria),
		DependsAdded:        missingFrom(new.DependsOn, old.DependsOn),
		DependsRemoved:      missingFrom(old.DependsOn, new.DependsOn),
	}
}

func missingFrom(a, b []string) []string {
	have := map[string]bool{}
	for _, v := range b {
		have[v] = true
	}
	var out []string
	for _, v := range a {
		if !have[v] {
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func relOrRoot(root, p string) string {
	rel, err := filepath.Rel(root, p)
	if err != nil || strings.HasPrefix(rel, "..") {
		return p
	}
	return rel
}

func repoFacts(root, sprintPlan string) string {
	var b strings.Builder
	b.WriteString("Existing files (capped):\n")
	count := 0
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || count >= 400 {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "tgate-output", "node_modules", "vendor":
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		fmt.Fprintf(&b, "- %s\n", filepath.ToSlash(rel))
		count++
		return nil
	})
	b.WriteString("\nDeclared paths in the original plan:\n")
	if m, err := ParseManifestText(sprintPlan); err == nil {
		for _, p := range m.AllPaths() {
			status := "missing"
			if _, err := os.Stat(filepath.Join(root, p)); err == nil {
				status = "exists"
			}
			fmt.Fprintf(&b, "- %s (%s)\n", p, status)
		}
	}
	return b.String()
}

func eventSlice(outDir string, sprint int) string {
	path := filepath.Join(outDir, fmt.Sprintf("sprint_%d", sprint), "events.jsonl")
	f, err := os.Open(path)
	if err != nil {
		return "(no events)"
	}
	defer f.Close()
	events, _, err := state.ScanTolerant(f)
	if err != nil {
		return "(event log unreadable)"
	}
	if len(events) > 80 {
		events = events[len(events)-80:]
	}
	var b strings.Builder
	for _, ev := range events {
		data := string(ev.Data)
		if len(data) > 400 {
			data = data[:400]
		}
		fmt.Fprintf(&b, "%d %s role=%s phase=%d %s\n", ev.Seq, ev.Type, ev.Role, ev.Phase, data)
	}
	if b.Len() == 0 {
		return "(no events)"
	}
	return b.String()
}
