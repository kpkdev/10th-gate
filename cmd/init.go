package cmd

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"tgate/internal/config"
	"tgate/internal/gotchas"
)

type initOptions struct {
	Endpoint       string
	Architect      string
	Builder        string
	Executor       string
	Reviewer       string
	TechStack      string
	Spec           string
	Compile        []string
	Test           []string
	ReviewTemp     float64
	ModelEndpoints map[string]string
	ModelAPIKeyEnv map[string]string
	Force          bool
	Full           bool
	ProjectOnly    bool
	Yes            bool
	AllowedCmds    []string
}

// newInitCmd wires the setup wizard. On an existing project it defaults to
// the cheap path: tech stack + gates only. --force --full reconfigures the
// endpoint/models/review path.
func newInitCmd() *cobra.Command {
	opts := initOptions{}
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Setup: full wizard, or update only the tech stack and gates",
		RunE: func(cmd *cobra.Command, args []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			opts.Endpoint, _ = cmd.Flags().GetString("endpoint")
			opts.Architect, _ = cmd.Flags().GetString("architect")
			if opts.Architect == "" {
				opts.Architect, _ = cmd.Flags().GetString("planner")
			}
			if opts.Architect == "" {
				opts.Architect, _ = cmd.Flags().GetString("plan-model")
			}
			opts.Builder, _ = cmd.Flags().GetString("builder")
			opts.Executor, _ = cmd.Flags().GetString("executor")
			opts.Reviewer, _ = cmd.Flags().GetString("reviewer")
			opts.TechStack, _ = cmd.Flags().GetString("tech-stack")
			opts.Spec, _ = cmd.Flags().GetString("spec")
			opts.ReviewTemp, _ = cmd.Flags().GetFloat64("review-temp")
			opts.Compile, _ = cmd.Flags().GetStringSlice("compile")
			opts.Test, _ = cmd.Flags().GetStringSlice("test")
			opts.AllowedCmds, _ = cmd.Flags().GetStringArray("allow")
			endpointFlags, _ := cmd.Flags().GetStringArray("model-endpoint")
			keyFlags, _ := cmd.Flags().GetStringArray("model-key-env")
			opts.ModelEndpoints, err = parseRoleMap(endpointFlags, true)
			if err != nil {
				return err
			}
			opts.ModelAPIKeyEnv, err = parseRoleMap(keyFlags, false)
			if err != nil {
				return err
			}
			opts.Force, _ = cmd.Flags().GetBool("force")
			opts.Full, _ = cmd.Flags().GetBool("full")
			opts.ProjectOnly, _ = cmd.Flags().GetBool("project-only")
			opts.Yes, _ = cmd.Flags().GetBool("yes")
			return runInit(cmd.Context(), cwd, opts, os.Stdin, cmd.OutOrStdout())
		},
	}
	cmd.Flags().String("endpoint", "", "OpenAI-compatible endpoint (required)")
	cmd.Flags().String("architect", "", "architect model: plan mode + sprint decomposition")
	cmd.Flags().String("planner", "", "deprecated alias for --architect")
	cmd.Flags().String("plan-model", "", "deprecated alias for --architect")
	_ = cmd.Flags().MarkDeprecated("planner", "use --architect")
	_ = cmd.Flags().MarkDeprecated("plan-model", "use --architect")
	cmd.Flags().String("builder", "", "builder model")
	cmd.Flags().String("executor", "", "executor model")
	cmd.Flags().String("reviewer", "", "reviewer model")
	cmd.Flags().String("tech-stack", "", "tech stack label (detected when empty)")
	cmd.Flags().String("spec", "SPEC.md", "spec file the architect reads")
	cmd.Flags().StringSlice("compile", nil, "compile gate argv, comma separated")
	cmd.Flags().StringSlice("test", nil, "test gate argv, comma separated")
	cmd.Flags().StringArray("allow", nil, "allowlist entries: program or program:arg1,arg2 (repeat the flag)")
	cmd.Flags().StringArray("model-endpoint", nil, "per-role endpoint: role=URL (repeatable)")
	cmd.Flags().StringArray("model-key-env", nil, "per-role API key env var: role=ENV (repeatable)")
	cmd.Flags().Float64("review-temp", 0.8, "default detection temperature")
	cmd.Flags().Bool("force", false, "overwrite an existing tgate.toml (full reconfigure)")
	cmd.Flags().Bool("full", false, "full reconfigure: endpoint, models, providers, review, gates")
	cmd.Flags().Bool("project-only", false, "update only tech stack and gates (default when tgate.toml exists)")
	cmd.Flags().Bool("yes", false, "non-interactive: use flags, detection, and discovered models")
	return cmd
}

