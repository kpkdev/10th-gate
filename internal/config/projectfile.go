package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
)

// ProjectFileName is project-scoped metadata. It lives next to the source;
// machine-wide configuration lives in GlobalPath.
const ProjectFileName = "10th-gate-project.md"

var techStackLineRE = regexp.MustCompile(`(?i)^\s*(?:\*\*)?tech[_ ]?stack(?:\*\*)?\s*:\s*(.+?)\s*$`)
var specLineRE = regexp.MustCompile(`(?i)^\s*spec\s*:\s*(.+?)\s*$`)
var profileLineRE = regexp.MustCompile(`(?i)^\s*profile\s*:\s*(.+?)\s*$`)

// ProjectMeta is the project-scoped half of configuration.
type ProjectMeta struct {
	TechStack string
	Spec      string
	Profile   string
	Gates     Gates
}

// GlobalDir is the machine-wide config directory:
//   - Unix/macOS: $XDG_CONFIG_HOME/10th-gate or ~/.config/10th-gate
//   - Windows:    %LOCALAPPDATA%/10th-gate
func GlobalDir() (string, error) {
	if runtime.GOOS == "windows" {
		base := os.Getenv("LOCALAPPDATA")
		if base == "" {
			base = os.Getenv("APPDATA")
		}
		if base == "" {
			return "", fmt.Errorf("tgate: LOCALAPPDATA is not set")
		}
		return filepath.Join(base, "10th-gate"), nil
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "10th-gate"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "10th-gate"), nil
}

// GlobalPath is the machine-wide tgate.toml path.
func GlobalPath() (string, error) {
	dir, err := GlobalDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "tgate.toml"), nil
}

// LoadForProject loads the machine-wide config and overlays project-scoped
// gates/spec from 10th-gate-project.md. Legacy project-root tgate.toml files
// are accepted only when no global config exists.
func LoadForProject(root string) (*Config, error) {
	return LoadForProjectWithProfile(root, "")
}

// LoadForProjectWithProfile loads base config, applies project-scoped
// gates/spec, then applies exactly one profile: the explicit override when
// non-empty, otherwise the profile selected in 10th-gate-project.md.
func LoadForProjectWithProfile(root, profile string) (*Config, error) {
	path, err := GlobalPath()
	if err != nil {
		return nil, err
	}
	cfg, err := Load(path)
	if err != nil {
		legacy := filepath.Join(root, "tgate.toml")
		if _, statErr := os.Stat(legacy); statErr == nil {
			cfg, err = Load(legacy)
			if err != nil {
				return nil, err
			}
			cfg.Project.Root = root
			if meta, metaErr := ReadProjectMeta(root); metaErr == nil {
				cfg.ApplyProjectMeta(meta)
				selected := profile
				if selected == "" {
					selected = meta.Profile
				}
				if err := cfg.ApplyProfile(selected); err != nil {
					return nil, err
				}
			}
			return cfg, nil
		}
		return nil, fmt.Errorf("tgate: no global config at %s; run `tgate init`", path)
	}
	cfg.Project.Root = root
	if meta, metaErr := ReadProjectMeta(root); metaErr == nil {
		cfg.ApplyProjectMeta(meta)
		selected := profile
		if selected == "" {
			selected = meta.Profile
		}
		if err := cfg.ApplyProfile(selected); err != nil {
			return nil, err
		}
	}
	return cfg, nil
}

// ApplyProjectMeta overlays project-scoped values on the global config.
func (c *Config) ApplyProjectMeta(meta ProjectMeta) {
	if meta.Spec != "" {
		c.Project.Spec = meta.Spec
	}
	if len(meta.Gates.Compile) > 0 {
		c.Gates.Compile = append([]string{}, meta.Gates.Compile...)
	}
	if len(meta.Gates.Test) > 0 {
		c.Gates.Test = append([]string{}, meta.Gates.Test...)
	}
}

