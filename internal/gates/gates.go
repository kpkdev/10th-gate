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
	buf := &cappedBuffer{}
	cmd.Stdout = buf
	cmd.Stderr = buf
	err := cmd.Run()
	elapsed := time.Since(start)
	tail := buf.tailString(8192)
	r := &Result{Name: name, OutputTail: tail, Duration: elapsed}
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			r.ExitCode = exitErr.ExitCode()
		} else if runCtx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("gates: %s: timed out after %s (output tail: %s)", name, timeout, tail)
		} else {
			return nil, fmt.Errorf("gates: %s: %w", name, err)
		}
	}
	r.Passed = r.ExitCode == 0
	return r, nil
}

// cappedBuffer keeps combined output bounded in memory: the first 64 KiB
// and the last 64 KiB, so a runaway build log cannot exhaust memory while
// error diagnosis still gets the tail.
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
