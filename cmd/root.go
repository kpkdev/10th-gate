// Package cmd wires the tgate CLI. The CLI is a consumer; the pipeline in
// internal/pipeline is the engine. Human decisions travel through disk.
package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

// NewRootCmd builds the command tree. Subcommands not yet wired report so
// explicitly: nothing pretends to work.
func NewRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "tgate",
		Short: "You shall not pass (unless you compile)",
		Long: "The 10th Gate: a rigid, gated sprint harness for AI-assisted software engineering.\n" +
			"The gate is the arbiter. The orchestrator is tgate itself.",
		SilenceUsage: true,
	}
	root.AddCommand(
		newInitCmd(),
		newProfileCmd(),
		newSpecCmd(),
		newPlanCmd(),
		newReplanCmd(),
		newRunCmd(),
		newStatusCmd(),
		newLogCmd(),
		newDoctorCmd(),
		newReportCmd(),
		newExplainCmd(),
		newHistoryCmd(),
		newPauseCmd(),
		newResumeCmd(),
		newReviewTempCmd(),
		newSteerCmd(),
		newDecideCmd(),
		newEvalReviewCmd(),
		newInterveneCmd(),
		newVersionCmd(),
	)
	return root
}

func Execute() {
	if err := NewRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "tgate:", err)
		os.Exit(1)
	}
}
