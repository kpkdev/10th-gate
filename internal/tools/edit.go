package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// EditTool is single-occurrence exact replacement. Executor-only: the
// single source writer (Decision 6). Ambiguous matches are rejected to
// prevent quiet wrong edits. The replacement payload is chunk-capped exactly
// like the write tool: one edit cannot smuggle in an oversized change.
type EditTool struct {
	Sandbox  Sandbox
	MaxLines int
}

func (t EditTool) Name() string { return "edit" }
func (t EditTool) Description() string {
	return "Replace the single occurrence of old with new in a file."
}

func (t EditTool) Parameters() json.RawMessage {
	return ObjectSchema(map[string]any{
		"path": stringProp("File path relative to the project root."),
		"old":  stringProp("Exact text to replace; must occur exactly once."),
		"new":  stringProp("Replacement text."),
	}, "path", "old", "new")
}

func (t EditTool) Invoke(ctx context.Context, args Args) Result {
	path, _ := args["path"].(string)
	oldText, _ := args["old"].(string)
	newText, _ := args["new"].(string)
	if path == "" || oldText == "" {
		return Result{Err: "edit: path and old required"}
	}
	if t.MaxLines > 0 {
		if n := countLines(newText); n > t.MaxLines {
			return Result{Err: fmt.Sprintf(
				"edit: replacement is %d lines, over the %d-line chunk limit; split it into several edit calls",
				n, t.MaxLines)}
		}
	}
	abs, err := t.Sandbox.CheckWrite(path)
	if err != nil {
		return Result{Err: err.Error()}
	}
	info, err := os.Stat(abs)
	if err != nil {
		return Result{Err: err.Error()}
	}
	if info.IsDir() {
		return Result{Err: fmt.Sprintf("edit: %q is a directory", path)}
	}
	if info.Size() > 1<<20 {
		return Result{Err: fmt.Sprintf("edit: %q is over the 1 MiB edit cap; use write chunks to rewrite it", path)}
	}
	blob, err := os.ReadFile(abs)
	if err != nil {
		return Result{Err: err.Error()}
	}
	s := string(blob)
	i := strings.Index(s, oldText)
	if i < 0 {
		return Result{Err: "edit: old text not found"}
	}
	if strings.Contains(s[i+len(oldText):], oldText) {
		return Result{Err: "edit: old text is ambiguous (2+ occurrences); include more surrounding context"}
	}
	out := s[:i] + newText + s[i+len(oldText):]
	if err := os.WriteFile(abs, []byte(out), 0o644); err != nil {
		return Result{Err: err.Error()}
	}
	return Result{Out: "edited " + path}
}
