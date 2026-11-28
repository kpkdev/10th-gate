// Package render turns role templates plus configuration into the exact
// prompts a model sees. Everything is inspectable; projects override any
// template via ./tgate/prompts/<name>.md.
package render

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"tgate/internal/findings"
)

//go:embed templates/*.md
var builtin embed.FS

// Prompt is a rendered system/user pair.
type Prompt struct {
	System string
	User   string
}

// Renderer resolves templates from an optional project override directory,
// falling back to the embedded set.
type Renderer struct {
	OverrideDir string
}

// New returns a Renderer for a project root. Overrides live in
// <root>/tgate/prompts; their absence is normal.
func New(projectRoot string) *Renderer {
	return &Renderer{OverrideDir: filepath.Join(projectRoot, "tgate", "prompts")}
}

// Render executes one named template. Names include the .md suffix.
func (r *Renderer) Render(name string, data any) (string, error) {
	var (
		blob []byte
		err  error
	)
	if r.OverrideDir != "" {
		blob, err = os.ReadFile(filepath.Join(r.OverrideDir, name))
		if err != nil && !os.IsNotExist(err) {
			return "", err
		}
	}
	if blob == nil {
		blob, err = builtin.ReadFile("templates/" + name)
		if err != nil {
			return "", fmt.Errorf("render: no template %q: %w", name, err)
		}
	}
	tmpl, err := template.New(name).Option("missingkey=error").Parse(string(blob))
	if err != nil {
		return "", fmt.Errorf("render: %s: %w", name, err)
	}
	var out strings.Builder
	if err := tmpl.Execute(&out, data); err != nil {
		return "", fmt.Errorf("render: %s: %w", name, err)
	}
	return out.String(), nil
}

func (r *Renderer) pair(base string, data any) (Prompt, error) {
	sys, err := r.Render(base+".system.md", data)
	if err != nil {
		return Prompt{}, err
	}
	user, err := r.Render(base+".user.md", data)
	if err != nil {
		return Prompt{}, err
	}
	return Prompt{System: sys, User: user}, nil
}

type ArchitectData struct {
	Spec       string
	TechStack  string
	Sprint     int
	Total      int
	PriorPlans []string
	Gotchas    string
	TargetPath string
	ChunkLines int
}

func (r *Renderer) Architect(d ArchitectData) (Prompt, error) {
	return r.pair("architect", d)
}

// PlannerData and Planner are compatibility aliases for project code and
// older tests. New code uses ArchitectData / Architect.
type PlannerData = ArchitectData

func (r *Renderer) Planner(d PlannerData) (Prompt, error) { return r.Architect(d) }

type ReplanData struct {
	Sprint     int
	Spec       string
	RepoFacts  string
	Original   string
	Events     string
	Gotchas    string
	TargetPath string
	ChunkLines int
}

func (r *Renderer) Replan(d ReplanData) (Prompt, error) {
	return r.pair("replan", d)
}

type BuilderAData struct {
	SprintPlan string
	Sprint     int
	Phase      int
	Source     string
	Gotchas    string
	TargetPath string
	GapPath    string
	ChunkLines int
}

func (r *Renderer) BuilderA(d BuilderAData) (Prompt, error) {
	return r.pair("builder_a", d)
}

type ExecutorData struct {
	Plan         string
	Paths        []string
	ExitCriteria []string
	GateCommands []string
	ChunkLines   int
	Resumed      bool
}

func (r *Renderer) ExecutorInitial(d ExecutorData) (Prompt, error) {
	return r.pair("executor_initial", d)
}

type ExecutorFixData struct {
	FixPlan      string
	Findings     []findings.Finding
	Paths        []string
	ExitCriteria []string
	GateCommands []string
	ChunkLines   int
	Attempt      int
}

func (r *Renderer) ExecutorFix(d ExecutorFixData) (Prompt, error) {
	return r.pair("executor_fix", d)
}

type DetectionData struct {
	Plan         string
	Paths        []string
	ExitCriteria []string
	GateResults  string
	Requirements string
	Source       string
	MaxFindings  int
	LineProtocol bool
	Protocol     string
}

func (r *Renderer) Detection(d DetectionData) (Prompt, error) {
	if d.LineProtocol {
		d.Protocol = findings.ReviewLineProtocol
	}
	return r.pair("detection", d)
}

type AdjudicationData struct {
	Plan         string
	Candidates   []findings.Finding
	GateResults  string
	Requirements string
	Source       string
	MaxFindings  int
	LineProtocol bool
	Protocol     string
}

func (r *Renderer) Adjudication(d AdjudicationData) (Prompt, error) {
	if d.LineProtocol {
		d.Protocol = findings.ReviewLineProtocol
	}
	return r.pair("adjudication", d)
}

type BuilderBData struct {
	Plan         string
	Findings     []findings.Finding
	GateResults  string
	ArtifactPath string
	Attempt      int
}

func (r *Renderer) BuilderB(d BuilderBData) (Prompt, error) {
	return r.pair("builder_b", d)
}

type ConfirmationData struct {
	Findings     []findings.Finding
	FixPlan      string
	GateResults  string
	Requirements string
	Source       string
	MaxFindings  int
	LineProtocol bool
	Protocol     string
}

func (r *Renderer) Confirmation(d ConfirmationData) (Prompt, error) {
	if d.LineProtocol {
		d.Protocol = findings.ConfirmationLineProtocol
	}
	return r.pair("confirmation", d)
}
