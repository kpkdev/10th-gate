// Package config loads tgate.toml: the opinion layer. Schema validation
// happens here so a malformed config can never reach the pipeline.
package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
)

type Config struct {
	Project Project           `toml:"project"`
	Models  map[string]string `toml:"models"`
	// ModelEndpoints and ModelAPIKeyEnv override the global [llm] transport
	// for a role (or for an exact model ID). Role keys win over model keys.
	ModelEndpoints map[string]string  `toml:"model_endpoints"`
	ModelAPIKeyEnv map[string]string  `toml:"model_api_key_env"`
	Profiles       map[string]Profile `toml:"profiles"`
	DefaultProfile string             `toml:"default_profile"`
	Roles          map[string]bool    `toml:"roles"`
	Review         Review             `toml:"review"`
	Pipeline       Pipeline           `toml:"pipeline"`
	Gates          Gates              `toml:"gates"`
	Tools          Tools              `toml:"tools"`
	Gotchas        Gotchas            `toml:"gotchas"`
	History        History            `toml:"history"`
	LLM            LLM                `toml:"llm"`
	Output         Output             `toml:"output"`
}

type Project struct {
	Root string `toml:"root"`
	// TechStack is legacy compatibility only. Runtime reads ProjectFileName;
	// init writes the project file, not this field.
	TechStack string `toml:"tech_stack"`
	Spec      string `toml:"spec"`
}

// Gotchas configures the global stack-scoped memory. Disabled by default in
// the zero value so tests and offline runs never make surprise model calls.
type Gotchas struct {
	Enabled               bool   `toml:"enabled"`
	DB                    string `toml:"db"`
	CaptureModel          string `toml:"capture_model"`
	MaxPerPlan            int    `toml:"max_per_plan"`
	CaptureTimeoutSeconds int    `toml:"capture_timeout_seconds"`
}

// History configures the global sprint-history store. Disabled in the zero
// value so tests and offline runs never write to ~/.tgate unprompted; the
// init wizard writes enabled = true.
type History struct {
	Enabled bool   `toml:"enabled"`
	DB      string `toml:"db"`
}

type Review struct {
	DetectionTempDefault  float64   `toml:"detection_temp_default"`
	DetectionTempSchedule []float64 `toml:"detection_temp_schedule"`
	DetectionSeed         int       `toml:"detection_seed"`
	DetectionSamples      int       `toml:"detection_samples"`
	ReviewPendingGrace    int       `toml:"review_pending_grace"`
	FailOn                []string  `toml:"fail_on"`
	MaxFindings           int       `toml:"max_findings"`
}

type Pipeline struct {
	Mode             string `toml:"mode"`
	ReorderEnabled   *bool  `toml:"reorder_enabled"`
	ChunkSizeLines   int    `toml:"chunk_size_lines"`
	MaxGateAttempts  int    `toml:"max_gate_attempts"`
	MaxExecutorTurns int    `toml:"max_executor_turns"`
	MaxBuilderTurns  int    `toml:"max_builder_turns"`
	MaxReviewerTurns int    `toml:"max_reviewer_turns"`
	MaxFixTurns      int    `toml:"max_fix_turns"`
}

type Gates struct {
	Compile []string `toml:"compile"`
	Test    []string `toml:"test"`
}

type Tools struct {
	AllowedCommands []AllowedCommand `toml:"allowed_commands"`
}

type AllowedCommand struct {
	Program    string   `toml:"program"`
	ArgsPrefix []string `toml:"args_prefix"`
}

type LLM struct {
	Endpoint         string `toml:"endpoint"`
	StructuredOutput string `toml:"structured_output"`
	MaxTokens        int    `toml:"max_tokens"`
	APIKeyEnv        string `toml:"api_key_env"`
	APIKey           string `toml:"api_key"` // refused when set; use api_key_env so keys never land in version control
}

// Profile is a named role assignment. It overlays the base [models] block;
// empty fields keep the base value.
type Profile struct {
	Architect      string            `toml:"architect,omitempty"`
	Builder        string            `toml:"builder,omitempty"`
	Executor       string            `toml:"executor,omitempty"`
	Reviewer       string            `toml:"reviewer,omitempty"`
	ModelEndpoints map[string]string `toml:"model_endpoints,omitempty"`
	ModelAPIKeyEnv map[string]string `toml:"model_api_key_env,omitempty"`
}

