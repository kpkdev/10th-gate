package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/spf13/cobra"

	"tgate/internal/config"
	"tgate/internal/pipeline"
)

// Run loads the opinion layer, fails fast on a bad config, and hands the
// sprint to the state machine. Interventions and pauses are clean stops, not
// crashes: they exit 0 and leave a replayable log.
func newRunCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run a sprint through the gated pipeline",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSprint(cmd, false)
		},
	}
	cmd.Flags().IntP("sprint", "s", 1, "sprint number to run")
	cmd.Flags().Int("phase", 0, "run only this phase (0 = every phase in order)")
	cmd.Flags().Float64("review-temp", -1, "run-scoped detection temperature override (0-2)")
	cmd.Flags().Bool("fast", false, "skip Builder A and use tighter turn budgets")
	cmd.Flags().Bool("json", false, "emit the sprint report as JSON")
	cmd.Flags().String("profile", "", "config profile to apply")
	return cmd
}

func newResumeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "resume",
		Short: "Replay the event log and continue a paused or interrupted sprint",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSprint(cmd, true)
		},
	}
	cmd.Flags().IntP("sprint", "s", 1, "sprint number to resume")
	cmd.Flags().Int("phase", 0, "resume only this phase (0 = every remaining phase)")
	cmd.Flags().Float64("review-temp", -1, "run-scoped detection temperature override (0-2)")
	cmd.Flags().Bool("fast", false, "skip Builder A and use tighter turn budgets")
	cmd.Flags().Bool("json", false, "emit the sprint report as JSON")
	cmd.Flags().String("profile", "", "config profile to apply")
	return cmd
}

func runSprint(cmd *cobra.Command, resume bool) error {
	cfg, err := config.LoadForProjectWithProfile(".", profileFlag(cmd))
	if err != nil {
		return fmt.Errorf("cannot run without a valid config: %w", err)
	}
	sprint, err := cmd.Flags().GetInt("sprint")
	if err != nil {
		return err
	}
	phase, err := cmd.Flags().GetInt("phase")
	if err != nil {
		return err
	}
	fast, err := cmd.Flags().GetBool("fast")
	if err != nil {
		return err
	}
	if fast {
		cfg.Pipeline.Mode = "fast"
	}
	jsonOut, _ := cmd.Flags().GetBool("json")
	opts := pipeline.Options{Sprint: sprint, Phase: phase}
	if cmd.Flags().Changed("review-temp") {
		temp, err := cmd.Flags().GetFloat64("review-temp")
		if err != nil {
			return err
		}
		if temp < 0 || temp > 2 {
			return fmt.Errorf("--review-temp must be in [0, 2]")
		}
		opts.ReviewTemp = &temp
	}
	sprintDir := filepath.Join(cfg.Output.Dir, "sprint_"+strconv.Itoa(sprint))
	if resume {
		if err := pipeline.ClearPause(sprintDir); err != nil {
			return err
		}
	}
	p, err := pipeline.New(cfg, opts)
	if err != nil {
		return err
	}
	err = p.Run(cmd.Context())
	if errors.Is(err, pipeline.ErrDecisionAbort) {
		if jsonOut {
			emitJSONReport(cfg.Output.Dir, sprint)
		} else {
			fmt.Fprintln(os.Stderr, "aborted by decision; state preserved.")
		}
		return nil
	}
	if errors.Is(err, pipeline.ErrPaused) {
		if jsonOut {
			emitJSONReport(cfg.Output.Dir, sprint)
		} else {
			fmt.Fprintln(os.Stderr, "paused: state preserved. Resume with `tgate resume -s "+strconv.Itoa(sprint)+"`.")
		}
		return nil
	}
	var iv *pipeline.Intervention
	if errors.As(err, &iv) {
		if jsonOut {
			emitJSONReport(cfg.Output.Dir, sprint)
		} else {
			fmt.Fprintf(os.Stderr, "\nintervention %s: %s\nstate preserved in %s/events.jsonl; fix the cause, then `tgate resume -s %d`.\n",
				iv.Type, iv.Summary, sprintDir, sprint)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if jsonOut {
		emitJSONReport(cfg.Output.Dir, sprint)
	} else {
		printSprintSummary(sprintDir)
	}
	return nil
}

func newPauseCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pause",
		Short: "Cooperative pause: state preserved, resumable",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadForProjectWithProfile(".", profileFlag(cmd))
			if err != nil {
				return err
			}
			sprint, err := cmd.Flags().GetInt("sprint")
			if err != nil {
				return err
			}
			dir := filepath.Join(cfg.Output.Dir, "sprint_"+strconv.Itoa(sprint))
			if err := pipeline.PauseRequest(dir); err != nil {
				return err
			}
			fmt.Printf("pause requested for sprint %d: the pipeline stops at the next checkpoint\n", sprint)
			return nil
		},
	}
	cmd.Flags().IntP("sprint", "s", 1, "sprint number")
	cmd.Flags().String("profile", "", "config profile to apply")
	return cmd
}

func emitJSONReport(output string, sprint int) {
	rep, err := loadSprintReport(output, sprint)
	if err != nil {
		fmt.Fprintln(os.Stderr, "report:", err)
		return
	}
	blob, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(blob))
}
