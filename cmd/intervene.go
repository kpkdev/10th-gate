package cmd

import (
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/spf13/cobra"

	"tgate/internal/config"
	"tgate/internal/pipeline"
	"tgate/internal/planning"
	"tgate/internal/state"
)

// Intervene records a human-spotted intervention (WRONG_DIRECTION or
// HUMAN_OVERRIDE) and marks downstream sprints dirty. It is deliberately
// separate from the pipeline: the human writes the record, then resumes.
func newInterveneCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "intervene",
		Short: "Record a human intervention (WRONG_DIRECTION | HUMAN_OVERRIDE)",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadForProject(".")
			if err != nil {
				return err
			}
			sprint, err := cmd.Flags().GetInt("sprint")
			if err != nil {
				return err
			}
			typ, err := cmd.Flags().GetString("type")
			if err != nil {
				return err
			}
			note, _ := cmd.Flags().GetString("note")
			if typ != pipeline.WrongDirection && typ != pipeline.HumanOverride {
				return fmt.Errorf("type must be WRONG_DIRECTION or HUMAN_OVERRIDE")
			}
			outDir := cfg.Output.Dir
			sprintDir := filepath.Join(outDir, "sprint_"+strconv.Itoa(sprint))
			log, err := state.Open(filepath.Join(sprintDir, "events.jsonl"))
			if err != nil {
				return err
			}
			if _, err := log.Append(state.Intervention, 0, "human", map[string]any{
				"type": typ, "summary": note, "signed_by": "human",
			}); err != nil {
				return err
			}
			planDir := filepath.Join(outDir, "plan")
			down, derr := planning.MarkDirty(outDir, planDir, "sprint_"+strconv.Itoa(sprint), typ+": "+note)
			if derr != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not mark dependents dirty: %v\n", derr)
			}
			fmt.Printf("recorded %s for sprint %d; dirty dependents=%v\n", typ, sprint, down)
			return nil
		},
	}
	cmd.Flags().IntP("sprint", "s", 1, "sprint number")
	cmd.Flags().String("type", pipeline.WrongDirection, "WRONG_DIRECTION | HUMAN_OVERRIDE")
	cmd.Flags().String("note", "", "what the human observed")
	return cmd
}