type Output struct {
	Dir          string `toml:"dir"`
	ClearOnStart bool   `toml:"clear_on_start"`
	Diagnostic   bool   `toml:"diagnostic"`
}

// DetectionTemp resolves the temperature for the nth detection pass of a
// phase. Strictness ramps with attempts when a schedule is configured;
// beyond it, the project default applies.
func (c *Config) DetectionTemp(pass int) float64 {
	if pass >= 0 && pass < len(c.Review.DetectionTempSchedule) {
		return c.Review.DetectionTempSchedule[pass]
	}
	return c.Review.DetectionTempDefault
}

// Load reads, defaults, and validates a project config. Fail fast, with
// readable errors: a malformed config must never reach the pipeline.
func Load(path string) (*Config, error) {
	blob, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("tgate: cannot read %s: %w", path, err)
	}
	var c Config
	if err := toml.Unmarshal(blob, &c); err != nil {
		return nil, fmt.Errorf("tgate: malformed %s: %w", path, err)
	}
	c.applyDefaults()
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) applyDefaults() {
	if c.Project.Root == "" {
		c.Project.Root = "."
	}
	if c.Review.DetectionTempDefault == 0 {
		c.Review.DetectionTempDefault = 0.8
	}
	if len(c.Review.FailOn) == 0 {
		c.Review.FailOn = []string{"blocker", "major"}
	}
	if c.Review.MaxFindings == 0 {
		c.Review.MaxFindings = 20
	}
	if c.Review.DetectionSamples == 0 {
		c.Review.DetectionSamples = 1
	}
	if c.Pipeline.Mode == "" {
		c.Pipeline.Mode = "precise"
	}
	if c.Pipeline.ChunkSizeLines == 0 {
		c.Pipeline.ChunkSizeLines = 300
	}
	if c.Pipeline.MaxExecutorTurns == 0 {
		c.Pipeline.MaxExecutorTurns = 80
	}
	if c.Pipeline.MaxBuilderTurns == 0 {
		c.Pipeline.MaxBuilderTurns = 12
	}
	if c.Pipeline.MaxReviewerTurns == 0 {
		c.Pipeline.MaxReviewerTurns = 8
	}
	if c.Pipeline.MaxFixTurns == 0 {
		c.Pipeline.MaxFixTurns = 8
	}
	if c.Pipeline.MaxGateAttempts == 0 {
		c.Pipeline.MaxGateAttempts = 2
	}
	if c.Output.Dir == "" {
		c.Output.Dir = "./tgate-output"
	}
	if c.LLM.StructuredOutput == "" {
		c.LLM.StructuredOutput = "auto"
	}
	if c.Gotchas.MaxPerPlan == 0 {
		c.Gotchas.MaxPerPlan = 20
	}
	if c.Gotchas.CaptureTimeoutSeconds == 0 {
		c.Gotchas.CaptureTimeoutSeconds = 120
	}
}

// shellPrograms are interpreters that would reintroduce a shell by name.
// Decision 5: no shell anywhere in the process tree, including via config.
var shellPrograms = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "ksh": true, "dash": true,
	"fish": true, "csh": true, "tcsh": true, "cmd": true,
	"powershell": true, "pwsh": true,
}

func isShellProgram(program string) bool {
	p := strings.ToLower(program)
	p = strings.TrimSuffix(p, ".exe")
	return shellPrograms[p]
}

// validateCredentials refuses a literal bearer key in the config file: a key
// written into tgate.toml lands in version control. Keys come from the
// environment only, via api_key_env. Called from validate (load time) and
// ValidateForRun (run time).
func (c *Config) validateCredentials() error {
	if c.LLM.APIKey != "" {
		return fmt.Errorf("tgate: llm.api_key literal is refused; set llm.api_key_env to the name of an environment variable holding the key")
	}
	return nil
}

