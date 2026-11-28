package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"tgate/internal/capabilities"
	"tgate/internal/config"
)

func newDoctorCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Probe each role's endpoint/model and cache capabilities",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadForProjectWithProfile(".", profileFlag(cmd))
			if err != nil {
				return err
			}
			roleFilter, _ := cmd.Flags().GetString("role")
			timeout, _ := cmd.Flags().GetDuration("timeout")
			asJSON, _ := cmd.Flags().GetBool("json")
			ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()
			cache, _ := capabilities.Load()
			if cache == nil {
				cache = capabilities.Cache{}
			}

			roles := []string{"architect", "builder_a", "builder_b", "executor", "reviewer"}
			var entries []capabilities.Entry
			for _, role := range roles {
				if roleFilter != "" && roleFilter != role {
					continue
				}
				model := cfg.ModelFor(role)
				endpoint := cfg.EndpointFor(role)
				key, err := cfg.ResolveAPIKeyFor(role)
				if err != nil {
					return err
				}
				e := capabilities.Probe(ctx, role, endpoint, key, model)
				cache[role] = e
				entries = append(entries, e)
				if ctx.Err() != nil {
					break
				}
			}
			if err := capabilities.Save(cache); err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(entries)
			}
			for _, e := range entries {
				fmt.Fprintf(cmd.OutOrStdout(), "%-10s %-16s %s\n", e.Role, e.Model, e.Endpoint)
				fmt.Fprintf(cmd.OutOrStdout(), "  models=%v chat=%v tools=%v schema=%s\n",
					e.ModelsOK, e.ChatOK, e.ToolsOK, strings.Join(e.SchemaModes, ","))
				if e.Error != "" {
					fmt.Fprintf(cmd.OutOrStdout(), "  error: %s\n", e.Error)
				}
			}
			cacheDir, _ := config.GlobalDir()
			fmt.Fprintf(cmd.OutOrStdout(), "\ncache: %s\n", filepath.Join(cacheDir, "capabilities.json"))
			return nil
		},
	}
	cmd.Flags().String("role", "", "probe one role only")
	cmd.Flags().Duration("timeout", 3*time.Minute, "overall probe timeout")
	cmd.Flags().Bool("json", false, "machine-readable output")
	cmd.Flags().String("profile", "", "config profile to apply")
	return cmd
}
