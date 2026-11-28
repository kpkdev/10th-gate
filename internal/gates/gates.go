// Package gates runs the deterministic arbiter: configured subprocesses
// from tgate.toml, exit code as the truth, output patterns as labels only
// (BUILD SUCCESSFUL and friends rot; exit codes do not).
package gates

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"
)

type Result struct {
	Name       string
	ExitCode   int
	Passed     bool
	OutputTail string
	Duration   time.Duration
}

// Run executes a configured gate command. No shell: the argv comes straight
// from tgate.toml into exec.CommandContext, cwd locked to the project root.
func Run(ctx context.Context, name, dir string, argv []string, timeout time.Duration) (*Result, error) {
	if len(argv) == 0 {
		return nil, fmt.Errorf("gates: %s: no command configured", name)
	}
	if timeout == 0 {
		timeout = 30 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = sanitizedEnv()
	out, err := cmd.CombinedOutput()
	elapsed := time.Since(start)
	tail := string(out)
	if len(tail) > 8192 {
		tail = "...\n" + tail[len(tail)-8192:]
	}
	r := &Result{Name: name, OutputTail: tail, Duration: elapsed}
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			r.ExitCode = exitErr.ExitCode()
		} else if runCtx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("gates: %s: timed out after %s", name, timeout)
		} else {
			return nil, fmt.Errorf("gates: %s: %w", name, err)
		}
	}
	r.Passed = r.ExitCode == 0
	return r, nil
}

// sanitizedEnv keeps the inherited environment minimal but lets build
// toolchains find their caches in constrained sessions.
func sanitizedEnv() []string {
	keep := []string{"PATH", "HOME", "TMPDIR", "JAVA_HOME", "GRADLE_USER_HOME", "ANDROID_HOME", "ANDROID_SDK_ROOT", "GOCACHE", "GOMODCACHE", "GOPATH", "GOFLAGS", "GOTMPDIR", "GOSUMDB", "GOPROXY", "LANG", "LC_ALL"}
	env := make([]string, 0, len(keep))
	for _, key := range keep {
		if v, ok := os.LookupEnv(key); ok && v != "" {
			env = append(env, key+"="+v)
		}
	}
	return env
}
