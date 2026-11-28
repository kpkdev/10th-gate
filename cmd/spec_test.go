package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tgate/internal/config"
	"tgate/internal/llm"
)

type fakeSpecStreamer struct {
	resp  *llm.Response
	calls []llm.Request
}

func (f *fakeSpecStreamer) Stream(ctx context.Context, req llm.Request) (*llm.Response, error) {
	f.calls = append(f.calls, req)
	return f.resp, nil
}

func specConfig() *config.Config {
	return &config.Config{
		Models: map[string]string{"plan": "architect", "planner": "planner"},
		LLM:    config.LLM{Endpoint: "http://example", MaxTokens: 4096},
	}
}

func TestSpecChatWritesFencedDocument(t *testing.T) {
	root := t.TempDir()
	outPath := filepath.Join(root, "SPEC.md")
	transcript := filepath.Join(root, "tgate-output", "plan-chat.md")
	fake := &fakeSpecStreamer{resp: &llm.Response{Text: "```markdown\n# Ledger Spec\n\nGoal: test.\n```"}}
	var out bytes.Buffer
	err := runSpecChat(context.Background(), specConfig(), specOptions{
		Out: outPath, Force: true, Transcript: transcript, Temp: 0.6,
	}, strings.NewReader("/spec\n"), &out, fake)
	if err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(blob), "# Ledger Spec") {
		t.Fatalf("spec = %q", blob)
	}
	if len(fake.calls) != 1 || !strings.Contains(fake.calls[0].Messages[0].Content, "plan-mode architect") {
		t.Fatalf("calls = %+v", fake.calls)
	}
	if _, err := os.Stat(transcript); err != nil {
		t.Fatalf("transcript: %v", err)
	}
}

func TestSpecChatQuitAndClear(t *testing.T) {
	root := t.TempDir()
	var out bytes.Buffer
	err := runSpecChat(context.Background(), specConfig(), specOptions{
		Out: filepath.Join(root, "SPEC.md"), Transcript: "",
	}, strings.NewReader("/help\n/clear\n/quit\n"), &out, &fakeSpecStreamer{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "conversation cleared") {
		t.Fatalf("output:\n%s", out.String())
	}
}

func TestExtractSpecRejectsProse(t *testing.T) {
	if _, err := extractSpec("here is an idea"); err == nil {
		t.Fatal("expected error")
	}
	doc, err := extractSpec("```md\n# X\n\n```go\nfunc main() {}\n```\n\n## End\n```")
	if err != nil || !strings.Contains(doc, "func main") || !strings.Contains(doc, "## End") {
		t.Fatalf("doc=%q err=%v", doc, err)
	}
}
