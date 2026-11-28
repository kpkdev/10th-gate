package cmd

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"tgate/internal/config"
)

func newProfileCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "profile",
		Short: "Manage named role/model profiles",
	}
	cmd.AddCommand(newProfileListCmd(), newProfileShowCmd(), newProfileUseCmd(), newProfileCreateCmd())
	return cmd
}

func loadGlobalConfig() (*config.Config, string, error) {
	path, err := config.GlobalPath()
	if err != nil {
		return nil, "", err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return nil, path, err
	}
	return cfg, path, nil
}

func newProfileListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List profiles",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _, err := loadGlobalConfig()
			if err != nil {
				return err
			}
			active := ""
			if meta, _ := config.ReadProjectMeta(detectRoot(".")); meta.Profile != "" {
				active = meta.Profile
			}
			for _, name := range cfg.ProfileNames() {
				mark := " "
				if name == active {
					mark = "*"
				}
				def := ""
				if name == cfg.DefaultProfile {
					def = " (default)"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s %s%s\n", mark, name, def)
			}
			if len(cfg.Profiles) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "no profiles defined")
			}
			return nil
		},
	}
}

func newProfileShowCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "show",
		Short: "Show the effective model/endpoint assignment",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadForProjectWithProfile(".", profileFlag(cmd))
			if err != nil {
				return err
			}
			meta, _ := config.ReadProjectMeta(detectRoot("."))
			active := profileFlag(cmd)
			source := "command"
			if active == "" {
				active = meta.Profile
				source = "project"
			}
			if active == "" {
				active = cfg.DefaultProfile
				source = "default"
			}
			if active == "" {
				source = "base"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "active profile: %s (%s)\n\n", active, source)
			for _, role := range []string{"architect", "builder", "executor", "reviewer"} {
				fmt.Fprintf(cmd.OutOrStdout(), "%-10s model=%-24s endpoint=%s key_env=%s\n",
					role, cfg.ModelFor(role), cfg.EndpointFor(role), keyEnvName(cfg, role))
			}
			return nil
		},
	}
	cmd.Flags().String("profile", "", "show this profile instead of the project selection")
	return cmd
}

func keyEnvName(cfg *config.Config, role string) string {
	// Key values never leave the environment; show only the configured name.
	for _, key := range []string{role, cfg.ModelFor(role)} {
		if v := cfg.ModelAPIKeyEnv[key]; v != "" {
			return v
		}
	}
	if cfg.LLM.APIKeyEnv != "" {
		return cfg.LLM.APIKeyEnv
	}
	return "-"
}

func newProfileUseCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "use <name>",
		Short: "Select a profile for the current project",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _, err := loadGlobalConfig()
			if err != nil {
				return err
			}
			name := args[0]
			if _, ok := cfg.Profiles[name]; !ok {
				return fmt.Errorf("profile %q is not defined", name)
			}
			root := detectRoot(".")
			meta, err := config.ReadProjectMeta(root)
			if err != nil {
				return err
			}
			meta.Profile = name
			if err := config.WriteProjectMeta(root, meta); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "project profile: %s\n", name)
			return nil
		},
	}
	return cmd
}

func newProfileCreateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a named profile from flags or the current base models",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, path, err := loadGlobalConfig()
			if err != nil {
				return err
			}
			name := args[0]
			if name == "" {
				return fmt.Errorf("profile name is required")
			}
			p := config.Profile{
				Architect: cmd.Flag("architect").Value.String(),
				Builder:   cmd.Flag("builder").Value.String(),
				Executor:  cmd.Flag("executor").Value.String(),
				Reviewer:  cmd.Flag("reviewer").Value.String(),
			}
			if p.Architect == "" {
				p.Architect = cfg.ModelFor("architect")
			}
			if p.Builder == "" {
				p.Builder = cfg.ModelFor("builder")
			}
			if p.Executor == "" {
				p.Executor = cfg.ModelFor("executor")
			}
			if p.Reviewer == "" {
				p.Reviewer = cfg.ModelFor("reviewer")
			}
			epFlags, _ := cmd.Flags().GetStringArray("model-endpoint")
			keyFlags, _ := cmd.Flags().GetStringArray("model-key-env")
			p.ModelEndpoints, err = parseRoleMap(epFlags, true)
			if err != nil {
				return err
			}
			p.ModelAPIKeyEnv, err = parseRoleMap(keyFlags, false)
			if err != nil {
				return err
			}
			p.ModelEndpoints = normalizeRoleMap(p.ModelEndpoints)
			p.ModelAPIKeyEnv = normalizeRoleMap(p.ModelAPIKeyEnv)
			if _, exists := cfg.Profiles[name]; exists {
				return fmt.Errorf("profile %q already exists in %s; edit that block or choose another name", name, path)
			}
			defaultProfile, _ := cmd.Flags().GetBool("default")
			if err := appendProfile(path, name, p, defaultProfile); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "profile %s appended to %s\n", name, path)
			fmt.Fprintf(cmd.OutOrStdout(), "select it with: tgate profile use %s\n", name)
			return nil
		},
	}
	cmd.Flags().String("architect", "", "architect model")
	cmd.Flags().String("builder", "", "builder model")
	cmd.Flags().String("executor", "", "executor model")
	cmd.Flags().String("reviewer", "", "reviewer model")
	cmd.Flags().StringArray("model-endpoint", nil, "per-role endpoint: role=URL")
	cmd.Flags().StringArray("model-key-env", nil, "per-role key env: role=ENV")
	cmd.Flags().Bool("default", false, "make this the default profile")
	return cmd
}

func profileFlag(cmd *cobra.Command) string {
	name, _ := cmd.Flags().GetString("profile")
	return name
}

func appendProfile(path, name string, p config.Profile, makeDefault bool) error {
	blob, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var b strings.Builder
	b.Write(blob)
	if !strings.HasSuffix(b.String(), "\n") {
		b.WriteString("\n")
	}
	b.WriteString("\n[profiles." + name + "]\n")
	if p.Architect != "" {
		b.WriteString("architect = " + strconv.Quote(p.Architect) + "\n")
	}
	if p.Builder != "" {
		b.WriteString("builder = " + strconv.Quote(p.Builder) + "\n")
	}
	if p.Executor != "" {
		b.WriteString("executor = " + strconv.Quote(p.Executor) + "\n")
	}
	if p.Reviewer != "" {
		b.WriteString("reviewer = " + strconv.Quote(p.Reviewer) + "\n")
	}
	if len(p.ModelEndpoints) > 0 {
		b.WriteString("\n[profiles." + name + ".model_endpoints]\n")
		for _, role := range sortedKeys(p.ModelEndpoints) {
			b.WriteString(role + " = " + strconv.Quote(p.ModelEndpoints[role]) + "\n")
		}
	}
	if len(p.ModelAPIKeyEnv) > 0 {
		b.WriteString("\n[profiles." + name + ".model_api_key_env]\n")
		for _, role := range sortedKeys(p.ModelAPIKeyEnv) {
			b.WriteString(role + " = " + strconv.Quote(p.ModelAPIKeyEnv[role]) + "\n")
		}
	}
	body := []byte(b.String())
	if makeDefault {
		body, err = setDefaultProfile(body, name)
		if err != nil {
			return err
		}
	}
	return os.WriteFile(path, body, 0o644)
}

func setDefaultProfile(blob []byte, name string) ([]byte, error) {
	lines := strings.Split(string(blob), "\n")
	line := "default_profile = " + strconv.Quote(name)
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "default_profile") {
			lines[i] = line
			return []byte(strings.Join(lines, "\n")), nil
		}
	}
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "[") {
			lines = append(lines[:i], append([]string{line, ""}, lines[i:]...)...)
			return []byte(strings.Join(lines, "\n")), nil
		}
	}
	return []byte(strings.Join(append(lines, line), "\n")), nil
}