func runInit(ctx context.Context, cwd string, opts initOptions, in io.Reader, out io.Writer) error {
	root := detectRoot(cwd)
	configPath, err := config.GlobalPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		return err
	}
	_, configErr := os.Stat(configPath)
	reader := bufio.NewReader(in)
	ui := newWizardUI(out)
	ui.Banner()
	if opts.ProjectOnly {
		if configErr != nil {
			return fmt.Errorf("init: --project-only needs an existing %s", configPath)
		}
		return runProjectSetup(root, opts, reader, ui)
	}
	if configErr == nil && !opts.Force {
		if opts.Full || opts.Endpoint != "" || opts.Executor != "" || opts.Reviewer != "" ||
			opts.Builder != "" || opts.Architect != "" {
			return fmt.Errorf("init: %s exists; use --force --full to reconfigure endpoint/models", configPath)
		}
		if opts.Yes {
			return runProjectSetup(root, opts, reader, ui)
		}
		ui.Info("Full configuration already exists. Configuring project ONLY.")
		ans := ui.Ask(reader, "Press y to continue, n to enter full config", "y")
		if strings.ToLower(strings.TrimSpace(ans)) != "n" {
			return runProjectSetup(root, opts, reader, ui)
		}
		opts.Force = true
	}
	if opts.ModelEndpoints == nil {
		opts.ModelEndpoints = map[string]string{}
	}
	if opts.ModelAPIKeyEnv == nil {
		opts.ModelAPIKeyEnv = map[string]string{}
	}
	opts.ModelEndpoints = normalizeRoleMap(opts.ModelEndpoints)
	opts.ModelAPIKeyEnv = normalizeRoleMap(opts.ModelAPIKeyEnv)
	if err := validateProviderMaps(opts.ModelEndpoints, opts.ModelAPIKeyEnv); err != nil {
		return err
	}

	ui.Step(1, 6, "Default endpoint", "Used for model discovery and inherited by every role without an override. This can be your local inference server.")
	if opts.Endpoint == "" {
		if opts.Yes {
			return fmt.Errorf("init: --endpoint is required with --yes")
		}
		opts.Endpoint = ui.Ask(reader, "Default endpoint", "http://127.0.0.1:8080")
	} else {
		ui.Info("default endpoint %s (roles inherit this unless overridden)", opts.Endpoint)
	}
	opts.Endpoint = strings.TrimRight(strings.TrimSpace(opts.Endpoint), "/")
	if opts.Endpoint == "" {
		return fmt.Errorf("init: endpoint is required")
	}

	var discovered []string
	if opts.Executor == "" || opts.Reviewer == "" || opts.Builder == "" || opts.Architect == "" {
		discovered = fetchModels(ctx, opts.Endpoint, "")
	}
	existingStack, err := config.ReadProjectTechStack(root)
	if err != nil {
		return fmt.Errorf("init: read %s: %w", config.ProjectFileName, err)
	}
	if existingStack != "" {
		opts.TechStack = existingStack
	}
	if opts.TechStack == "" {
		opts.TechStack = detectTechStack(root)
	}
	ui.Step(2, 6, "Project", "Read from "+config.ProjectFileName+"; detected only when the file is absent.")
	if !opts.Yes && opts.TechStack == "" {
		opts.TechStack = ui.Ask(reader, "Tech stack", "Go")
	} else {
		ui.Info("tech stack %s", opts.TechStack)
	}
	if opts.TechStack == "" {
		return fmt.Errorf("init: cannot detect the tech stack; pass --tech-stack")
	}
	ui.Found(discovered)
	if opts.Executor == "" {
		opts.Executor = chooseModel(discovered, "coder", "exec", "qwen")
	}
	if opts.Reviewer == "" {
		opts.Reviewer = chooseModel(discovered, "review", "qwen38", "instruct")
	}
	if opts.Builder == "" {
		opts.Builder = opts.Reviewer
	}
	if opts.Architect == "" {
		opts.Architect = chooseModel(discovered, "architect", "think", "orchestrator", "qwen38")
	}
	if opts.Architect == "" {
		opts.Architect = opts.Builder
	}
	if opts.Executor == "" || opts.Reviewer == "" || opts.Builder == "" || opts.Architect == "" {
		if opts.Yes {
			return fmt.Errorf("init: could not discover model IDs from %s; pass --architect --executor --reviewer --builder", opts.Endpoint)
		}
		ui.Step(3, 6, "Models", "Four roles. These defaults come from the default endpoint.")
		opts.Architect = ui.ChooseModel(reader, "Architect model (plan mode + sprint plan)", discovered, opts.Architect)
		opts.Builder = ui.ChooseModel(reader, "Builder model", discovered, opts.Builder)
		opts.Executor = ui.ChooseModel(reader, "Executor model", discovered, opts.Executor)
		opts.Reviewer = ui.ChooseModel(reader, "Reviewer model", discovered, opts.Reviewer)
	}
	for name, model := range map[string]string{
		"architect": opts.Architect, "builder": opts.Builder, "executor": opts.Executor, "reviewer": opts.Reviewer,
	} {
		if strings.TrimSpace(model) == "" {
			return fmt.Errorf("init: %s model is required", name)
		}
	}
	if opts.Yes {
		ui.Step(3, 6, "Models", "Resolved from flags or the default endpoint's model list.")
	}
	ui.Assignments(opts.Architect, opts.Builder, opts.Executor, opts.Reviewer)

	ui.Step(4, 6, "Providers", "Override the default endpoint for a role (for example, architect on DeepSeek). Leave blank to inherit.")
	if opts.Yes {
		for role, ep := range opts.ModelEndpoints {
			ui.Info("%s endpoint %s", role, ep)
		}
	} else {
		raw := ui.Ask(reader, "Roles with a separate endpoint (comma list)", "")
		for _, role := range splitCSV(raw) {
			role = normalizeProviderRole(role)
			if !validProviderRole(role) {
				ui.Warn("unknown role %q; use architect, builder, executor, reviewer", role)
				continue
			}
			ep := strings.TrimSpace(ui.Ask(reader, "Endpoint for "+role, ""))
			if ep == "" {
				continue
			}
			if err := validEndpoint(ep); err != nil {
				ui.Warn("%v; skipping %s", err, role)
				continue
			}
			keyEnv := strings.TrimSpace(ui.Ask(reader, "API key env for "+role+" (blank = none)", ""))
			key := ""
			if keyEnv != "" {
				key = os.Getenv(keyEnv)
				if key == "" {
					ui.Warn("%s is empty; model discovery may fail (the key is read at run time)", keyEnv)
				}
			}
			found := fetchModels(ctx, ep, key)
			ui.Found(found)
			if len(found) == 0 {
				ui.Warn("could not list models from %s; type the exact model ID", ep)
			}
			current := roleModel(opts, role)
			model := ui.ChooseModel(reader, role+" model", found, current)
			if strings.TrimSpace(model) == "" {
				ui.Warn("no model chosen for %s; keeping %s", role, current)
				continue
			}
			setRoleModel(&opts, role, model)
			opts.ModelEndpoints[role] = ep
			if keyEnv != "" {
				opts.ModelAPIKeyEnv[role] = keyEnv
			}
		}
	}

	if opts.Spec == "" {
		opts.Spec = "SPEC.md"
	}
	ui.Step(5, 6, "Gates", "Commands run with no shell, in the project root.")
	if len(opts.Compile) == 0 || len(opts.Test) == 0 {
		defCompile, defTest := defaultGates(opts.TechStack)
		if opts.Yes {
			if len(opts.Compile) == 0 {
				opts.Compile = defCompile
			}
			if len(opts.Test) == 0 {
				opts.Test = defTest
			}
		} else {
			if len(opts.Compile) == 0 {
				opts.Compile = splitArgv(ui.Ask(reader, "Compile gate", strings.Join(defCompile, " ")))
			}
			if len(opts.Test) == 0 {
				opts.Test = splitArgv(ui.Ask(reader, "Test gate", strings.Join(defTest, " ")))
			}
		}
	}
	if len(opts.Compile) == 0 || len(opts.Test) == 0 {
		return fmt.Errorf("init: compile and test gates are required")
	}
	if opts.Yes {
		ui.Info("compile %s", strings.Join(opts.Compile, " "))
		ui.Info("test    %s", strings.Join(opts.Test, " "))
	}
	if err := config.WriteProjectMeta(root, config.ProjectMeta{
		TechStack: opts.TechStack,
		Spec:      opts.Spec,
		Gates:     config.Gates{Compile: opts.Compile, Test: opts.Test},
	}); err != nil {
		return fmt.Errorf("init: write %s: %w", config.ProjectFileName, err)
	}
	ui.Step(6, 6, "Review", "The dial is net width, not rigor: higher = broader detection.")
	if !opts.Yes {
		raw := ui.Ask(reader, "Detection temperature", fmt.Sprintf("%.2f", opts.ReviewTemp))
		if v, err := strconv.ParseFloat(raw, 64); err == nil {
			opts.ReviewTemp = v
		}
	} else {
		ui.Info("detection temp %.2f", opts.ReviewTemp)
	}
	if opts.ReviewTemp < 0 || opts.ReviewTemp > 2 {
		return fmt.Errorf("init: review temperature must be in [0, 2]")
	}
	if len(opts.AllowedCmds) == 0 {
		opts.AllowedCmds = []string{"git:diff,status,log"}
	}

	var warnings []string
	for _, entry := range opts.AllowedCmds {
		if !strings.Contains(entry, ":") {
			warnings = append(warnings, fmt.Sprintf(
				"allowlist %q is wholesale: never allowlist a program without prefixing read-only subcommands (git checkout and hooks write)", entry))
		}
	}
	for _, warning := range warnings {
		ui.Warn("%s", warning)
	}

	body := renderConfig(opts)
	if err := os.WriteFile(configPath, []byte(body), 0o644); err != nil {
		return err
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("init: wrote %s but it does not load: %w", configPath, err)
	}
	if cfg.Gotchas.Enabled {
		dbPath, err := cfg.GotchasDBPath()
		if err != nil {
			return err
		}
		db, err := gotchas.Open(dbPath)
		if err != nil {
			return fmt.Errorf("init: gotchas db: %w", err)
		}
		if err := db.Close(); err != nil {
			return err
		}
		ui.Info("gotchas db %s", dbPath)
	}

	ui.Summary(root, opts.TechStack, opts.Endpoint, opts.Spec,
		[]string{strings.Join(opts.Compile, " "), strings.Join(opts.Test, " ")},
		opts.Architect, opts.Builder, opts.Executor, opts.Reviewer, opts.ReviewTemp)
	for role, ep := range opts.ModelEndpoints {
		ui.Info("%s endpoint %s", role, ep)
	}
	ui.Info("wrote %s", configPath)
	ui.Next(opts.Spec)
	return nil
}

