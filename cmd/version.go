package cmd

import (
	"encoding/json"
	"fmt"
	"runtime"

	"github.com/spf13/cobra"
)

// Version is the release version. It is stamped at build time via
// -ldflags "-X tgate/cmd.Version=..." (scripts/release.sh does this);
// the default is the in-development version.
var (
	Version = "0.0.1"
	Commit  = ""
)

// versionLine renders the human-readable version line.
func versionLine() string {
	line := "tgate " + Version + " (" + runtime.Version() + ")"
	if Commit != "" {
		short := Commit
		if len(short) > 12 {
			short = short[:12]
		}
		line = "tgate " + Version + " (" + short + ", " + runtime.Version() + ")"
	}
	return line
}

func newVersionCmd() *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print the tgate version",
		Run: func(cmd *cobra.Command, args []string) {
			if jsonOut {
				b, err := json.Marshal(map[string]string{
					"version": Version,
					"commit":  Commit,
					"go":      runtime.Version(),
				})
				if err != nil {
					fmt.Fprintln(cmd.OutOrStdout(), `{"version":"`+Version+`"}`)
				} else {
					fmt.Fprintln(cmd.OutOrStdout(), string(b))
				}
			} else {
				fmt.Fprintln(cmd.OutOrStdout(), versionLine())
			}
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print version as JSON")
	return cmd
}
