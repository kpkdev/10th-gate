package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"tgate/internal/config"
	"tgate/internal/llm"
	"tgate/internal/planning"
)

// Plan turns the spec plus stack-scoped gotchas into sprint files. The
// architect writes plans only; source stays untouched until `tgate run`.
func newPlanCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Spec + gotchas to sprint_N.md files (manifest + prose)",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadForProjectWithProfile(".", profileFlag(cmd))
			if err != nil {
				return err
			}
			spec, err := cmd.Flags().GetString("spec")
			if err != nil {
				return err
			}
			count, err := cmd.Flags().GetInt("sprints")
			if err != nil {
				return err
			}
			force, err := cmd.Flags().GetBool("force")
			if err != nil {
				return err
			}
			key, err := cfg.ResolveAPIKeyFor("architect")
			if err != nil {
				return err
			}
			results, err := planning.Generate(cmd.Context(), cfg, llm.NewWithKey(cfg.EndpointFor("architect"), key), planning.PlanOptions{
				SpecPath:    spec,
				SprintCount: count,
				Force:       force,
			})
			if err != nil {
				return err
			}
			fmt.Printf("planned %d sprint file(s) under %s/plan\n", len(results), cfg.Output.Dir)
			for _, r := range results {
				fmt.Printf("  %s  paths=%v  depends_on=%v\n", r.Path, r.Manifest.AllPaths(), r.Manifest.DependsOn)
			}
			fmt.Printf("next: tgate run -s 1 (a sprint file is treated as one phase until Builder A splits it)\n")
			return nil
		},
	}
	cmd.Flags().String("spec", "", "spec path (default: [project] spec, else SPEC.md)")
	cmd.Flags().Int("sprints", 1, "number of sprint files to generate")
	cmd.Flags().Bool("force", false, "replace existing sprint files")
	cmd.Flags().String("profile", "", "config profile to apply")
	return cmd
}