func detectRoot(cwd string) string {
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	cmd.Dir = cwd
	out, err := cmd.Output()
	if err == nil {
		if root := strings.TrimSpace(string(out)); root != "" {
			return root
		}
	}
	return cwd
}

func detectTechStack(root string) string {
	checks := []struct {
		file  string
		stack string
	}{
		{"go.mod", "Go"},
		{"build.gradle.kts", "Android/Kotlin"},
		{"build.gradle", "Android/Kotlin"},
		{"Cargo.toml", "Rust"},
		{"package.json", "Node/TypeScript"},
		{"pyproject.toml", "Python"},
		{"requirements.txt", "Python"},
	}
	for _, c := range checks {
		if _, err := os.Stat(filepath.Join(root, c.file)); err == nil {
			return c.stack
		}
	}
	return ""
}

func defaultGates(stack string) (compile, test []string) {
	switch stack {
	case "Go":
		return []string{"go", "build", "./..."}, []string{"go", "test", "./..."}
	case "Android/Kotlin":
		return []string{"./gradlew", ":app:assembleDebug"}, []string{"./gradlew", ":app:testDebugUnitTest"}
	case "Rust":
		return []string{"cargo", "build"}, []string{"cargo", "test"}
	case "Node/TypeScript":
		return []string{"npm", "run", "build"}, []string{"npm", "test"}
	case "Python":
		return []string{"python", "-m", "compileall", "."}, []string{"pytest"}
	default:
		return nil, nil
	}
}

