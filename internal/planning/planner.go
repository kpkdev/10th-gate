package planning

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"tgate/internal/config"
	"tgate/internal/gotchas"
	"tgate/internal/llm"
	"tgate/internal/loop"
	"tgate/internal/render"
	"tgate/internal/roles"
	"tgate/internal/state"
)

// PlanOptions select the spec and how many sprint files to produce.
type PlanOptions struct {
	SpecPath    string
	SprintCount int
	Force       bool
}

// PlannedSprint is the auditable outcome of one architect call.
type PlannedSprint struct {
	Sprint   int
	Path     string
	Manifest Manifest
	SpecHash string
	Gotchas  []int64
}

var sprintIDRe = regexp.MustCompile(`^sprint_([0-9]+)$`)

// Generate runs the Planner role once per sprint file. It validates every
// manifest before accepting it and records plan_rendered in that sprint's
// event log. An architect that writes malformed or non-executable files gets
// exactly one regeneration, then the error surfaces.
func Generate(ctx context.Context, cfg *config.Config, chat llm.Streamer, opts PlanOptions) ([]PlannedSprint, error) {
	if chat == nil {
		return nil, fmt.Errorf("planning: model transport is required")
	}
	if err := cfg.ValidateForPlan(); err != nil {
		return nil, err
	}
	if opts.SprintCount < 1 || opts.SprintCount > 50 {
		return nil, fmt.Errorf("planning: sprint count must be in [1, 50]")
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
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		return nil, err
	}
	specPath := opts.SpecPath
	if specPath == "" {
		specPath = cfg.SpecPath()
	}
	if !filepath.IsAbs(specPath) {
		specPath = filepath.Join(root, specPath)
	}
	techStack, err := cfg.TechStack()
	if err != nil {
		return nil, err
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
	spec := string(specBlob)

	var lessonList []gotchas.Gotcha
	if cfg.Gotchas.Enabled {
		dbPath, err := cfg.GotchasDBPath()
		if err != nil {
			return nil, err
		}
		db, err := gotchas.Open(dbPath)
		if err != nil {
			return nil, fmt.Errorf("planning: gotchas: %w", err)
		}
		defer db.Close()
		lessonList, err = db.Search(ctx, techStack, spec, cfg.Gotchas.MaxPerPlan)
		if err != nil {
			return nil, fmt.Errorf("planning: gotchas search: %w", err)
		}
	}
	lessonIDs := make([]int64, 0, len(lessonList))
	for _, g := range lessonList {
		lessonIDs = append(lessonIDs, g.ID)
	}
	lessons := gotchas.Format(lessonList)

	profile, err := roles.ProfileFor(cfg, roles.Architect)
	if err != nil {
		return nil, err
	}
	renderer := render.New(root)
	relOut, err := filepath.Rel(root, planDir)
	if err != nil {
		return nil, err
	}

	var results []PlannedSprint
	for n := 1; n <= opts.SprintCount; n++ {
		targetRel := filepath.ToSlash(filepath.Join(relOut, fmt.Sprintf("sprint_%d.md", n)))
		targetAbs := filepath.Join(root, filepath.FromSlash(targetRel))
		// Read the existing manifest before the architect overwrites it, so a
		// --force regen that changes binding fields can be refused.
		var oldManifest *Manifest
		if blob, statErr := os.ReadFile(targetAbs); statErr == nil {
			if !opts.Force {
				return results, fmt.Errorf("planning: %s already exists (use --force to replace it)", targetRel)
			}
			if m, perr := ParseManifestText(string(blob)); perr == nil {
				oldManifest = m
			}
		}
		// The architect's sandbox is per-sprint: protected paths and write
		// roots must point at this sprint's output dir, not sprint_1's.
		reg, err := roles.Registry(cfg, root, filepath.Join(outDir, fmt.Sprintf("sprint_%d", n)), planDir)
		if err != nil {
			return results, err
		}
		prior, err := priorPlans(planDir, n)
		if err != nil {
			return results, err
		}
		prompt, err := renderer.Architect(render.ArchitectData{
			Spec:       spec,
			TechStack:  techStack,
			Sprint:     n,
			Total:      opts.SprintCount,
			PriorPlans: prior,
			Gotchas:    lessons,
			TargetPath: targetRel,
			ChunkLines: cfg.Pipeline.ChunkSizeLines,
		})
		if err != nil {
			return results, err
		}
		lastProblem := ""
		var manifest *Manifest
		sprintLog, err := state.Open(filepath.Join(outDir, fmt.Sprintf("sprint_%d", n), "events.jsonl"))
		if err != nil {
			return results, err
		}
		for attempt := 1; attempt <= 2; attempt++ {
			lp := &loop.Loop{
				Client:      chat,
				Log:         sprintLog,
				Role:        string(roles.Architect),
				Model:       profile.Model,
				Temperature: profile.Temperature,
				Thinking:    profile.Thinking,
				Tools:       reg[string(roles.Architect)],
				MaxTurns:    40,
				Checkpoint:  func(ctx context.Context) error { return ctx.Err() },
			}
			if _, err := lp.Run(ctx, prompt.System, prompt.User); err != nil {
				return results, fmt.Errorf("planning: architect loop for sprint %d: %w", n, err)
			}
			manifest, err = validateSprintFile(targetAbs, n, planDir)
			if err == nil {
				break
			}
			lastProblem = err.Error()
			if attempt == 1 {
				prompt.User += "\n\nThe previous sprint file was rejected: " + lastProblem +
					"\nRewrite it completely at the same path, with a valid tgate:plan manifest."
			}
		}
		if manifest == nil {
			return results, fmt.Errorf("planning: sprint %d failed validation twice: %s", n, lastProblem)
		}
		if oldManifest != nil {
			if delta := DiffManifests(oldManifest, manifest); delta.BindingChanged() {
				return results, fmt.Errorf("planning: --force on %s would change binding fields (exit_criteria/depends_on); use `tgate replan -s %d` so the change routes through PLAN_CONTRADICTION and a human", targetRel, n)
			}
			// Regenerating an existing sprint dirties its dependents.
			if _, derr := MarkDirty(outDir, planDir, fmt.Sprintf("sprint_%d", n), "sprint file regenerated (--force)"); derr != nil {
				return results, fmt.Errorf("planning: mark dirty: %w", derr)
			}
		}
		result := PlannedSprint{
			Sprint:   n,
			Path:     targetRel,
			Manifest: *manifest,
			SpecHash: specHash,
			Gotchas:  lessonIDs,
		}
		if err := recordPlanRendered(outDir, result, lessonIDs); err != nil {
			return results, err
		}
		results = append(results, result)
		fmt.Printf("planned %s: paths=%v depends_on=%v criteria=%d gotchas=%d\n",
			targetRel, manifest.AllPaths(), manifest.DependsOn, len(manifest.ExitCriteria), len(lessonIDs))
	}
	return results, nil
}

func priorPlans(planDir string, n int) ([]string, error) {
	var out []string
	for i := 1; i < n; i++ {
		path := filepath.Join(planDir, fmt.Sprintf("sprint_%d.md", i))
		blob, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		if len(blob) > 6000 {
			blob = blob[:6000]
		}
		out = append(out, "### sprint_"+strconv.Itoa(i)+".md\n"+string(blob))
	}
	return out, nil
}

// validateSprintFile enforces the manifest contract and dependency integrity.
func validateSprintFile(path string, n int, planDir string) (*Manifest, error) {
	blob, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("planned file is missing: %w", err)
	}
	if len(strings.TrimSpace(string(blob))) == 0 {
		return nil, fmt.Errorf("planned file is empty")
	}
	m, err := ParseManifestText(string(blob))
	if err != nil {
		return nil, err
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	for _, dep := range m.DependsOn {
		match := sprintIDRe.FindStringSubmatch(dep)
		if match == nil {
			return nil, fmt.Errorf("dependency %q must look like sprint_N", dep)
		}
		depN, _ := strconv.Atoi(match[1])
		if depN >= n {
			return nil, fmt.Errorf("dependency %q must refer to an earlier sprint", dep)
		}
		if _, err := os.Stat(filepath.Join(planDir, fmt.Sprintf("sprint_%d.md", depN))); err != nil {
			return nil, fmt.Errorf("dependency %q has no sprint file yet", dep)
		}
	}
	return m, nil
}

func recordPlanRendered(outDir string, result PlannedSprint, gotchaIDs []int64) error {
	sprintDir := filepath.Join(outDir, fmt.Sprintf("sprint_%d", result.Sprint))
	if err := os.MkdirAll(sprintDir, 0o755); err != nil {
		return err
	}
	log, err := state.Open(filepath.Join(sprintDir, "events.jsonl"))
	if err != nil {
		return err
	}
	_, err = log.Append(state.PlanRendered, 0, string(roles.Architect), map[string]any{
		"path":      result.Path,
		"sprint":    result.Sprint,
		"spec_hash": result.SpecHash,
		"gotchas":   gotchaIDs,
		"manifest":  result.Manifest,
		"trigger":   "plan",
	})
	return err
}
