// Package roles defines the five role names, their model/temperature
// profiles, and their tool allowlists: the permission matrix made
// executable. v0.0 wires Executor, Reviewer, and Builder B only; Planner
// and Builder A arrive in v0.1/v0.2.
package roles

import (
	"fmt"
	"path/filepath"

	"tgate/internal/config"
	"tgate/internal/tools"
)

type Name string

const (
	Architect Name = "architect"
	BuilderA  Name = "builder_a"
	BuilderB  Name = "builder_b"
	Executor  Name = "executor"
	Reviewer  Name = "reviewer"

	// Planner is kept as a source-compatible alias. Its string value is
	// architect, so new event logs never emit the obsolete role.
	Planner = Architect
)

func All() []Name {
	return []Name{Architect, BuilderA, BuilderB, Executor, Reviewer}
}

// Matrix is the permission matrix from the component design: which tools
// each role may invoke. Note the shape: source writes and run_command
// belong to exactly one role.
func Matrix() map[Name][]string {
	return map[Name][]string{
		Architect: {"read", "glob", "grep", "write"},
		BuilderA:  {"read", "glob", "grep", "write"},
		BuilderB:  {"read", "glob", "grep", "write"},
		Executor:  {"read", "glob", "grep", "write", "edit", "run_command"},
		Reviewer:  {"read", "glob", "grep"},
	}
}

// Profile is one role's resolved generation settings and toolset.
type Profile struct {
	Name        Name
	Model       string
	Thinking    bool
	Temperature float64
	Tools       []string
}

// Default temperatures. Review temperatures are not here: detection is the
// user's dial (Decision 7), adjudication is pinned greedy.
const (
	executorTemp  = 0.2
	builderTemp   = 0.2
	architectTemp = 0.4
)

// ProfileFor resolves a role's model, thinking toggle, and toolset from
// config. Missing assignments fail loudly: a role with no model cannot run.
func ProfileFor(cfg *config.Config, name Name) (Profile, error) {
	model := cfg.ModelFor(string(name))
	if model == "" {
		return Profile{}, fmt.Errorf("roles: [models] %s is not assigned", name)
	}
	temp := 0.0
	switch name {
	case Executor:
		temp = executorTemp
	case BuilderB, BuilderA:
		temp = builderTemp
	case Architect:
		temp = architectTemp
	case Reviewer:
		// The reviewer's detection temp is resolved per pass by the
		// pipeline; adjudication is always 0. This is a safe fallback.
		temp = 0
	}
	return Profile{
		Name:        name,
		Model:       model,
		Thinking:    cfg.Roles[string(name)+"_thinking"],
		Temperature: temp,
		Tools:       Matrix()[name],
	}, nil
}

// Registry builds the per-role tool instances. Every role gets its own
// sandbox: Planner and Builder A write plans, Builder B writes fix plans,
// the Reviewer writes nothing, and the Executor may write source. There is
// no bash tool anywhere.
func Registry(cfg *config.Config, projectRoot, sprintDir, planDir string) (tools.Registry, error) {
	artifacts := filepath.Join(sprintDir, "artifacts")
	reg := tools.Registry{}
	for _, name := range All() {
		toolset, err := buildToolset(cfg, name, projectRoot, artifacts, planDir, sprintDir)
		if err != nil {
			return nil, err
		}
		reg[string(name)] = toolset
	}
	return reg, nil
}

func buildToolset(cfg *config.Config, name Name, projectRoot, artifacts, planDir, sprintDir string) ([]tools.Tool, error) {
	allowSource := name == Executor
	var writeRoots []string
	switch name {
	case Architect, BuilderA:
		writeRoots = []string{planDir}
	case BuilderB:
		writeRoots = []string{artifacts}
	}
	sandbox, err := tools.NewSandbox(projectRoot, allowSource, writeRoots...)
	if err != nil {
		return nil, err
	}
	if allowSource {
		// The single source writer may read the harness config and the sprint
		// record, but never rewrite them. This is enforcement, not advice:
		// the model that edited tgate.toml on the rig gets a tool error.
		sandbox.Protected = []string{
			filepath.Join(sandbox.ProjectRoot, "tgate.toml"),
			filepath.Join(sandbox.ProjectRoot, config.ProjectFileName),
			filepath.Join(sandbox.ProjectRoot, ".git"),
			filepath.Dir(sprintDir),
		}
	}
	byName := map[string]tools.Tool{
		"read": tools.ReadTool{Sandbox: sandbox},
		"glob": tools.GlobTool{Sandbox: sandbox},
		"grep": tools.GrepTool{Sandbox: sandbox},
		"write": tools.WriteTool{
			Sandbox:  sandbox,
			MaxLines: cfg.Pipeline.ChunkSizeLines,
		},
		"edit": tools.EditTool{Sandbox: sandbox, MaxLines: cfg.Pipeline.ChunkSizeLines},
		"run_command": tools.RunCommandTool{
			Sandbox:   sandbox,
			Allowlist: allowlist(cfg),
		},
	}
	var out []tools.Tool
	for _, toolName := range Matrix()[name] {
		t, ok := byName[toolName]
		if !ok {
			return nil, fmt.Errorf("roles: no tool named %q for %s", toolName, name)
		}
		out = append(out, t)
	}
	return out, nil
}

// allowlist is gates plus the project's explicit read-only commands. Gate
// commands match exactly; user rules use the configured prefix semantics.
func allowlist(cfg *config.Config) []tools.AllowRule {
	var rules []tools.AllowRule
	for _, gate := range [][]string{cfg.Gates.Compile, cfg.Gates.Test} {
		if len(gate) > 0 {
			rules = append(rules, tools.AllowRule{
				Program:   gate[0],
				ExactArgs: append([]string{}, gate[1:]...),
			})
		}
	}
	for _, ac := range cfg.Tools.AllowedCommands {
		if ac.Program == "" {
			continue
		}
		rules = append(rules, tools.AllowRule{Program: ac.Program, ArgsPrefix: ac.ArgsPrefix})
	}
	return rules
}
