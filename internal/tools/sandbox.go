package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Sandbox enforces the relative-paths law as parameter validation, not a
// prompt rule: absolute paths are rejected at the API boundary and no path
// escapes the project root, including through symlinks. CheckWrite is
// prefix-checked before any filesystem call; AllowSource is true for the
// Executor only, the single source writer (Decision 6).
type Sandbox struct {
	ProjectRoot string   // absolute, symlink-resolved
	WriteRoots  []string // absolute; output dir for non-writer roles
	AllowSource bool
	// Protected paths are writable by the harness, never by a role. The
	// Executor gets tgate.toml and the sprint output tree: a model may read
	// them, but harness configuration and the event log are not source.
	Protected []string
}

// NewSandbox normalizes the project root once. Roots may be relative to it.
func NewSandbox(projectRoot string, allowSource bool, writeRoots ...string) (Sandbox, error) {
	abs, err := filepath.Abs(projectRoot)
	if err != nil {
		return Sandbox{}, err
	}
	abs, err = resolveExisting(abs)
	if err != nil {
		return Sandbox{}, fmt.Errorf("tools: project root: %w", err)
	}
	roots := make([]string, 0, len(writeRoots))
	for _, r := range writeRoots {
		if !filepath.IsAbs(r) {
			r = filepath.Join(abs, r)
		}
		real, err := resolveExisting(r)
		if err != nil {
			return Sandbox{}, fmt.Errorf("tools: write root %q: %w", r, err)
		}
		roots = append(roots, real)
	}
	return Sandbox{ProjectRoot: abs, WriteRoots: roots, AllowSource: allowSource}, nil
}

// Resolve turns a model-supplied path into an absolute path inside the
// project, rejecting absolute paths, `..` escapes and symlink escapes.
func (s Sandbox) Resolve(p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", fmt.Errorf("tools: empty path")
	}
	if filepath.IsAbs(p) || strings.HasPrefix(p, "~") || filepath.VolumeName(p) != "" {
		return "", fmt.Errorf("tools: absolute paths are forbidden, use a path relative to the project root: %q", p)
	}
	clean := filepath.Clean(p)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("tools: path escapes the project root: %q", p)
	}
	root := filepath.Clean(s.ProjectRoot)
	abs := filepath.Clean(filepath.Join(root, clean))
	if !within(root, abs) {
		return "", fmt.Errorf("tools: path escapes the project root: %q", p)
	}
	// Resolve symlinks on the existing prefix: a symlink inside the project
	// must not become a write channel to the host.
	real, err := resolveExisting(abs)
	if err != nil {
		return "", fmt.Errorf("tools: cannot resolve %q: %w", p, err)
	}
	if !within(root, real) {
		return "", fmt.Errorf("tools: path escapes the project root through a symlink: %q", p)
	}
	return real, nil
}

// CheckRead resolves and sanity-checks a file for reading.
func (s Sandbox) CheckRead(p string) (string, error) {
	abs, err := s.Resolve(p)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("tools: unreadable: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("tools: %q is a directory; use glob", p)
	}
	if info.Size() > 1<<20 {
		return "", fmt.Errorf("tools: %q is over the 1 MiB read cap", p)
	}
	return abs, nil
}

// CheckWrite is the write-root gate. Planner, Builder A/B and Reviewer
// write sprint-output paths only; the Executor writes source.
func (s Sandbox) CheckWrite(p string) (string, error) {
	abs, err := s.Resolve(p)
	if err != nil {
		return "", err
	}
	for _, protected := range s.Protected {
		if within(filepath.Clean(protected), abs) {
			return "", fmt.Errorf("tools: %q is harness configuration or the sprint record and is not writable by a role; ask a human to change it", p)
		}
	}
	if s.AllowSource {
		return abs, nil
	}
	for _, root := range s.WriteRoots {
		if within(filepath.Clean(root), abs) && abs != filepath.Clean(root) {
			return abs, nil
		}
	}
	return "", fmt.Errorf("tools: this role may only write inside the sprint output directory: %q", p)
}

// CheckPattern validates a glob pattern before the filesystem sees it.
func (s Sandbox) CheckPattern(pattern string) error {
	if pattern == "" {
		return fmt.Errorf("tools: empty pattern")
	}
	if filepath.IsAbs(pattern) || strings.HasPrefix(pattern, "~") {
		return fmt.Errorf("tools: absolute patterns are forbidden: %q", pattern)
	}
	for _, part := range strings.Split(filepath.ToSlash(pattern), "/") {
		if part == ".." {
			return fmt.Errorf("tools: pattern escapes the project root: %q", pattern)
		}
	}
	return nil
}

func within(root, p string) bool {
	root = filepath.Clean(root)
	p = filepath.Clean(p)
	return p == root || strings.HasPrefix(p, root+string(os.PathSeparator))
}

// resolveExisting resolves the longest existing prefix of p and re-appends
// the missing tail, so new files can be checked without existing yet.
func resolveExisting(p string) (string, error) {
	p = filepath.Clean(p)
	var tail []string
	cur := p
	for {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				real = filepath.Join(real, tail[i])
			}
			return real, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}
