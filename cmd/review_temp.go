package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/spf13/cobra"

	"tgate/internal/config"
)

// ReviewTemp is the live override from Decision 7: write turn_control.json,
// consumed by the pipeline at the review_pending checkpoint during a
// configurable grace window. Unattended runs never pause.
func newReviewTempCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "review-temp <temp>",
		Short: "Live override: detection temperature for the next review pass",
		Long:  "Writes turn_control.json; the pipeline consumes it at the review_pending checkpoint (grace window config: [review] review_pending_grace).",
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return fmt.Errorf("usage: tgate review-temp <temp>")
			}
			temp, err := strconv.ParseFloat(args[0], 64)
			if err != nil || temp < 0 || temp > 2 {
				return fmt.Errorf("temperature must be a number in [0, 2]")
			}
			cfg, err := config.LoadForProject(".")
			if err != nil {
				return err
			}
			sprint, err := cmd.Flags().GetInt("sprint")
			if err != nil {
				return err
			}
			dir := filepath.Join(cfg.Output.Dir, "sprint_"+strconv.Itoa(sprint))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
			blob, err := json.Marshal(map[string]float64{"detection_temp": temp})
			if err != nil {
				return err
			}
			sidecar := filepath.Join(dir, "turn_control.json")
			if err := os.WriteFile(sidecar, blob, 0o644); err != nil {
				return err
			}
			fmt.Printf("detection_temp=%.2f queued for the next review pass (sprint %d): %s\n", temp, sprint, sidecar)
			return nil
		},
	}
	cmd.Flags().IntP("sprint", "s", 1, "sprint number")
	return cmd
}
