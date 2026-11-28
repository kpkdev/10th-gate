package cmd

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"

	"tgate/internal/config"
	"tgate/internal/llm"
)

type specOptions struct {
	Model      string
	Out        string
	Temp       float64
	Force      bool
	Transcript string
}

// newSpecCmd is plan mode: a conversation with the plan model that produces
// the overarching SPEC.md. It never writes source and never starts a sprint.
func newSpecCmd() *cobra.Command {
	opts := specOptions{}
	cmd := &cobra.Command{
		Use:     "spec",
		Aliases: []string{"plan-mode", "brainstorm"},
		Short:   "Plan mode: chat with the plan model, then write SPEC.md",
		Long: "Plan mode is a conversation. Talk the idea out, then /spec writes the\n" +
			"complete overarching document. Hand it to sprint mode with `tgate plan`.",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadForProjectWithProfile(".", profileFlag(cmd))
			if err != nil {
				return err
			}
			opts.Model, _ = cmd.Flags().GetString("model")
			opts.Out, _ = cmd.Flags().GetString("out")
			opts.Temp, _ = cmd.Flags().GetFloat64("temperature")
			opts.Force, _ = cmd.Flags().GetBool("force")
			opts.Transcript, _ = cmd.Flags().GetString("transcript")
			key, err := cfg.ResolveAPIKeyFor("architect")
			if err != nil {
				return err
			}
			return runSpecChat(cmd.Context(), cfg, opts, cmd.InOrStdin(), cmd.OutOrStdout(), llm.NewWithKey(cfg.EndpointFor("architect"), key))
		},
	}
	cmd.Flags().String("model", "", "plan-mode model (default: [models] architect)")
	cmd.Flags().String("out", "SPEC.md", "spec file to write")
	cmd.Flags().Float64("temperature", 0.6, "conversation temperature")
	cmd.Flags().Bool("force", false, "overwrite an existing spec")
	cmd.Flags().String("transcript", "tgate-output/plan-chat.md", "chat transcript path")
	cmd.Flags().String("profile", "", "config profile to apply")
	return cmd
}