// ParseProjectMeta reads tech_stack/spec lines and an optional fenced TOML
// gates block.
func ParseProjectMeta(text string) ProjectMeta {
	var meta ProjectMeta
	for _, line := range strings.Split(text, "\n") {
		if m := techStackLineRE.FindStringSubmatch(line); m != nil {
			meta.TechStack = strings.Trim(strings.TrimSpace(m[1]), "`\"'")
		}
		if m := specLineRE.FindStringSubmatch(line); m != nil {
			meta.Spec = strings.Trim(strings.TrimSpace(m[1]), "`\"'")
		}
		if m := profileLineRE.FindStringSubmatch(line); m != nil {
			meta.Profile = strings.Trim(strings.TrimSpace(m[1]), "`\"'")
		}
	}
	if i := strings.Index(text, "```toml"); i >= 0 {
		rest := text[i+len("```toml"):]
		if j := strings.Index(rest, "```"); j >= 0 {
			var wrapper struct {
				Gates Gates `toml:"gates"`
			}
			_ = toml.Unmarshal([]byte(rest[:j]), &wrapper)
			meta.Gates = wrapper.Gates
		}
	}
	return meta
}

// ReadProjectMeta reads project-scoped metadata.
func ReadProjectMeta(root string) (ProjectMeta, error) {
	blob, err := os.ReadFile(filepath.Join(root, ProjectFileName))
	if err != nil {
		if os.IsNotExist(err) {
			return ProjectMeta{}, nil
		}
		return ProjectMeta{}, err
	}
	return ParseProjectMeta(string(blob)), nil
}

// WriteProjectMeta writes the canonical project metadata file.
func WriteProjectMeta(root string, meta ProjectMeta) error {
	meta.TechStack = strings.TrimSpace(meta.TechStack)
	if meta.TechStack == "" {
		return fmt.Errorf("config: tech stack is empty")
	}
	var b strings.Builder
	b.WriteString("# 10th Gate project\n\n")
	b.WriteString("tech_stack: " + meta.TechStack + "\n")
	if meta.Spec != "" {
		b.WriteString("spec: " + meta.Spec + "\n")
	}
	if meta.Profile != "" {
		b.WriteString("profile: " + meta.Profile + "\n")
	}
	b.WriteString("\n<!-- Project-scoped. Global models/endpoints live in ~/.config/10th-gate/tgate.toml. -->\n")
	if len(meta.Gates.Compile) > 0 || len(meta.Gates.Test) > 0 {
		b.WriteString("\n```toml\n[gates]\n")
		if len(meta.Gates.Compile) > 0 {
			b.WriteString("compile = " + tomlArray(meta.Gates.Compile) + "\n")
		}
		if len(meta.Gates.Test) > 0 {
			b.WriteString("test = " + tomlArray(meta.Gates.Test) + "\n")
		}
		b.WriteString("```\n")
	}
	return os.WriteFile(filepath.Join(root, ProjectFileName), []byte(b.String()), 0o644)
}

// ReadProjectTechStack reads the project metadata file at root.
func ReadProjectTechStack(root string) (string, error) {
	meta, err := ReadProjectMeta(root)
	return meta.TechStack, err
}

// WriteProjectTechStack updates only the tech stack while preserving project
// gates and spec.
func WriteProjectTechStack(root, stack string) error {
	meta, err := ReadProjectMeta(root)
	if err != nil {
		return err
	}
	meta.TechStack = stack
	return WriteProjectMeta(root, meta)
}

// TechStack returns the project-scoped stack for prompts, gotchas, and
// renderers. The global tgate.toml is deliberately not consulted.
func (c *Config) TechStack() (string, error) {
	root, err := c.ProjectRoot()
	if err != nil {
		return "", err
	}
	stack, err := ReadProjectTechStack(root)
	if err != nil {
		return "", fmt.Errorf("tgate: cannot read %s: %w", ProjectFileName, err)
	}
	if stack == "" {
		return "", fmt.Errorf("tgate: %s is missing or has no tech_stack line; run `tgate init`", ProjectFileName)
	}
	return stack, nil
}

func tomlArray(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, v := range values {
		quoted = append(quoted, strconv.Quote(v))
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// ParseTechStack is the narrow compatibility helper for callers that only
// need the stack line.
func ParseTechStack(text string) string { return ParseProjectMeta(text).TechStack }
