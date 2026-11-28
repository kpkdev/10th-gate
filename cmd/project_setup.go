package cmd

import (
	"bufio"
	"fmt"
	"path/filepath"
	"strings"

	"tgate/internal/config"
)

// runProjectSetup is the inexpensive path for an already-configured project:
// choose the tech stack and gates, leave endpoint/models/review alone.
func runProjectSetup(root string, opts initOptions, reader *bufio.Reader, ui *wizardUI) error {
	configPath, err := config.GlobalPath()
	if err != nil {
		return err
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	meta, _ := config.ReadProjectMeta(root)
	fmt.Fprintf(ui.out, "\n%s\n", ui.paint(lipglossBold(), "project setup · existing configuration kept"))

	stack := opts.TechStack
	if stack == "" {
		stack, _ = config.ReadProjectTechStack(root)
	}
	if stack == "" {
		stack = detectTechStack(root)
	}
	ui.Step(1, 2, "Tech stack", "Written to "+config.ProjectFileName+". Models and endpoints stay untouched.")
	if !opts.Yes {
		stack = ui.Ask(reader, "Tech stack", stack)
	}
	stack = strings.TrimSpace(stack)
	if stack == "" {
		return fmt.Errorf("setup: tech stack is required")
	}

	compile, test := opts.Compile, opts.Test
	if len(compile) == 0 {
		compile = meta.Gates.Compile
	}
	if len(test) == 0 {
		test = meta.Gates.Test
	}
	if len(compile) == 0 {
		compile = cfg.Gates.Compile
	}
	if len(test) == 0 {
		test = cfg.Gates.Test
	}
	if len(compile) == 0 || len(test) == 0 {
		defCompile, defTest := defaultGates(stack)
		if len(compile) == 0 {
			compile = defCompile
		}
		if len(test) == 0 {
			test = defTest
		}
	}

	ui.Step(2, 2, "Gates", "Exit codes are truth; commands run with no shell.")
	if !opts.Yes {
		compile = splitArgv(ui.Ask(reader, "Compile gate", strings.Join(compile, " ")))
		test = splitArgv(ui.Ask(reader, "Test gate", strings.Join(test, " ")))
	}
	if len(compile) == 0 || len(test) == 0 {
		return fmt.Errorf("setup: compile and test gates are required")
	}

	spec := meta.Spec
	if spec == "" {
		spec = cfg.SpecPath()
	}
	if err := config.WriteProjectMeta(root, config.ProjectMeta{
		TechStack: stack,
		Spec:      spec,
		Profile:   meta.Profile,
		Gates:     config.Gates{Compile: compile, Test: test},
	}); err != nil {
		return err
	}
	ui.Info("project file: %s", filepath.Join(root, config.ProjectFileName))
	ui.Info("compile gate: %s", strings.Join(compile, " "))
	ui.Info("test gate:    %s", strings.Join(test, " "))
	ui.Info("kept models, endpoints, review settings, and allowlist")
	return nil
}