func fetchModels(ctx context.Context, endpoint, apiKey string) []string {
	url := strings.TrimRight(endpoint, "/")
	if !strings.HasSuffix(url, "/v1") {
		url += "/v1"
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/models", nil)
	if err != nil {
		return nil
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&parsed); err != nil {
		return nil
	}
	out := make([]string, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		if m.ID != "" {
			out = append(out, m.ID)
		}
	}
	return out
}

func chooseModel(models []string, needles ...string) string {
	for _, needle := range needles {
		for _, m := range models {
			if strings.Contains(strings.ToLower(m), needle) {
				return m
			}
		}
	}
	if len(models) > 0 {
		return models[0]
	}
	return ""
}

func mustAsk(reader *bufio.Reader, out io.Writer, label, def string) string {
	if def != "" {
		fmt.Fprintf(out, "%s [%s]: ", label, def)
	} else {
		fmt.Fprintf(out, "%s: ", label)
	}
	line, _ := reader.ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" {
		return def
	}
	return line
}

func splitArgv(s string) []string {
	fields := strings.Fields(s)
	return fields
}

func renderConfig(o initOptions) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[project]\nroot = \".\"\nspec = %s\n\n", tomlQuote(o.Spec))
	fmt.Fprintf(&b, "[models]\narchitect = %s\nbuilder = %s\nexecutor = %s\nreviewer = %s\n\n",
		tomlQuote(o.Architect), tomlQuote(o.Builder), tomlQuote(o.Executor), tomlQuote(o.Reviewer))
	if len(o.ModelEndpoints) > 0 {
		b.WriteString("[model_endpoints]\n")
		for _, role := range sortedKeys(o.ModelEndpoints) {
			fmt.Fprintf(&b, "%s = %s\n", role, tomlQuote(o.ModelEndpoints[role]))
		}
		b.WriteString("\n")
	}
	if len(o.ModelAPIKeyEnv) > 0 {
		b.WriteString("[model_api_key_env]\n")
		for _, role := range sortedKeys(o.ModelAPIKeyEnv) {
			fmt.Fprintf(&b, "%s = %s\n", role, tomlQuote(o.ModelAPIKeyEnv[role]))
		}
		b.WriteString("\n")
	}
	b.WriteString("[roles]\narchitect_thinking = true\nbuilder_thinking = true\nexecutor_thinking = false\nreviewer_thinking = true\n\n")
	fmt.Fprintf(&b, "[review]\ndetection_temp_default = %.2f\ndetection_temp_schedule = [%.2f, %.2f, %.2f]\ndetection_seed = 0\ndetection_samples = 1\nreview_pending_grace = 0\nfail_on = [\"blocker\", \"major\"]\nmax_findings = 20\n\n",
		o.ReviewTemp, o.ReviewTemp, o.ReviewTemp*0.75, o.ReviewTemp*0.5)
	b.WriteString("[pipeline]\nmode = \"precise\"\nreorder_enabled = true\nchunk_size_lines = 300\nmax_gate_attempts = 2\n\n")
	fmt.Fprintf(&b, "[gates]\ncompile = %s\ntest = %s\n\n", tomlArray(o.Compile), tomlArray(o.Test))
	for _, entry := range o.AllowedCmds {
		program, prefixes, _ := strings.Cut(entry, ":")
		fmt.Fprintf(&b, "[[tools.allowed_commands]]\nprogram = %s\n", tomlQuote(program))
		if prefixes != "" {
			fmt.Fprintf(&b, "args_prefix = %s\n", tomlArray(strings.Split(prefixes, ",")))
		}
		b.WriteString("\n")
	}
	b.WriteString("[gotchas]\nenabled = true\ndb = \"\"\ncapture_model = \"\"\nmax_per_plan = 20\ncapture_timeout_seconds = 120\n\n")
	fmt.Fprintf(&b, "[llm]\nendpoint = %s\nstructured_output = \"auto\"\napi_key_env = \"\"\nmax_tokens = 0\n\n", tomlQuote(o.Endpoint))
	b.WriteString("[output]\ndir = \"./tgate-output\"\nclear_on_start = false\ndiagnostic = false\n")
	return b.String()
}

