package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"
)

func newVersionCmd() *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print the tgate version",
		Run: func(cmd *cobra.Command, args []string) {
			if jsonOut {
				b, err := json.Marshal(map[string]string{"version": "tgate dev"})
				if err != nil {
					fmt.Fprintln(cmd.OutOrStdout(), `{"version":"tgate dev"}`)
				} else {
					fmt.Fprintln(cmd.OutOrStdout(), string(b))
				}
			} else {
				fmt.Fprintln(cmd.OutOrStdout(), "tgate dev")
			}
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print version as JSON")
	return cmd
}
