package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const base = `
[project]
root = "."
tech_stack = "Go/CLI"

[models]
executor = "e"
reviewer = "r"
builder_b = "b"

[review]
detection_temp_default = 0.8
detection_temp_schedule = [0.8, 0.6]
fail_on = ["blocker", "major"]
max_findings = 20

[pipeline]
mode = "precise"
chunk_size_lines = 100
max_gate_attempts = 2

[gates]
compile = ["go", "build", "./..."]
test = ["go", "test", "./..."]

[llm]
endpoint = "http://127.0.0.1:8080"
structured_output = "auto"

[output]
dir = "./tgate-output"
`

func loadText(t *testing.T, text string) (*Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tgate.toml")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestLoadDefaults(t *testing.T) {
	c, err := loadText(t, base)
	if err != nil {
		t.Fatal(err)
	}
	if c.Pipeline.ChunkSizeLines != 100 || c.Review.MaxFindings != 20 || c.Review.DetectionSamples != 1 || c.Output.Dir != "./tgate-output" {
		t.Fatalf("got %+v", c)
	}
	if err := c.ValidateForRun(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRejectsBadValues(t *testing.T) {
	cases := []struct {
		old, new, want string
	}{
		{`mode = "precise"`, `mode = "turbo"`, "pipeline.mode"},
		{`compile = ["go", "build", "./..."]`, `compile = []`, "gates.compile"},
		{`endpoint = "http://127.0.0.1:8080"`, `endpoint = "not a url"`, "llm.endpoint"},
		{`structured_output = "auto"`, `structured_output = "magic"`, "structured_output"},
		{`detection_temp_default = 0.8`, `detection_temp_default = 9`, "detection_temp_default"},
		{`max_findings = 20`, `max_findings = -1`, "max_findings"},
		{`max_findings = 20`, "max_findings = 20\ndetection_samples = 9", "detection_samples"},
		{`fail_on = ["blocker", "major"]`, `fail_on = ["critical"]`, "fail_on"},
	}
	for _, tc := range cases {
		_, err := loadText(t, strings.Replace(base, tc.old, tc.new, 1))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: got %v", tc.want, err)
		}
	}
}

func TestDetectionTempSchedule(t *testing.T) {
	c, err := loadText(t, base)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.DetectionTemp(0); got != 0.8 {
		t.Fatalf("pass 0: %v", got)
	}
	if got := c.DetectionTemp(1); got != 0.6 {
		t.Fatalf("pass 1: %v", got)
	}
	if got := c.DetectionTemp(7); got != 0.8 {
		t.Fatalf("fallback: %v", got)
	}
}

func TestValidateForRunNeedsRoles(t *testing.T) {
	c, err := loadText(t, strings.Replace(base, "builder_b = \"b\"\n", "", 1))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ValidateForRun(); err == nil || !strings.Contains(err.Error(), "builder_b") {
		t.Fatalf("got %v", err)
	}
}

func TestBuilderModelFallsBackToSingleBuilder(t *testing.T) {
	text := strings.Replace(base, "builder_b = \"b\"", "builder = \"combined\"", 1)
	c, err := loadText(t, text)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ValidateForRun(); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"builder_a", "builder_b"} {
		if got := c.ModelFor(role); got != "combined" {
			t.Fatalf("%s: %q", role, got)
		}
	}
}

func TestPerModelEndpointAndKey(t *testing.T) {
	cfg := &Config{
		Models: map[string]string{
			"architect": "deepseek-v4.1-flash",
			"builder_a": "qwen38",
		},
		LLM: LLM{Endpoint: "http://local/v1", APIKeyEnv: "LOCAL_KEY"},
		ModelEndpoints: map[string]string{
			"architect": "https://api.deepseek.com/v1",
		},
		ModelAPIKeyEnv: map[string]string{
			"architect": "DEEPSEEK_API_KEY",
		},
	}
	if got := cfg.EndpointFor("architect"); got != "https://api.deepseek.com/v1" {
		t.Fatalf("architect endpoint = %q", got)
	}
	if got := cfg.EndpointFor("builder_a"); got != "http://local/v1" {
		t.Fatalf("builder endpoint = %q", got)
	}
	t.Setenv("DEEPSEEK_API_KEY", "sk-test")
	key, err := cfg.ResolveAPIKeyFor("architect")
	if err != nil || key != "sk-test" {
		t.Fatalf("architect key = %q, %v", key, err)
	}
	if got := cfg.EndpointFor("unknown"); got != "http://local/v1" {
		t.Fatalf("fallback endpoint = %q", got)
	}
}

