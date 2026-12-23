package cmd

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tgate/internal/config"
)

func initGlobalPath(t *testing.T) string {
	t.Helper()
	p, err := config.GlobalPath()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func loadGlobalInit(t *testing.T) *config.Config {
	t.Helper()
	cfg, err := config.Load(initGlobalPath(t))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestRunInitNonInteractive(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())

	var out bytes.Buffer
	err := runInit(context.Background(), root, initOptions{
		Endpoint:    "http://127.0.0.1:1/v1",
		Architect:   "architect",
		Builder:     "build",
		Executor:    "exec",
		Reviewer:    "review",
		ReviewTemp:  0.8,
		Yes:         true,
		AllowedCmds: []string{"git"},
	}, strings.NewReader(""), &out)
	// A wholesale allowlist is rejected at init time (Decision 5 hygiene),
	// not just warned about and written into a config that then fails to load.
	if err == nil || !strings.Contains(err.Error(), "wholesale") {
		t.Fatalf("expected wholesale allowlist error, got err=%v out:\n%s", err, out.String())
	}
}

func TestRunInitNonInteractiveOK(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())

	var out bytes.Buffer
	err := runInit(context.Background(), root, initOptions{
		Endpoint:    "http://127.0.0.1:1/v1",
		Architect:   "architect",
		Builder:     "build",
		Executor:    "exec",
		Reviewer:    "review",
		ReviewTemp:  0.8,
		Yes:         true,
		AllowedCmds: []string{"git:diff,status,log"},
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatal(err)
	}
	cfg := loadGlobalInit(t)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Project.Root = root
	stack, err := cfg.TechStack()
	if err != nil || stack != "Go" {
		t.Fatalf("project stack = %q, %v", stack, err)
	}
	if cfg.Models["executor"] != "exec" {
		t.Fatalf("config: %+v", cfg)
	}
	if cfg.Models["architect"] != "architect" {
		t.Fatalf("architect model not assigned: %+v", cfg.Models)
	}
	if len(cfg.Gates.Compile) != 3 || len(cfg.Gates.Test) != 3 {
		t.Fatalf("default Go gates not written: %+v", cfg.Gates)
	}
	dbPath, derr := cfg.GotchasDBPath()
	if derr != nil {
		t.Fatal(derr)
	}
	if _, serr := os.Stat(dbPath); serr != nil {
		t.Fatalf("gotchas db not seeded: %v", serr)
	}
}

func TestRunInitRefusesOverwriteWithoutFull(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	cfgPath := initGlobalPath(t)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("[project]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := runInit(context.Background(), root, initOptions{Yes: true, Endpoint: "http://new"}, strings.NewReader(""), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "--force --full") {
		t.Fatalf("got %v", err)
	}
}

func TestProjectSetupPreservesModels(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n"), 0o644)
	t.Setenv("HOME", t.TempDir())
	base := initOptions{
		Endpoint: "http://local:1/v1", Architect: "architect", Builder: "builder",
		Executor: "executor", Reviewer: "reviewer", ReviewTemp: 0.8, Yes: true,
	}
	if err := runInit(context.Background(), root, base, strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	update := initOptions{
		TechStack: "Rust", Compile: []string{"cargo", "build"}, Test: []string{"cargo", "test"}, Yes: true,
	}
	if err := runInit(context.Background(), root, update, strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadForProject(root)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Models["executor"] != "executor" || cfg.Models["architect"] != "architect" {
		t.Fatalf("models were lost: %+v", cfg.Models)
	}
	if got := cfg.Gates.Compile; len(got) != 2 || got[0] != "cargo" {
		t.Fatalf("compile gate = %v", got)
	}
	cfg.Project.Root = root
	if stack, _ := cfg.TechStack(); stack != "Rust" {
		t.Fatalf("stack = %q", stack)
	}
}

func TestRunInitRequiresEndpoint(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	err := runInit(context.Background(), root, initOptions{Yes: true}, strings.NewReader(""), &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "endpoint") {
		t.Fatalf("got %v", err)
	}
}

func TestRunInitPerModelEndpoint(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	var out bytes.Buffer
	err := runInit(context.Background(), root, initOptions{
		Endpoint:       "http://local:1/v1",
		Architect:      "architect",
		Builder:        "builder",
		Executor:       "executor",
		Reviewer:       "reviewer",
		ReviewTemp:     0.8,
		Yes:            true,
		ModelEndpoints: map[string]string{"architect": "https://api.deepseek.com/v1"},
		ModelAPIKeyEnv: map[string]string{"architect": "DEEPSEEK_API_KEY"},
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatal(err)
	}
	cfg := loadGlobalInit(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.EndpointFor("architect"); got != "https://api.deepseek.com/v1" {
		t.Fatalf("planner endpoint = %q", got)
	}
	if got := cfg.EndpointFor("executor"); got != "http://local:1/v1" {
		t.Fatalf("executor endpoint = %q", got)
	}
	if cfg.ModelAPIKeyEnv["architect"] != "DEEPSEEK_API_KEY" {
		t.Fatalf("key env map = %+v", cfg.ModelAPIKeyEnv)
	}
}

func TestFetchModelsSendsBearer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test" {
			t.Errorf("auth = %q", got)
		}
		fmt.Fprint(w, `{"data":[{"id":"deepseek-v4.1-flash"}]}`)
	}))
	defer srv.Close()
	models := fetchModels(context.Background(), srv.URL, "sk-test")
	if len(models) != 1 || models[0] != "deepseek-v4.1-flash" {
		t.Fatalf("models = %v", models)
	}
}