func runSpecChat(ctx context.Context, cfg *config.Config, opts specOptions, in io.Reader, out io.Writer, client llm.Streamer) error {
	if opts.Model == "" {
		opts.Model = cfg.ModelFor("architect")
	}
	if opts.Model == "" {
		return fmt.Errorf("spec: no plan model configured; set [models] plan in tgate.toml")
	}
	if opts.Out == "" {
		opts.Out = "SPEC.md"
	}
	reader := bufio.NewReader(in)

	ui := newWizardUI(out)
	ui.Banner()
	fmt.Fprintf(out, "\n%s\n", ui.paint(lipglossBold(), "plan mode · "+opts.Model))
	fmt.Fprintln(out, ui.paint(lipglossFaint(), "Talk the idea out. /help lists commands. /spec writes the document."))
	fmt.Fprintln(out)

	messages := []llm.Message{{Role: "system", Content: specSystemPrompt}}
	if blob, err := os.ReadFile(opts.Out); err == nil && len(blob) > 0 {
		messages = append(messages, llm.Message{
			Role:    "user",
			Content: "Existing SPEC.md, for refinement. Keep what is still true; replace what is not:\n\n" + string(blob),
		})
		ui.Info("loaded existing %s as context (%d bytes)", opts.Out, len(blob))
	}

	var last string
	for {
		fmt.Fprint(out, "you › ")
		line, err := reader.ReadString('\n')
		if err != nil && line == "" {
			fmt.Fprintln(out)
			break
		}
		line = strings.TrimSpace(line)
		if line == "" {
			if err != nil {
				break
			}
			continue
		}
		switch {
		case line == "/quit" || line == "/exit":
			return writeTranscript(opts, messages)
		case line == "/help":
			fmt.Fprintln(out, "  /spec      ask for the complete SPEC.md and write it")
			fmt.Fprintln(out, "  /show      show the last generated spec")
			fmt.Fprintln(out, "  /clear     start a new conversation")
			fmt.Fprintln(out, "  /quit      leave plan mode (transcript is written)")
			continue
		case line == "/show":
			if last == "" {
				fmt.Fprintln(out, "  nothing generated yet")
			} else {
				fmt.Fprintln(out, last)
			}
			continue
		case line == "/clear":
			messages = []llm.Message{{Role: "system", Content: specSystemPrompt}}
			ui.Info("conversation cleared")
			continue
		case line == "/spec":
			line = "Return the complete final SPEC.md now. Output ONLY a fenced Markdown document, beginning with ```markdown and ending with ```. No prose before or after. It must include: Goal, Users, Non-goals, Requirements, Public API and types, Data model, Invariants, Error handling, Testing and acceptance criteria, and sprint-sized milestones."
		}

		messages = append(messages, llm.Message{Role: "user", Content: line})
		fmt.Fprintln(out, "architect › ")
		first := true
		resp, err := client.Stream(ctx, llm.Request{
			Model:       opts.Model,
			Messages:    messages,
			Temperature: opts.Temp,
			MaxTokens:   cfg.LLM.MaxTokens,
			OnDelta: func(s string) {
				if first {
					first = false
				}
				fmt.Fprint(out, s)
			},
		})
		if err != nil {
			messages = messages[:len(messages)-1]
			ui.Warn("model error: %v", err)
			continue
		}
		fmt.Fprintln(out)
		text := strings.TrimSpace(resp.Text)
		if text == "" {
			ui.Warn("empty response")
			continue
		}
		messages = append(messages, llm.Message{Role: "assistant", Content: text})
		last = text

		if strings.Contains(line, "Return the complete final SPEC.md") {
			doc, err := extractSpec(text)
			if err != nil {
				ui.Warn("could not extract spec: %v", err)
				continue
			}
			if _, err := os.Stat(opts.Out); err == nil && !opts.Force {
				ui.Warn("%s exists; rerun with --force or use /show to inspect", opts.Out)
				continue
			}
			if err := os.MkdirAll(filepath.Dir(opts.Out), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(opts.Out, []byte(strings.TrimRight(doc, "\n")+"\n"), 0o644); err != nil {
				return err
			}
			ui.Info("wrote %s (%d bytes)", opts.Out, len(doc))
			fmt.Fprintln(out, "next:")
			fmt.Fprintf(out, "  tgate plan --spec %s --sprints 1\n", opts.Out)
			fmt.Fprintln(out, "  tgate run -s 1")
		}
		if err != nil {
			break
		}
	}
	return writeTranscript(opts, messages)
}

func writeTranscript(opts specOptions, messages []llm.Message) error {
	if opts.Transcript == "" {
		return nil
	}
	var b strings.Builder
	b.WriteString("# Plan mode transcript\n\n")
	b.WriteString("Model: " + opts.Model + "\n\n")
	for _, m := range messages {
		if m.Role == "system" {
			continue
		}
		b.WriteString("## " + m.Role + "\n\n" + m.Content + "\n\n")
	}
	if err := os.MkdirAll(filepath.Dir(opts.Transcript), 0o755); err != nil {
		return err
	}
	return os.WriteFile(opts.Transcript, []byte(b.String()), 0o644)
}

func extractSpec(text string) (string, error) {
	for _, fence := range []string{"```markdown", "```md", "```"} {
		if i := strings.Index(text, fence); i >= 0 {
			rest := text[i+len(fence):]
			// Use the last closing fence so fenced code blocks inside the
			// specification do not truncate it at their own closing fence.
			if j := strings.LastIndex(rest, "```"); j >= 0 {
				return strings.TrimSpace(rest[:j]), nil
			}
		}
	}
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "# ") {
		return trimmed, nil
	}
	return "", fmt.Errorf("no fenced Markdown document found")
}

const specSystemPrompt = `You are the plan-mode architect for tgate, a gated sprint harness.

Your job is to help a human turn an idea into a rigorous overarching SPEC.md
that can be split into sprints. Work conversationally: ask clarifying questions
when a requirement is genuinely ambiguous, but prefer making a concrete,
testable decision and stating it.

Until the human explicitly asks for the final spec, respond conversationally:
ask clarifying questions, propose options, and discuss tradeoffs. Do not emit a
spec document early; a wall of spec is not a conversation.

When the human asks for the final spec, output ONLY one fenced Markdown
document with a complete specification. Include:
- Goal
- Users and use cases
- Non-goals
- Functional requirements
- Public API/types with exact signatures where relevant
- Data model and invariants
- Error handling and edge cases
- Testing and acceptance criteria
- Milestones that are sprint-sized

No prose before or after the fence. Do not write source code for the product;
write the specification, not the implementation.`

func lipglossBold() lipgloss.Style  { return lipgloss.NewStyle().Bold(true) }
func lipglossFaint() lipgloss.Style { return lipgloss.NewStyle().Faint(true) }
