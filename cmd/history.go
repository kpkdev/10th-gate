package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"tgate/internal/config"
	"tgate/internal/history"
)

// History is the read side of ~/.tgate/history.db: the cross-project sprint
// measurement table. Read-only; it never touches the event logs.
func newHistoryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "history",
		Short: "Global sprint history from ~/.tgate/history.db (read-only)",
		RunE: func(cmd *cobra.Command, args []string) error {
			limit, _ := cmd.Flags().GetInt("limit")
			asJSON, _ := cmd.Flags().GetBool("json")
			projectOnly, _ := cmd.Flags().GetBool("project")
			// Read-side: survive a broken or missing config — the history DB
			// path defaults to ~/.tgate/history.db.
			dbPath, err := historyDBPathForRead()
			if err != nil {
				return err
			}
			db, err := history.Open(dbPath)
			if err != nil {
				return err
			}
			defer db.Close()
			var entries []history.Entry
			if projectOnly {
				root, rerr := os.Getwd()
				if rerr == nil {
					if abs, aerr := filepath.Abs(root); aerr == nil {
						root = abs
					}
					if resolved, rerr := filepath.EvalSymlinks(root); rerr == nil {
						root = resolved
					}
				}
				entries, err = db.ListProject(cmd.Context(), root, limit)
			} else {
				entries, err = db.List(cmd.Context(), limit)
			}
			if err != nil {
				return err
			}
			if entries == nil {
				entries = []history.Entry{}
			}
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(entries)
			}
			if len(entries) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "no sprint history yet (history is recorded when [history] enabled = true and a sprint ends)")
				return nil
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tWHEN\tPROJECT\tSTACK\tSPRINT\tOUTCOME\tFIX\tGATE-FAIL\tREVIEWS\tDEGEN\tTOTAL-S\tVERDICTS\tEXECUTOR/REVIEWER")
			for _, e := range entries {
				proj := filepath.Base(e.ProjectRoot)
				verdicts := "-"
				if len(e.Verdicts) > 0 {
					verdicts = joinComma(e.Verdicts)
				}
				models := e.Models["executor"] + " / " + e.Models["reviewer"]
				fmt.Fprintf(w, "%d\t%s\t%s\t%s\tsprint_%d\t%s\t%d\t%d\t%d\t%d\t%.1f\t%s\t%s\n",
					e.ID, e.RecordedAt.Format("2006-01-02 15:04"), proj, e.TechStack, e.Sprint,
					e.Outcome, e.FixCycles, e.GateFailures, e.Reviews, e.DegenerateEmpty,
					float64(e.TotalMS)/1000, verdicts, models)
			}
			return w.Flush()
		},
	}
	cmd.Flags().Int("limit", 30, "max rows (newest first)")
	cmd.Flags().Bool("json", false, "machine-readable output")
	cmd.Flags().Bool("project", false, "only the current project")
	return cmd
}

func historyDBPathForRead() (string, error) {
	if cfg, err := config.LoadForProject("."); err == nil {
		return cfg.HistoryDBPath()
	}
	return config.DefaultHistoryDBPath()
}

func joinComma(v []string) string {
	out := ""
	for i, s := range v {
		if i > 0 {
			out += ","
		}
		out += s
	}
	return out
}
