package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"tgate/internal/config"
)

// Steer writes the human-guidance sidecar. The active role's loop consumes
// steer.json before its next turn (logged as a steer event); if the sprint
// is paused it stays queued. CLI twin of the TUI's `i` key.
func newSteerCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "steer <message>",
		Short: "Send human guidance to the active role's next turn",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			msg := strings.TrimSpace(strings.Join(args, " "))
			if msg == "" {
				return fmt.Errorf("steer: message must not be empty")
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
			blob, err := json.Marshal(map[string]string{"message": msg})
			if err != nil {
				return err
			}
			sidecar := filepath.Join(dir, "steer.json")
			if err := os.WriteFile(sidecar, append(blob, '\n'), 0o644); err != nil {
				return err
			}
			fmt.Printf("steer queued for sprint %d: %s\n", sprint, sidecar)
			return nil
		},
	}
	cmd.Flags().IntP("sprint", "s", 1, "sprint number")
	return cmd
}
