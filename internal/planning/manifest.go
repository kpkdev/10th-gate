// Package planning owns sprint-file manifests, the L0 preflight, phase plan
// discovery, and the deterministic scope check. A sprint file is a proposal,
// never a contract (Decision 9): the manifest's binding fields may not change
// without a human; paths and prose are advisory.
package planning

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
)

// Manifest is the machine-readable heart of a sprint file. Code consumes
// only this block; the prose around it is for humans.
type Manifest struct {
	Paths        []string `toml:"paths"`  // advisory union, backwards compatible
	Create       []string `toml:"create"` // advisory: files the phase intends to create
	Modify       []string `toml:"modify"` // advisory: files the phase intends to modify
	DependsOn    []string `toml:"depends_on"`
	After        []int    `toml:"after"` // optional phase numbers this phase must follow
	ExitCriteria []string `toml:"exit_criteria"`
}

// AllPaths is the scope set consumed by the pipeline: paths, create and
// modify are all advisory hints, but every source write must fall inside
// their union.
func (m *Manifest) AllPaths() []string {
	seen := map[string]bool{}
	var out []string
	for _, group := range [][]string{m.Paths, m.Create, m.Modify} {
		for _, p := range group {
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// PhasePlan is one executable unit of v0.0: a hand-written phase file with a
// manifest and prose. v0.1's Planner will emit the same shape.
type PhasePlan struct {
	FromSprint bool
	Phase      int
	Path       string
	Manifest   Manifest
	Text       string
}

// ParseManifest extracts the fenced ```tgate:plan block from a sprint file.
func ParseManifest(planFile string) (*Manifest, error) {
	blob, err := os.ReadFile(planFile)
	if err != nil {
		return nil, err
	}
	m, err := ParseManifestText(string(blob))
	if err != nil {
		return nil, fmt.Errorf("planning: %s: %w", filepath.Base(planFile), err)
	}
	return m, nil
}

// planFenceRe matches the manifest fence opening exactly (```tgate:plan on
// its own line), so ```tgate:planfoo or prose mentions cannot open a block.
var planFenceRe = regexp.MustCompile("(?m)^\\s*```tgate:plan[ \\t]*\\r?$")

// ParseManifestText parses a manifest out of already-loaded plan text. The
// block is decoded strictly: an unknown key (e.g. a typo'd depends_on) is an
// error, not a silently empty dependency list.
func ParseManifestText(text string) (*Manifest, error) {
	loc := planFenceRe.FindStringIndex(text)
	if loc == nil {
		return nil, fmt.Errorf("no fenced tgate:plan manifest block")
	}
	rest := text[loc[1]:]
	end := strings.Index(rest, "```")
	if end < 0 {
		return nil, fmt.Errorf("manifest block not closed")
	}
	var m Manifest
	dec := toml.NewDecoder(strings.NewReader(rest[:end]))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("malformed manifest: %w", err)
	}
	return &m, nil
}

// Validate enforces the binding fields the code depends on. An empty paths
// list is not executable: the scope check would have nothing to compare to.
func (m *Manifest) Validate() error {
	if len(m.AllPaths()) == 0 {
		return fmt.Errorf("manifest: paths/create/modify must name at least one path (the scope check reads it)")
	}
	if len(m.ExitCriteria) == 0 {
		return fmt.Errorf("manifest: exit_criteria must be non-empty (binding field)")
	}
	for _, p := range m.AllPaths() {
		if _, err := CleanManifestPath(p); err != nil {
			return err
		}
	}
	return nil
}

// CleanManifestPath normalizes a manifest path and rejects anything that
// escapes the project root — before or after cleaning, so "x/../.." is
// caught, not just "../..". The scope check and preflight both consume
// cleaned paths only.
func CleanManifestPath(p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", fmt.Errorf("manifest: empty path")
	}
	if filepath.IsAbs(p) || strings.HasPrefix(p, "~") || filepath.VolumeName(p) != "" {
		return "", fmt.Errorf("manifest: path %q must be relative to the project root", p)
	}
	c := cleanRel(p)
	if c == ".." || strings.HasPrefix(c, "../") {
		return "", fmt.Errorf("manifest: path %q escapes the project root", p)
	}
	return c, nil
}

var phaseFileRe = regexp.MustCompile(`^sprint_([0-9]+)_phase_([0-9]+)\.md$`)

// DiscoverPhases lists and parses sprint_N_phase_P.md files, sorted by phase.
func DiscoverPhases(planDir string, sprint int) ([]PhasePlan, error) {
	entries, err := os.ReadDir(planDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("planning: no plan directory at %s", planDir)
		}
		return nil, err
	}
	var phases []PhasePlan
	seen := map[int]bool{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		m := phaseFileRe.FindStringSubmatch(entry.Name())
		if m == nil {
			continue
		}
		s, err := strconv.Atoi(m[1])
		if err != nil || s != sprint {
			continue
		}
		p, err := strconv.Atoi(m[2])
		if err != nil || p < 1 {
			continue
		}
		if seen[p] {
			return nil, fmt.Errorf("planning: duplicate phase %d in %s", p, planDir)
		}
		seen[p] = true
		path := filepath.Join(planDir, entry.Name())
		blob, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		manifest, err := ParseManifestText(string(blob))
		if err != nil {
			return nil, fmt.Errorf("planning: %s: %w", entry.Name(), err)
		}
		if err := manifest.Validate(); err != nil {
			return nil, fmt.Errorf("planning: %s: %w", entry.Name(), err)
		}
		phases = append(phases, PhasePlan{Phase: p, Path: path, Manifest: *manifest, Text: string(blob)})
	}
	if len(phases) == 0 {
		// v0.1 bridge: a planner-generated sprint file is one phase until
		// Builder A (v0.2) splits it. Hand-written phase files always win.
		sprintFile := filepath.Join(planDir, fmt.Sprintf("sprint_%d.md", sprint))
		blob, err := os.ReadFile(sprintFile)
		if err == nil {
			manifest, perr := ParseManifestText(string(blob))
			if perr != nil {
				return nil, fmt.Errorf("planning: %s: %w", filepath.Base(sprintFile), perr)
			}
			if perr := manifest.Validate(); perr != nil {
				return nil, fmt.Errorf("planning: %s: %w", filepath.Base(sprintFile), perr)
			}
			return []PhasePlan{{Phase: 1, Path: sprintFile, Manifest: *manifest, Text: string(blob), FromSprint: true}}, nil
		}
		return nil, fmt.Errorf("planning: no phase files for sprint %d in %s (expected sprint_%d_phase_1.md or sprint_%d.md)", sprint, planDir, sprint, sprint)
	}
	sort.Slice(phases, func(i, j int) bool { return phases[i].Phase < phases[j].Phase })
	return phases, nil
}

