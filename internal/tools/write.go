package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// WriteTool enforces chunking physically (Decision 2): payloads above the
// chunk limit are rejected with an instructive tool error, so model
// compliance stops mattering. mode=write replaces; mode=append continues a
// chunked write.
type WriteTool struct {
	Sandbox  Sandbox
	MaxLines int
}

func (t WriteTool) Name() string { return "write" }
func (t WriteTool) Description() string {
	return "Write a file in enforced chunks: mode=write replaces the file, mode=append continues it. Payloads over the chunk limit are rejected."
}

func (t WriteTool) Parameters() json.RawMessage {
	return ObjectSchema(map[string]any{
		"path":    stringProp("File path relative to the project root."),
		"mode":    map[string]any{"type": "string", "enum": []string{"write", "append"}, "description": "write replaces; append continues a chunked write."},
		"content": stringProp("Exact file content for this chunk."),
	}, "path", "content")
}

// countLines counts lines the way the tool enforces them.
func countLines(s string) int {
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

func (t WriteTool) Invoke(ctx context.Context, args Args) Result {
	path, _ := args["path"].(string)
	mode, _ := args["mode"].(string)
	content, _ := args["content"].(string)
	if mode == "" {
		mode = "write"
	}
	if path == "" {
		return Result{Err: "write: path required"}
	}
	if t.MaxLines > 0 {
		if n := countLines(content); n > t.MaxLines {
			return Result{Err: fmt.Sprintf(
				"write: payload is %d lines, over the %d-line chunk limit; write the first part with mode=write, then continue with mode=append",
				n, t.MaxLines)}
		}
	}
	abs, err := t.Sandbox.CheckWrite(path)
	if err != nil {
		return Result{Err: err.Error()}
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return Result{Err: err.Error()}
	}
	flag := os.O_WRONLY | os.O_CREATE
	switch mode {
	case "write":
		flag |= os.O_TRUNC
	case "append":
		flag |= os.O_APPEND
	default:
		return Result{Err: "write: mode must be write or append"}
	}
	f, err := os.OpenFile(abs, flag, 0o644)
	if err != nil {
		return Result{Err: err.Error()}
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return Result{Err: err.Error()}
	}
	if err := f.Close(); err != nil {
		return Result{Err: err.Error()}
	}
	return Result{Out: fmt.Sprintf("wrote %d lines to %s (%s)", countLines(content), path, mode)}
}