func TestRunInitRejectsBadProviderOverride(t *testing.T) {
	base := initOptions{
		Endpoint: "http://local:1/v1", Architect: "a", Builder: "b",
		Executor: "e", Reviewer: "r", ReviewTemp: 0.8, Yes: true,
	}
	for name, tc := range map[string]initOptions{
		"bad endpoint": func() initOptions {
			o := base
			o.ModelEndpoints = map[string]string{"architect": "not a url"}
			return o
		}(),
		"bad role":  func() initOptions { o := base; o.ModelEndpoints = map[string]string{"nope": "http://x/v1"}; return o }(),
		"empty key": func() initOptions { o := base; o.ModelAPIKeyEnv = map[string]string{"architect": ""}; return o }(),
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			_ = os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n"), 0o644)
			t.Setenv("HOME", t.TempDir())
			err := runInit(context.Background(), root, tc, strings.NewReader(""), &bytes.Buffer{})
			if err == nil {
				t.Fatal("expected error")
			}
			if _, statErr := os.Stat(initGlobalPath(t)); statErr == nil {
				t.Fatal("invalid config was written")
			}
		})
	}
}

func TestParseRoleMapRejectsMalformed(t *testing.T) {
	if _, err := parseRoleMap([]string{"bogus"}, true); err == nil {
		t.Fatal("missing = should fail")
	}
	if _, err := parseRoleMap([]string{"architect=ftp://x"}, true); err == nil {
		t.Fatal("non-http scheme should fail")
	}
	if _, err := parseRoleMap([]string{"bogus=http://x"}, true); err == nil {
		t.Fatal("unknown role should fail")
	}
}

func TestRunInitPrefersProjectTechStackFile(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n"), 0o644)
	if err := config.WriteProjectTechStack(root, "Rust"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	var out bytes.Buffer
	err := runInit(context.Background(), root, initOptions{
		Endpoint: "http://local:1/v1", Architect: "a", Builder: "b",
		Executor: "e", Reviewer: "r", ReviewTemp: 0.8, Yes: true,
		TechStack: "Go", // must lose to the project file
	}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatal(err)
	}
	cfg := loadGlobalInit(t)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Project.Root = root
	if stack, err := cfg.TechStack(); err != nil || stack != "Rust" {
		t.Fatalf("stack = %q, err=%v", stack, err)
	}
}

func TestInitPromptsForProjectOnlyWhenConfigured(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "go.mod"), []byte("module demo\n"), 0o644)
	t.Setenv("HOME", t.TempDir())
	base := initOptions{
		Endpoint: "http://local:1/v1", Architect: "a", Builder: "b",
		Executor: "e", Reviewer: "r", ReviewTemp: 0.8, Yes: true,
	}
	if err := runInit(context.Background(), root, base, strings.NewReader(""), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	// y = project-only, then accept default stack, compile, and test gates.
	if err := runInit(context.Background(), root, initOptions{}, strings.NewReader("y\n\n\n"), &out); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if !strings.Contains(s, "Configuring project ONLY") || !strings.Contains(s, "project setup") {
		t.Fatalf("prompt missing:\n%s", s)
	}
	if strings.Contains(s, "1/6 Endpoint") {
		t.Fatalf("full wizard ran after y:\n%s", s)
	}
	cfg := loadGlobalInit(t)
	if cfg.Models["executor"] != "e" {
		t.Fatalf("models changed: %+v", cfg.Models)
	}
}