func TestModelEndpointByModelID(t *testing.T) {
	cfg := &Config{
		Models:         map[string]string{"reviewer": "deepseek-chat"},
		LLM:            LLM{Endpoint: "http://local/v1"},
		ModelEndpoints: map[string]string{"deepseek-chat": "https://api.deepseek.com/v1"},
	}
	if got := cfg.EndpointFor("reviewer"); got != "https://api.deepseek.com/v1" {
		t.Fatalf("endpoint = %q", got)
	}
}

func TestProjectTechStackFile(t *testing.T) {
	root := t.TempDir()
	if _, err := ReadProjectTechStack(root); err != nil {
		t.Fatal(err)
	}
	if err := WriteProjectTechStack(root, "Go"); err != nil {
		t.Fatal(err)
	}
	got, err := ReadProjectTechStack(root)
	if err != nil || got != "Go" {
		t.Fatalf("stack = %q, err=%v", got, err)
	}
	cfg := &Config{Project: Project{Root: root}}
	if got, err := cfg.TechStack(); err != nil || got != "Go" {
		t.Fatalf("cfg stack = %q, err=%v", got, err)
	}
}

func TestParseTechStackVariants(t *testing.T) {
	for _, text := range []string{
		"tech_stack: Go",
		"Tech Stack: Go",
		"**tech_stack**: Go",
		"---\ntech_stack: `Go`\n---",
	} {
		if got := ParseTechStack(text); got != "Go" {
			t.Fatalf("ParseTechStack(%q) = %q", text, got)
		}
	}
	if got := ParseTechStack("# no stack here"); got != "" {
		t.Fatalf("unexpected stack %q", got)
	}
}

func TestProjectMetaGatesRoundTrip(t *testing.T) {
	root := t.TempDir()
	meta := ProjectMeta{
		TechStack: "Rust", Spec: "SPEC.md",
		Gates: Gates{Compile: []string{"cargo", "build"}, Test: []string{"cargo", "test"}},
	}
	if err := WriteProjectMeta(root, meta); err != nil {
		t.Fatal(err)
	}
	got, err := ReadProjectMeta(root)
	if err != nil {
		t.Fatal(err)
	}
	if got.TechStack != "Rust" || len(got.Gates.Compile) != 2 || got.Gates.Compile[0] != "cargo" {
		t.Fatalf("meta = %+v", got)
	}
}

func TestGlobalPathUsesXDGOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix path test")
	}
	t.Setenv("XDG_CONFIG_HOME", "/tmp/xdg-test")
	p, err := GlobalPath()
	if err != nil {
		t.Fatal(err)
	}
	if p != "/tmp/xdg-test/10th-gate/tgate.toml" {
		t.Fatalf("path = %q", p)
	}
}

