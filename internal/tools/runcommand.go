package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"time"
)

// RunCommandTool is the shell-free execution path (Decision 5): there is no
// bash tool and no shell anywhere in the process tree. Allowlist first,
// then exec.Command. No heredocs, no pipes, no redirection, because
// nothing parses them. Threat model: models can run the project's build
// tools, nothing else.
type RunCommandTool struct {
	Sandbox   Sandbox
	Allowlist []AllowRule
	Timeout   time.Duration
}

// AllowRule is one allowlist entry. Program must match exactly. When
// ExactArgs is non-nil the argument list must match it exactly (used for
// configured gates); otherwise ArgsPrefix governs the first argument.
// Prefix-match read-only subcommands; never allowlist a program wholesale
// (git checkout, hooks, core.editor all write files).
type AllowRule struct {
	Program    string
	ArgsPrefix []string
	ExactArgs  []string
}

func (r AllowRule) Matches(program string, args []string) bool {
	if program != r.Program {
		return false
	}
	if r.ExactArgs == nil && len(r.ArgsPrefix) == 0 {
		// A rule with no argument constraint would match every argv
		// (wholesale allowlist). Config validation rejects such rules;
		// the matcher refuses them too, so the law holds even for a
		// hand-built registry.
		return false
	}
	if r.ExactArgs != nil {
		if len(args) != len(r.ExactArgs) {
			return false
		}
		for i := range args {
			if args[i] != r.ExactArgs[i] {
				return false
			}
		}
		return true
	}
	if len(r.ArgsPrefix) == 0 {
		return true
	}
	if len(args) == 0 {
		return false
	}
	for _, p := range r.ArgsPrefix {
		if args[0] == p {
			return true
		}
	}
	return false
}

func (t RunCommandTool) Name() string { return "run_command" }
func (t RunCommandTool) Description() string {
	return "Run an allowlisted project command. No shell: {program, args} only."
}

func (t RunCommandTool) Parameters() json.RawMessage {
	return ObjectSchema(map[string]any{
		"program": stringProp("Executable name, matched exactly against the allowlist."),
		"args": map[string]any{
			"type":        "array",
			"items":       map[string]any{"type": "string"},
			"description": "Argument vector. No shell syntax is interpreted.",
		},
	}, "program")
}

func (t RunCommandTool) Invoke(ctx context.Context, args Args) Result {
	program, _ := args["program"].(string)
	rest, _ := args["args"].([]any)
	if program == "" {
		return Result{Err: "run_command: program required"}
	}
	argv := make([]string, 0, len(rest))
	for _, a := range rest {
		s, ok := a.(string)
		if !ok {
			return Result{Err: "run_command: all arguments must be strings"}
		}
		argv = append(argv, s)
	}
	allowed := false
	for _, rule := range t.Allowlist {
		if rule.Matches(program, argv) {
			allowed = true
			break
		}
	}
	if !allowed {
		return Result{Err: fmt.Sprintf(
			"run_command: %q (args %v) is not in the allowlist. Pass {program, args} as separate fields for an already-allowed command; a human must add anything else to tgate.toml [tools.allowed_commands]. Do not edit tgate.toml yourself: it is harness configuration and is not writable by a role",
			program, argv)}
	}
	timeout := t.Timeout
	if timeout == 0 {
		timeout = 10 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, program, argv...)
	cmd.Dir = t.Sandbox.ProjectRoot
	// Sanitized environment: session vars only, plus the Go/build variables
	// that keep toolchain caches writable in constrained sessions.
	cmd.Env = sanitizedEnv()
	buf := &cappedBuffer{}
	cmd.Stdout = buf
	cmd.Stderr = buf
	err := cmd.Run()
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			return Result{Err: "run_command: " + err.Error()}
		}
	}
	tail := buf.tailString(8192)
	ec := code
	return Result{Out: fmt.Sprintf("exit=%d\n%s", code, tail), ExitCode: &ec}
}

// cappedBuffer bounds combined output in memory (first+last 64 KiB), so a
// runaway command cannot exhaust the harness while the tail stays useful.
type cappedBuffer struct {
	head  []byte
	tail  []byte
	total int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.total += len(p)
	if len(b.head) < 64*1024 {
		take := 64*1024 - len(b.head)
		if take > len(p) {
			take = len(p)
		}
		b.head = append(b.head, p[:take]...)
	}
	if len(p) <= 64*1024 {
		b.tail = append(b.tail, p...)
		if len(b.tail) > 64*1024 {
			b.tail = b.tail[len(b.tail)-64*1024:]
		}
	} else {
		b.tail = append(b.tail[:0], p[len(p)-64*1024:]...)
	}
	return len(p), nil
}

func (b *cappedBuffer) tailString(n int) string {
	s := b.String()
	if len(s) > n {
		s = "...\n" + s[len(s)-n:]
	}
	return s
}

func (b *cappedBuffer) String() string {
	if b.total <= 128*1024 {
		return string(b.head)
	}
	return string(b.head) + "\n...[truncated " + fmt.Sprint(b.total-128*1024) + " bytes]...\n" + string(b.tail)
}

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
