package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"tgate/internal/config"
	"tgate/internal/planning"
	"tgate/internal/state"
	"tgate/internal/tui"
)

// Status is the read-side graph surface. The Bubble Tea TUI (T3.6) will add
// live rendering; this text view is the source of truth it consumes.
func newStatusCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Sprint dependency graph and dirty state (read-only)",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadForProject(".")
			if err != nil {
				return err
			}
			asJSON, err := cmd.Flags().GetBool("json")
			if err != nil {
				return err
			}
			plain, err := cmd.Flags().GetBool("plain")
			if err != nil {
				return err
			}
			sprint, err := cmd.Flags().GetInt("sprint")
			if err != nil {
				return err
			}
			if !asJSON && !plain {
				snapshot, err := cmd.Flags().GetBool("snapshot")
				if err != nil {
					return err
				}
				if snapshot {
					view, err := tui.Snapshot(cfg, sprint)
					if err != nil {
						return err
					}
					fmt.Print(view)
					return nil
				}
				return tui.Run(cmd.Context(), cfg, sprint)
			}
			outDir := cfg.Output.Dir
			planDir := filepath.Join(outDir, "plan")
			graph, err := planning.LoadGraph(planDir)
			if err != nil {
				return fmt.Errorf("status: %w", err)
			}
			dirty, err := planning.Dirty(outDir, planDir)
			if err != nil {
				return err
			}
			if asJSON {
				payload := map[string]any{"sprints": graph.Sprints, "depends_on": graph.DependsOn, "dirty": dirty}
				blob, err := json.MarshalIndent(payload, "", "  ")
				if err != nil {
					return err
				}
				fmt.Println(string(blob))
				return nil
			}
			fmt.Print(planning.FormatStatus(graph, dirty))
			for _, id := range graph.Sprints {
				path := filepath.Join(outDir, id, "events.jsonl")
				f, err := os.Open(path)
				if err != nil {
					continue
				}
				events, _, err := state.ScanTolerant(f)
				f.Close()
				if err != nil || len(events) == 0 {
					continue
				}
				d := state.Derive(events)
				fmt.Printf("  %-10s events=%d stage=%s verdict=%s complete=%t\n",
					id, d.Events, d.Stage, d.LastVerdict, d.SprintEnd)
			}
			return nil
		},
	}
	cmd.Flags().Bool("json", false, "machine-readable graph")
	cmd.Flags().Bool("plain", false, "text graph instead of the TUI")
	cmd.Flags().Bool("snapshot", false, "render the TUI once to stdout (no alternate screen)")
	cmd.Flags().IntP("sprint", "s", 1, "selected sprint in the TUI")
	return cmd
}
