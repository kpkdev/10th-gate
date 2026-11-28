package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"tgate/internal/config"
	"tgate/internal/llm"
	"tgate/internal/planning"
)

// Replan regenerates one sprint file under the Decision 9 precedence.
// Advisory deltas self-heal; binding deltas become a proposal plus a
// PLAN_CONTRADICTION intervention for the human.
func newReplanCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "replan",
		Short: "Targeted regeneration of a dirty sprint file",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadForProjectWithProfile(".", profileFlag(cmd))
			if err != nil {
				return err
			}
			sprint, err := cmd.Flags().GetInt("sprint")
			if err != nil {
				return err
			}
			spec, err := cmd.Flags().GetString("spec")
			if err != nil {
				return err
			}
			key, err := cfg.ResolveAPIKeyFor("architect")
			if err != nil {
				return err
			}
			res, err := planning.Replan(cmd.Context(), cfg, llm.NewWithKey(cfg.EndpointFor("architect"), key), planning.ReplanOptions{
				Sprint:   sprint,
				SpecPath: spec,
			})
			if err != nil {
				return err
			}
			delta, _ := json.MarshalIndent(res.Delta, "  ", "  ")
			if res.BindingChanged {
				fmt.Printf("replan for sprint %d proposes binding changes; human approval required\n", sprint)
				fmt.Printf("  proposal: %s\n", res.ProposalPath)
				fmt.Printf("  delta: %s\n", delta)
				fmt.Println("  the current sprint file was not modified; resolve the PLAN_CONTRADICTION and replan/apply")
				return nil
			}
			fmt.Printf("replanned %s (advisory delta applied)\n", res.Path)
			if string(delta) == "{}" {
				fmt.Println("  delta: none")
			} else {
				fmt.Printf("  delta: %s\n", delta)
			}
			return nil
		},
	}
	cmd.Flags().IntP("sprint", "s", 1, "sprint number to replan")
	cmd.Flags().String("spec", "", "spec path (default: [project] spec, else SPEC.md)")
	cmd.Flags().String("profile", "", "config profile to apply")
	return cmd
}
