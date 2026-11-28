package tools

import (
	"context"
	"encoding/json"
	"os"
	"strings"
)

// EditTool is single-occurrence exact replacement. Executor-only: the
// single source writer (Decision 6). Ambiguous matches are rejected to
// prevent quiet wrong edits.
type EditTool struct{ Sandbox Sandbox }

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
	abs, err := t.Sandbox.CheckWrite(path)
	if err != nil {
		return Result{Err: err.Error()}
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