// Preflight is L0: deterministic, cheap, before every sprint, always. The
// classic stale plan ("modify src/Foo.kt" after Foo was renamed two sprints
// ago) shows up as a filesystem check, not a judgment call.
//
// create and modify are classified separately: a create path that already
// exists and a modify path that does not are both drift signals. The spec
// hash comparison catches a spec edited after plan_rendered.
type PreflightResult struct {
	Problems []string
}

func Preflight(root string, m *Manifest, completed func(sprint string) bool, specHash, plannedSpecHash string) PreflightResult {
	var problems []string
	if err := m.Validate(); err != nil {
		problems = append(problems, err.Error())
	}
	for _, dep := range m.DependsOn {
		if !completed(dep) {
			problems = append(problems, "dependency not completed: "+dep)
		}
	}
	for _, p := range m.Create {
		c, err := CleanManifestPath(p)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		if _, err := os.Stat(filepath.Join(root, c)); err == nil {
			problems = append(problems, "create path already exists: "+p)
		} else if !os.IsNotExist(err) {
			problems = append(problems, "create path cannot be checked: "+p)
		}
	}
	for _, p := range m.Modify {
		c, err := CleanManifestPath(p)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		if _, err := os.Stat(filepath.Join(root, c)); os.IsNotExist(err) {
			problems = append(problems, "modify path does not exist: "+p)
		}
	}
	if specHash != "" && plannedSpecHash != "" && specHash != plannedSpecHash {
		problems = append(problems, "spec changed since plan_rendered (planned "+shortHash(plannedSpecHash)+", current "+shortHash(specHash)+")")
	}
	return PreflightResult{Problems: problems}
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// CheckPathsExist verifies advisory path hints against the tree. Missing
// paths are fine for files a plan intends to create, and a drift signal for
// files it intends to modify; callers classify.
func CheckPathsExist(root string, paths []string) []string {
	var missing []string
	for _, p := range paths {
		c, err := CleanManifestPath(p)
		if err != nil {
			missing = append(missing, p) // invalid paths are never "present"
			continue
		}
		if _, err := os.Stat(filepath.Join(root, c)); os.IsNotExist(err) {
			missing = append(missing, p)
		}
	}
	return missing
}

func (r PreflightResult) Dirty() bool { return len(r.Problems) > 0 }

// ScopeViolations is the deterministic part of "review against the plan":
// every changed source path must be the declared path or live under a
// declared directory. It is a diff check, never a judgment call.
func ScopeViolations(root string, allowed, changed []string) []string {
	var violations []string
	for _, p := range changed {
		if !inScope(root, allowed, p) {
			violations = append(violations, p)
		}
	}
	return violations
}

func inScope(root string, allowed []string, p string) bool {
	p = cleanRel(p)
	for _, raw := range allowed {
		dirHint := strings.HasSuffix(filepath.ToSlash(raw), "/")
		a, err := CleanManifestPath(raw)
		if err != nil || a == "" {
			continue // an invalid declared path scopes nothing
		}
		if p == a {
			return true
		}
		if dirHint && strings.HasPrefix(p, a+"/") {
			return true
		}
		if strings.HasPrefix(p, a+"/") {
			// A declared path that is an existing directory scopes its
			// subtree; a declared file does not.
			if info, err := os.Stat(filepath.Join(root, a)); err == nil && info.IsDir() {
				return true
			}
		}
	}
	return false
}

func cleanRel(p string) string {
	p = filepath.ToSlash(filepath.Clean(p))
	return strings.TrimPrefix(p, "./")
}