// validateCommandPolicy enforces the no-shell law and allowlist hygiene on
// gates and tools.allowed_commands. Called from validate (load time) and
// ValidateForRun (run time).
func (c *Config) validateCommandPolicy() error {
	for _, gate := range [][]string{c.Gates.Compile, c.Gates.Test} {
		if len(gate) == 0 || gate[0] == "" {
			return fmt.Errorf("tgate: gate commands must start with a program")
		}
		if isShellProgram(gate[0]) {
			return fmt.Errorf("tgate: gate program %q is a shell; no shell anywhere (Decision 5), use the tool's argv directly", gate[0])
		}
	}
	for _, ac := range c.Tools.AllowedCommands {
		if ac.Program == "" {
			return fmt.Errorf("tgate: tools.allowed_commands entry with an empty program")
		}
		if isShellProgram(ac.Program) {
			return fmt.Errorf("tgate: allowlisted program %q is a shell; no shell anywhere (Decision 5)", ac.Program)
		}
		if len(ac.ArgsPrefix) == 0 {
			return fmt.Errorf("tgate: allowlist %q is wholesale: prefix read-only subcommands (args_prefix), never allowlist a program bare (Decision 5)", ac.Program)
		}
	}
	return nil
}

func (c *Config) validate() error {
	if c.Pipeline.Mode != "precise" && c.Pipeline.Mode != "fast" {
		return fmt.Errorf("tgate: pipeline.mode must be precise or fast, got %q", c.Pipeline.Mode)
	}
	if c.Pipeline.ChunkSizeLines < 1 {
		return fmt.Errorf("tgate: pipeline.chunk_size_lines must be positive")
	}
	if c.Pipeline.MaxGateAttempts < 0 {
		return fmt.Errorf("tgate: pipeline.max_gate_attempts must not be negative")
	}
	for name, v := range map[string]int{
		"max_executor_turns": c.Pipeline.MaxExecutorTurns,
		"max_builder_turns":  c.Pipeline.MaxBuilderTurns,
		"max_reviewer_turns": c.Pipeline.MaxReviewerTurns,
		"max_fix_turns":      c.Pipeline.MaxFixTurns,
	} {
		if v < 0 {
			return fmt.Errorf("tgate: pipeline.%s must not be negative", name)
		}
	}
	if len(c.Gates.Compile) == 0 || len(c.Gates.Test) == 0 {
		return fmt.Errorf("tgate: gates.compile and gates.test must be configured (exit code is the truth)")
	}
	if err := c.validateCommandPolicy(); err != nil {
		return err
	}
	if err := c.validateCredentials(); err != nil {
		return err
	}
	if c.LLM.Endpoint == "" {
		return fmt.Errorf("tgate: llm.endpoint must be configured")
	}
	if u, err := url.Parse(c.LLM.Endpoint); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("tgate: llm.endpoint %q is not an absolute http(s) URL", c.LLM.Endpoint)
	}
	for role, ep := range c.ModelEndpoints {
		if u, err := url.Parse(ep); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("tgate: model_endpoints.%s %q is not an absolute http(s) URL", role, ep)
		}
	}
	switch c.LLM.StructuredOutput {
	case "auto", "require", "json_schema", "json_object", "guided_json", "line":
	default:
		return fmt.Errorf("tgate: llm.structured_output must be auto, require, json_schema, json_object, guided_json or line, got %q", c.LLM.StructuredOutput)
	}
	if c.Review.DetectionTempDefault < 0 || c.Review.DetectionTempDefault > 2 {
		return fmt.Errorf("tgate: review.detection_temp_default must be in [0, 2]")
	}
	for _, t := range c.Review.DetectionTempSchedule {
		if t < 0 || t > 2 {
			return fmt.Errorf("tgate: review.detection_temp_schedule values must be in [0, 2]")
		}
	}
	if c.Review.DetectionSeed < 0 {
		return fmt.Errorf("tgate: review.detection_seed must not be negative")
	}
	if c.Review.DetectionSamples < 1 || c.Review.DetectionSamples > 5 {
		return fmt.Errorf("tgate: review.detection_samples must be in [1, 5]")
	}
	if c.Review.ReviewPendingGrace < 0 {
		return fmt.Errorf("tgate: review.review_pending_grace must not be negative")
	}
	if c.Review.MaxFindings < 1 {
		return fmt.Errorf("tgate: review.max_findings must be positive")
	}
	if c.Gotchas.MaxPerPlan < 0 || c.Gotchas.MaxPerPlan > 20 {
		return fmt.Errorf("tgate: gotchas.max_per_plan must be in [1, 20]")
	}
	if c.Gotchas.CaptureTimeoutSeconds < 0 {
		return fmt.Errorf("tgate: gotchas.capture_timeout_seconds must not be negative")
	}
	for _, s := range c.Review.FailOn {
		switch s {
		case "blocker", "major", "minor":
		default:
			return fmt.Errorf("tgate: review.fail_on contains invalid severity %q", s)
		}
	}
	return nil
}