func tomlQuote(s string) string { return strconv.Quote(s) }

func tomlArray(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, v := range values {
		quoted = append(quoted, strconv.Quote(v))
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func parseRoleMap(values []string, endpoint bool) (map[string]string, error) {
	out := map[string]string{}
	for _, v := range values {
		role, val, ok := strings.Cut(v, "=")
		if !ok {
			return nil, fmt.Errorf("init: expected role=value, got %q", v)
		}
		role, val = strings.TrimSpace(role), strings.TrimSpace(val)
		if role == "" || val == "" {
			return nil, fmt.Errorf("init: expected role=value, got %q", v)
		}
		if !validProviderRole(role) {
			return nil, fmt.Errorf("init: unknown role %q (use architect, builder, executor, reviewer)", role)
		}
		if endpoint {
			if err := validEndpoint(val); err != nil {
				return nil, err
			}
		}
		out[normalizeProviderRole(role)] = val
	}
	return out, nil
}

func validateProviderMaps(endpoints, keys map[string]string) error {
	for role, ep := range endpoints {
		if !validProviderRole(role) {
			return fmt.Errorf("init: unknown provider role %q", role)
		}
		if err := validEndpoint(ep); err != nil {
			return err
		}
	}
	for role, env := range keys {
		if !validProviderRole(role) {
			return fmt.Errorf("init: unknown API key role %q", role)
		}
		if strings.TrimSpace(env) == "" {
			return fmt.Errorf("init: API key env for %s is empty", role)
		}
	}
	return nil
}

func validEndpoint(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("init: %q is not an absolute http(s) URL", raw)
	}
	return nil
}

func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func validProviderRole(role string) bool {
	switch role {
	case "architect", "builder", "builder_a", "builder_b", "executor", "reviewer",
		"planner", "plan":
		return true
	}
	return false
}

func roleModel(o initOptions, role string) string {
	switch role {
	case "architect", "plan":
		return o.Architect
	case "planner", "builder", "builder_a", "builder_b":
		return o.Builder
	case "executor":
		return o.Executor
	case "reviewer":
		return o.Reviewer
	}
	return ""
}

func setRoleModel(o *initOptions, role, model string) {
	switch role {
	case "architect", "plan":
		o.Architect = model
	case "planner", "builder", "builder_a", "builder_b":
		o.Builder = model
	case "executor":
		o.Executor = model
	case "reviewer":
		o.Reviewer = model
	}
}

func normalizeProviderRole(role string) string {
	switch role {
	case "planner":
		return "builder"
	case "plan":
		return "architect"
	case "builder_a", "builder_b":
		return "builder"
	default:
		return role
	}
}

func normalizeRoleMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return m
	}
	out := make(map[string]string, len(m))
	for role, v := range m {
		out[normalizeProviderRole(role)] = v
	}
	return out
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