func TestLoadForProjectOverlaysGates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	dir := filepath.Join(home, ".config", "10th-gate")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	global := `[project]
root = "."
[models]
planner = "p"
executor = "e"
reviewer = "r"
builder = "b"
[gates]
compile = ["go", "build", "./..."]
test = ["go", "test", "./..."]
[llm]
endpoint = "http://local/v1"
[output]
dir = "./tgate-output"
`
	if err := os.WriteFile(filepath.Join(dir, "tgate.toml"), []byte(global), 0o644); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := WriteProjectMeta(root, ProjectMeta{
		TechStack: "Go",
		Gates:     Gates{Compile: []string{"go", "vet", "./..."}, Test: []string{"go", "test", "-count=1", "./..."}},
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadForProject(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Gates.Compile[1] != "vet" || cfg.Gates.Test[2] != "-count=1" {
		t.Fatalf("gates = %+v", cfg.Gates)
	}
	if cfg.Project.Root != root {
		t.Fatalf("root = %q", cfg.Project.Root)
	}
}

func TestPlannerAliases(t *testing.T) {
	// planner and plan are legacy spellings of the architect seat
	// (roles.Planner == roles.Architect); a legacy [models] planner entry
	// must reach the architect, not be silently dead or land on builder.
	cfg := &Config{Models: map[string]string{"planner": "legacy", "builder": "builder-model"}}
	if got := cfg.ModelFor("architect"); got != "legacy" {
		t.Fatalf("architect from planner key = %q", got)
	}
	if got := cfg.ModelFor("planner"); got != "legacy" {
		t.Fatalf("planner alias = %q", got)
	}
	if got := cfg.ModelFor("builder"); got != "builder-model" {
		t.Fatalf("builder = %q", got)
	}
	cfg.Models = map[string]string{"plan": "arch"}
	if got := cfg.ModelFor("architect"); got != "arch" {
		t.Fatalf("architect alias = %q", got)
	}
	// Builder-only minimal config still runs the architect seat as fallback.
	cfg.Models = map[string]string{"builder": "only-b"}
	if got := cfg.ModelFor("architect"); got != "only-b" {
		t.Fatalf("architect fallback = %q", got)
	}
	// Endpoint overrides follow the same alias groups.
	cfg.Models = map[string]string{"planner": "legacy"}
	cfg.ModelEndpoints = map[string]string{"planner": "http://architect/v1"}
	if got := cfg.EndpointFor("architect"); got != "http://architect/v1" {
		t.Fatalf("architect endpoint via planner key = %q", got)
	}
}

func TestApplyProfileOverlaysBase(t *testing.T) {
	c := &Config{
		Models: map[string]string{"architect": "base-a", "builder": "base-b", "executor": "base-e", "reviewer": "base-r"},
		Profiles: map[string]Profile{
			"frontier": {
				Architect:      "deepseek",
				Reviewer:       "critic",
				ModelEndpoints: map[string]string{"architect": "https://api.deepseek.com/v1"},
				ModelAPIKeyEnv: map[string]string{"architect": "DEEPSEEK_API_KEY"},
			},
		},
	}
	if err := c.ApplyProfile("frontier"); err != nil {
		t.Fatal(err)
	}
	if c.ModelFor("architect") != "deepseek" || c.ModelFor("reviewer") != "critic" {
		t.Fatalf("models = %+v", c.Models)
	}
	if c.ModelFor("builder") != "base-b" || c.ModelFor("executor") != "base-e" {
		t.Fatalf("base models changed: %+v", c.Models)
	}
	if c.EndpointFor("architect") != "https://api.deepseek.com/v1" {
		t.Fatalf("endpoint = %q", c.EndpointFor("architect"))
	}
	if err := c.ApplyProfile("missing"); err == nil {
		t.Fatal("expected missing profile error")
	}
}

func TestProjectProfileRoundTrip(t *testing.T) {
	root := t.TempDir()
	meta := ProjectMeta{TechStack: "Go", Profile: "frontier", Gates: Gates{Compile: []string{"go", "build"}}}
	if err := WriteProjectMeta(root, meta); err != nil {
		t.Fatal(err)
	}
	got, err := ReadProjectMeta(root)
	if err != nil || got.Profile != "frontier" {
		t.Fatalf("meta = %+v err=%v", got, err)
	}
}

// writeGlobalConfig writes a global config under a temp HOME and returns the root.
func writeGlobalConfig(t *testing.T, body string) (root string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	dir := filepath.Join(home, ".config", "10th-gate")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if body != "" {
		if err := os.WriteFile(filepath.Join(dir, "tgate.toml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return t.TempDir()
}

const validGlobalConfig = `[project]
root = "."
[models]
architect = "a"
builder = "b"
executor = "e"
reviewer = "r"
[gates]
compile = ["go", "build", "./..."]
test = ["go", "test", "./..."]
[llm]
endpoint = "http://local/v1"
[output]
dir = "./tgate-output"
`

func TestMalformedGlobalConfigIsNotSilentlyReplaced(t *testing.T) {
	root := writeGlobalConfig(t, "[project\nthis is not toml")
	// A legacy root tgate.toml must NOT be silently used when the global
	// config exists but is malformed.
	if err := os.WriteFile(filepath.Join(root, "tgate.toml"), []byte(validGlobalConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadForProject(root)
	if err == nil {
		t.Fatal("expected malformed global config to be an error, not a legacy fallback")
	}
}

func TestMissingGlobalAndLegacyIsReadableError(t *testing.T) {
	root := writeGlobalConfig(t, "")
	_, err := LoadForProject(root)
	if err == nil {
		t.Fatal("expected an error when neither global nor legacy config exists")
	}
}

func TestBrokenProjectFileIsHardError(t *testing.T) {
	root := writeGlobalConfig(t, validGlobalConfig)
	// Project file exists but its gates block has a typo'd key: hard error,
	// never a silent fallback to the global gates.
	broken := "tech_stack: Go\n\n```toml\n[gates]\ncomplie = [\"go\", \"build\"]\ntest = [\"go\", \"test\"]\n```\n"
	if err := os.WriteFile(filepath.Join(root, ProjectFileName), []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadForProject(root); err == nil {
		t.Fatal("expected typo'd gates key in project file to be an error")
	}
}

func TestProjectMetaFenceStrictness(t *testing.T) {
	// ```tomlfoo must not open a gates block; a spec: line inside a fence is
	// not metadata.
	meta, err := ParseProjectMeta("tech_stack: Go\n\n```tomlfoo\n[gates]\ncompile = [\"x\"]\n```\n\n```\nspec: NOT-A-SPEC.md\n```\nspec: SPEC.md\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(meta.Gates.Compile) != 0 {
		t.Fatalf("tomlfoo fence leaked gates: %+v", meta.Gates)
	}
	if meta.Spec != "SPEC.md" {
		t.Fatalf("spec = %q, want SPEC.md (fence content must not match)", meta.Spec)
	}
	if _, err := ParseProjectMeta("```toml\n[gates]\ncompile = [\"x\"]\n"); err == nil {
		t.Fatal("expected unterminated toml fence to be an error")
	}
}

func TestValidateRejectsShellAndWholesaleAllowlist(t *testing.T) {
	base := func() *Config {
		c := &Config{}
		c.Project.Root = "."
		c.Gates = Gates{Compile: []string{"go", "build"}, Test: []string{"go", "test"}}
		c.LLM.Endpoint = "http://local/v1"
		c.applyDefaults()
		return c
	}
	c := base()
	c.Gates.Compile = []string{"sh", "-c", "exit 1"}
	if err := c.validate(); err == nil || !strings.Contains(err.Error(), "shell") {
		t.Fatalf("shell gate: %v", err)
	}
	c = base()
	c.Tools.AllowedCommands = []AllowedCommand{{Program: "bash"}}
	if err := c.validate(); err == nil || !strings.Contains(err.Error(), "shell") {
		t.Fatalf("shell allowlist: %v", err)
	}
	c = base()
	c.Tools.AllowedCommands = []AllowedCommand{{Program: "git"}}
	if err := c.validate(); err == nil || !strings.Contains(err.Error(), "wholesale") {
		t.Fatalf("wholesale allowlist: %v", err)
	}
	c = base()
	c.Tools.AllowedCommands = []AllowedCommand{{Program: "git", ArgsPrefix: []string{"diff", "status", "log"}}}
	if err := c.validate(); err != nil {
		t.Fatalf("prefixed allowlist should pass: %v", err)
	}
}

func TestLiteralAPIKeyRefused(t *testing.T) {
	base := func() *Config {
		c := &Config{}
		c.Project.Root = "."
		c.Gates = Gates{Compile: []string{"go", "build"}, Test: []string{"go", "test"}}
		c.LLM.Endpoint = "http://local/v1"
		c.applyDefaults()
		return c
	}
	c := base()
	c.LLM.APIKey = "sk-literal"
	if err := c.validate(); err == nil || !strings.Contains(err.Error(), "api_key") {
		t.Fatalf("validate should refuse literal api_key: %v", err)
	}
	if err := c.ValidateForRun(); err == nil || !strings.Contains(err.Error(), "api_key") {
		t.Fatalf("ValidateForRun should refuse literal api_key: %v", err)
	}
	if _, err := c.ResolveAPIKey(); err == nil || !strings.Contains(err.Error(), "api_key") {
		t.Fatalf("ResolveAPIKey should refuse literal api_key: %v", err)
	}
	// env-based keys are the supported path
	c = base()
	t.Setenv("TGATE_TEST_KEY", "sk-from-env")
	c.LLM.APIKeyEnv = "TGATE_TEST_KEY"
	if err := c.validate(); err != nil {
		t.Fatalf("api_key_env config should validate: %v", err)
	}
	k, err := c.ResolveAPIKey()
	if err != nil || k != "sk-from-env" {
		t.Fatalf("ResolveAPIKey = %q, %v", k, err)
	}
}