// ValidateForRun checks the role assignments a sprint needs. Config loading
// stays permissive so read-side commands (log, review-temp) work on a
// partially configured project; running does not.
// EndpointFor returns the transport root for a role. A role override wins,
// then the same key by exact model ID, then the global endpoint.
func (c *Config) EndpointFor(role string) string {
	if ep := c.modelOverride(c.ModelEndpoints, role); ep != "" {
		return ep
	}
	if c.LLM.Endpoint != "" {
		return c.LLM.Endpoint
	}
	return ""
}

// ResolveAPIKeyFor resolves the bearer token for a role. A role/model
// api_key_env override wins, then the global [llm] api_key_env/key.
func (c *Config) ResolveAPIKeyFor(role string) (string, error) {
	env := c.modelOverride(c.ModelAPIKeyEnv, role)
	if env != "" {
		v := os.Getenv(env)
		if v == "" {
			return "", fmt.Errorf("tgate: model_api_key_env %s is set but empty", env)
		}
		return v, nil
	}
	return c.ResolveAPIKey()
}

// roleAliases lists the config keys that name one seat. planner and plan are
// legacy spellings of architect (roles.Planner == roles.Architect); keeping
// them in one group is what lets a legacy [models] planner entry reach the
// architect seat instead of being silently dead.
func roleAliases(role string) []string {
	switch role {
	case "architect", "plan", "planner":
		return []string{"architect", "plan", "planner"}
	case "builder", "builder_a", "builder_b":
		return []string{"builder", "builder_a", "builder_b"}
	default:
		return []string{role}
	}
}

// aliasKeys returns the lookup order for a seat: the exact role key first,
// then the seat's other alias keys, then the resolved model ID.
func aliasKeys(role string) []string {
	keys := []string{role}
	for _, k := range roleAliases(role) {
		if k != role {
			keys = append(keys, k)
		}
	}
	return keys
}

func (c *Config) modelOverride(m map[string]string, role string) string {
	if len(m) == 0 {
		return ""
	}
	keys := aliasKeys(role)
	if model := c.ModelFor(role); model != "" {
		keys = append(keys, model)
	}
	for _, k := range keys {
		if v := strings.TrimSpace(m[k]); v != "" {
			return v
		}
	}
	return ""
}

// ResolveAPIKey reads the bearer token from the configured environment
// variable, falling back to the (discouraged) literal key.
func (c *Config) ResolveAPIKey() (string, error) {
	if c.LLM.APIKey != "" {
		return "", fmt.Errorf("tgate: llm.api_key literal is refused; set llm.api_key_env to the name of an environment variable holding the key")
	}
	if c.LLM.APIKeyEnv != "" {
		v := os.Getenv(c.LLM.APIKeyEnv)
		if v == "" {
			return "", fmt.Errorf("tgate: llm.api_key_env %s is set but empty", c.LLM.APIKeyEnv)
		}
		return v, nil
	}
	return c.LLM.APIKey, nil
}

// ApplyProfile overlays a named profile onto the base configuration.
func (c *Config) ApplyProfile(name string) error {
	if name == "" {
		name = c.DefaultProfile
	}
	if name == "" {
		return nil
	}
	p, ok := c.Profiles[name]
	if !ok {
		return fmt.Errorf("tgate: profile %q is not defined", name)
	}
	if p.Architect != "" {
		if c.Models == nil {
			c.Models = map[string]string{}
		}
		c.Models["architect"] = p.Architect
	}
	if p.Builder != "" {
		if c.Models == nil {
			c.Models = map[string]string{}
		}
		c.Models["builder"] = p.Builder
	}
	if p.Executor != "" {
		if c.Models == nil {
			c.Models = map[string]string{}
		}
		c.Models["executor"] = p.Executor
	}
	if p.Reviewer != "" {
		if c.Models == nil {
			c.Models = map[string]string{}
		}
		c.Models["reviewer"] = p.Reviewer
	}
	if c.ModelEndpoints == nil {
		c.ModelEndpoints = map[string]string{}
	}
	for k, v := range p.ModelEndpoints {
		c.ModelEndpoints[k] = v
	}
	if c.ModelAPIKeyEnv == nil {
		c.ModelAPIKeyEnv = map[string]string{}
	}
	for k, v := range p.ModelAPIKeyEnv {
		c.ModelAPIKeyEnv[k] = v
	}
	return nil
}

