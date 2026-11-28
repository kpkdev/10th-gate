package cmd

import (
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/spf13/cobra"

	"tgate/internal/config"
	"tgate/internal/pipeline"
)

// Decide writes the human decision sidecar. It never drives the pipeline;
// `tgate resume` consumes the file at the next stage boundary.
func newDecideCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "decide",
		Short: "Answer an intervention: retry, abort, or accept a replan proposal",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadForProject(".")
			if err != nil {
				return err
			}
			sprint, err := cmd.Flags().GetInt("sprint")
			if err != nil {
				return err
			}
			decision, err := cmd.Flags().GetString("decision")
			if err != nil {
				return err
			}
			note, _ := cmd.Flags().GetString("note")
			signedBy, _ := cmd.Flags().GetString("signed-by")
			intervention, _ := cmd.Flags().GetString("intervention")
			dir := filepath.Join(cfg.Output.Dir, "sprint_"+strconv.Itoa(sprint))
			if err := pipeline.WriteDecision(dir, pipeline.Decision{
				Intervention: intervention,
				Decision:     decision,
				Note:         note,
				SignedBy:     signedBy,
			}); err != nil {
				return err
			}
			fmt.Printf("decision=%s queued for sprint %d; run `tgate resume -s %d` to consume it\n", decision, sprint, sprint)
			return nil
		},
	}
	cmd.Flags().IntP("sprint", "s", 1, "sprint number")
	cmd.Flags().String("decision", "", "retry | abort | accept")
	cmd.Flags().String("note", "", "human note recorded in the event log")
	cmd.Flags().String("signed-by", "", "who made the decision")
	cmd.Flags().String("intervention", "", "expected intervention type (optional guard)")
	return cmd
}
