package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const maxResults = 50

// ReadTool is enforced, capped, logged inspection: replacement for shell
// culture. Read-only roles and the Executor both use it.
type ReadTool struct{ Sandbox Sandbox }

func (t ReadTool) Name() string        { return "read" }
func (t ReadTool) Description() string { return "Read one file inside the project (cap: 1 MiB)." }

func (t ReadTool) Parameters() json.RawMessage {
	return ObjectSchema(map[string]any{
		"path": stringProp("File path relative to the project root."),
	}, "path")
}

func (t ReadTool) Invoke(ctx context.Context, args Args) Result {
	path, _ := args["path"].(string)
	abs, err := t.Sandbox.CheckRead(path)
	if err != nil {
		return Result{Err: err.Error()}
	}
	blob, err := os.ReadFile(abs)
	if err != nil {
		return Result{Err: err.Error()}
	}
	return Result{Out: string(blob)}
}

// GlobTool lists paths by pattern, confined to the project root.
type GlobTool struct{ Sandbox Sandbox }

func (t GlobTool) Name() string { return "glob" }
func (t GlobTool) Description() string {
	return "List files matching a glob pattern, relative to the project root."
}

func (t GlobTool) Parameters() json.RawMessage {
	return ObjectSchema(map[string]any{
		"pattern": stringProp("Glob pattern such as internal/**/*.go."),
	}, "pattern")
}

func (t GlobTool) Invoke(ctx context.Context, args Args) Result {
	pattern, _ := args["pattern"].(string)
	if err := t.Sandbox.CheckPattern(pattern); err != nil {
		return Result{Err: "glob: " + err.Error()}
	}
	matches, err := filepath.Glob(filepath.Join(t.Sandbox.ProjectRoot, pattern))
	if err != nil {
		return Result{Err: "glob: bad pattern"}
	}
	root := filepath.Clean(t.Sandbox.ProjectRoot)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		real, err := t.Sandbox.Resolve(relativeTo(root, m))
		if err != nil {
			continue
		}
		if info, err := os.Stat(real); err != nil || info.IsDir() {
			continue
		}
		rel, err := filepath.Rel(root, real)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		out = append(out, filepath.ToSlash(rel))
		if len(out) >= maxResults {
			break
		}
	}
	return Result{Out: strings.Join(out, "\n")}
}

func relativeTo(root, p string) string {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return p
	}
	return rel
}

// GrepTool is a line-numbered, read-only regex search with result caps.
type GrepTool struct{ Sandbox Sandbox }

func (t GrepTool) Name() string { return "grep" }
func (t GrepTool) Description() string {
	return "Line-numbered regex search under a project path (read-only, capped results)."
}

func (t GrepTool) Parameters() json.RawMessage {
	return ObjectSchema(map[string]any{
		"pattern": stringProp("Go/RE2 regular expression."),
		"path":    stringProp("File or directory relative to the project root; defaults to the root."),
	}, "pattern")
}

func (t GrepTool) Invoke(ctx context.Context, args Args) Result {
	pattern, _ := args["pattern"].(string)
	path, _ := args["path"].(string)
	if pattern == "" {
		return Result{Err: "grep: pattern required"}
	}
	if path == "" {
		path = "."
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return Result{Err: "grep: " + err.Error()}
	}
	abs, err := t.Sandbox.Resolve(path)
	if err != nil {
		return Result{Err: err.Error()}
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Result{Err: "grep: bad path: " + err.Error()}
	}
	root := filepath.Clean(t.Sandbox.ProjectRoot)
	var hits []string
	if !info.IsDir() {
		info = nil
		scanFile(abs, root, re, &hits)
		return Result{Out: strings.Join(hits, "\n")}
	}
	_ = filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if len(hits) >= maxResults {
			return fs.SkipAll
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil // never follow symlinks out of the tree
		}
		scanFile(p, root, re, &hits)
		return nil
	})
	return Result{Out: strings.Join(hits, "\n")}
}

func scanFile(p, root string, re *regexp.Regexp, hits *[]string) {
	info, err := os.Stat(p)
	if err != nil || info.IsDir() || info.Size() > 1<<20 {
		return
	}
	blob, err := os.ReadFile(p)
	if err != nil {
		return
	}
	rel, _ := filepath.Rel(root, p)
	for i, line := range strings.Split(string(blob), "\n") {
		if len(*hits) >= maxResults {
			return
		}
		if re.MatchString(line) {
			*hits = append(*hits, fmt.Sprintf("%s:%d: %s", filepath.ToSlash(rel), i+1, strings.TrimSpace(line)))
		}
	}
}