// ProfileNames returns the defined profile names.
func (c *Config) ProfileNames() []string {
	names := make([]string, 0, len(c.Profiles))
	for name := range c.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (c *Config) ValidateForRun() error {
	// Run-time enforcement of the no-shell / allowlist law and the
	// no-literal-key rule even for configs built programmatically
	// (defaults stay a Load-time concern).
	if err := c.validateCommandPolicy(); err != nil {
		return err
	}
	if err := c.validateCredentials(); err != nil {
		return err
	}
	if c.LLM.MaxTokens < 0 {
		return fmt.Errorf("tgate: llm.max_tokens must not be negative")
	}
	for _, role := range []string{"executor", "reviewer", "builder_b"} {
		if c.ModelFor(role) == "" {
			return fmt.Errorf("tgate: [models] %s is required to run a sprint", role)
		}
	}
	return nil
}

// ValidateForPlan checks the architect assignment and a readable spec.
func (c *Config) ValidateForPlan() error {
	if c.ModelFor("architect") == "" {
		return fmt.Errorf("tgate: [models] architect is required to plan a sprint")
	}
	return nil
}

// SpecPath is the project spec the planner reads. Default SPEC.md.
func (c *Config) SpecPath() string {
	if c.Project.Spec != "" {
		return c.Project.Spec
	}
	return "SPEC.md"
}

// GotchasDBPath resolves the global gotchas database. The default is
// ~/.tgate/gotchas.db per the file layout; a configured path wins.
func (c *Config) GotchasDBPath() (string, error) {
	if c.Gotchas.DB != "" {
		return c.Gotchas.DB, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".tgate", "gotchas.db"), nil
}

// HistoryDBPath resolves the global sprint-history database. The default is
// ~/.tgate/history.db per the product spec's file layout.
func (c *Config) HistoryDBPath() (string, error) {
	if c.History.DB != "" {
		return c.History.DB, nil
	}
	return DefaultHistoryDBPath()
}

// DefaultHistoryDBPath is the ~/.tgate/history.db default, usable by
// read-side commands when no config loads.
func DefaultHistoryDBPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".tgate", "history.db"), nil
}

// CaptureModel resolves the small summarizer model; the reviewer is the
// default because it is already assigned and thinking-capable.
func (c *Config) CaptureModel() string {
	if c.Gotchas.CaptureModel != "" {
		return c.Gotchas.CaptureModel
	}
	return c.ModelFor("reviewer")
}

// ModelFor resolves a role model across the seat's alias keys (architect,
// plan, planner are one seat). A minimal config that sets only [models]
// builder still runs the architect seat on it, as the last resort.
func (c *Config) ModelFor(role string) string {
	for _, k := range aliasKeys(role) {
		if m := c.Models[k]; m != "" {
			return m
		}
	}
	if role == "architect" || role == "plan" || role == "planner" {
		return c.Models["builder"]
	}
	return ""
}

// ProjectRoot is the absolute, symlink-resolved project root.
func (c *Config) ProjectRoot() (string, error) {
	abs, err := filepath.Abs(c.Project.Root)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// Reorder reports whether phase reordering is enabled. The default is ON;
// an explicit false in tgate.toml turns it off.
func (p Pipeline) Reorder() bool {
	if p.ReorderEnabled == nil {
		return true
	}
	return *p.ReorderEnabled
}

// Save writes a config back to disk. It is used by profile management; it
// does not preserve comments.
func Save(path string, c *Config) error {
	blob, err := toml.Marshal(c)
	if err != nil {
		return err
	}
	return os.WriteFile(path, blob, 0o644)
}
