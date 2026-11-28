package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"tgate/internal/config"
	"tgate/internal/state"
)

// Log is the v0.0 dashboard: a pretty-printer over the append-only event
// log. The TUI (v0.2) renders the same events; the log is the source.
func newLogCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "log",
		Short: "Pretty-print a sprint's event log",
		RunE: func(cmd *cobra.Command, args []string) error {
			sprint, err := cmd.Flags().GetInt("sprint")
			if err != nil {
				return err
			}
			limit, err := cmd.Flags().GetInt("limit")
			if err != nil {
				return err
			}
			output, err := cmd.Flags().GetString("output")
			if err != nil {
				return err
			}
			if output == "" {
				// Read-side commands must survive a config a model corrupted:
				// the event log is the source of truth, not tgate.toml.
				cfg, cfgErr := config.LoadForProject(".")
				if cfgErr != nil {
					fmt.Fprintf(os.Stderr, "warning: %v; reading ./tgate-output (use --output to override)\n", cfgErr)
					output = "./tgate-output"
				} else {
					output = cfg.Output.Dir
				}
			}
			path := filepath.Join(output, "sprint_"+strconv.Itoa(sprint), "events.jsonl")
			f, err := os.Open(path)
			if err != nil {
				return fmt.Errorf("no event log at %s (has the sprint started?): %w", path, err)
			}
			defer f.Close()
			events, torn, err := state.ScanTolerant(f)
			if err != nil {
				return err
			}
			if torn {
				fmt.Fprintln(os.Stderr, "warning: event log ends in a torn line (kill mid-write); earlier events are intact")
			}
			d := state.Derive(events)
			if limit > 0 && len(events) > limit {
				events = events[len(events)-limit:]
			}
			for _, ev := range events {
				fmt.Printf("%4d  %-16s  ph=%-2d role=%-10s %s\n",
					ev.Seq, ev.Type, ev.Phase, roleOrDash(friendlyRole(ev.Role)), eventSummary(ev))
			}
			fmt.Printf("--- events=%d phase=%d stage=%s chunks=%d gate_failures=%d last_verdict=%s paused=%t\n",
				d.Events, d.Phase, stageOrDash(d.Stage), d.Chunks, d.GateFailures, verdictOrDash(d.LastVerdict), pauseMarker(path))
			return nil
		},
	}
	cmd.Flags().IntP("sprint", "s", 1, "sprint number")
	cmd.Flags().Int("limit", 30, "only the last N events (0 = all)")
	cmd.Flags().String("output", "", "output directory (default: [output].dir from tgate.toml, else ./tgate-output)")
	return cmd
}

func friendlyRole(r string) string {
	switch r {
	case "builder_a":
		return "plan"
	case "builder_b":
		return "fix"
	case "architect":
		return "arch"
	case "planner":
		return "arch"
	default:
		return r
	}
}

func roleOrDash(r string) string {
	if r == "" {
		return "-"
	}
	return r
}

func stageOrDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func verdictOrDash(v string) string {
	if v == "" {
		return "-"
	}
	return v
}

func pauseMarker(eventsPath string) bool {
	_, err := os.Stat(filepath.Join(filepath.Dir(eventsPath), "pause"))
	return err == nil
}

// eventSummary renders the useful payload bits per event type. Raw JSON stays
// in the file; this is the human view.
func eventSummary(ev state.Event) string {
	var m map[string]any
	if len(ev.Data) > 0 {
		_ = json.Unmarshal(ev.Data, &m)
	}
	switch ev.Type {
	case state.Stage:
		return fmt.Sprintf("%v -> %v kind=%v attempt=%v", m["from"], m["to"], m["kind"], m["attempt"])
	case state.LLMStart:
		return fmt.Sprintf("model=%v temp=%v seed=%v schema=%v", m["model"], m["temperature"], m["seed"], m["schema"])
	case state.LLMEnd:
		return fmt.Sprintf("usage=%v duration_ms=%v finish=%v partial=%v", tokens(m["usage"]), m["duration_ms"], m["finish_reason"], m["partial"])
	case state.GateStart:
		return fmt.Sprintf("%v %v", m["name"], m["argv"])
	case state.GateResult:
		return fmt.Sprintf("%v exit=%v passed=%v %vms", m["name"], m["exit_code"], m["passed"], m["duration_ms"])
	case state.ToolCall:
		return fmt.Sprintf("%v %v", m["tool"], compact(m["args"]))
	case state.ToolResult:
		s := fmt.Sprintf("%v ok=%v", m["tool"], m["ok"])
		if e, ok := m["error"].(string); ok && e != "" {
			s += " error=" + e
		}
		if c, ok := m["exit_code"]; ok {
			s += fmt.Sprintf(" exit=%v", c)
		}
		return s
	case state.Findings:
		return fmt.Sprintf("kind=%v count=%v areas=%v", m["kind"], m["count"], compact(m["areas"]))
	case state.Verdict:
		return fmt.Sprintf("%v blocking=%v stage=%v", m["result"], compact(m["blocking"]), m["stage"])
	case state.ReviewPending:
		return fmt.Sprintf("temp=%v source=%v grace=%v updated=%v", m["temp"], m["source"], m["grace"], m["updated"])
	case state.ScopeCheck:
		return fmt.Sprintf("passed=%v changed=%v violations=%v", m["passed"], compact(m["changed"]), compact(m["violations"]))
	case state.Intervention:
		return fmt.Sprintf("%v: %v", m["type"], m["summary"])
	case state.Metrics:
		return fmt.Sprintf("fix_cycles=%v reviews=%v degenerate=%v total_ms=%v", m["fix_cycles"], m["detection_passes"], m["degenerate_empty"], m["total_ms"])
	case state.FixPlan:
		return fmt.Sprintf("path=%v attempt=%v findings=%v", m["path"], m["attempt"], compact(m["findings"]))
	case state.Confirmation:
		return fmt.Sprintf("verdict=%v expected=%v", m["verdict"], compact(m["expected"]))
	case state.PhaseStart:
		return fmt.Sprintf("%v", m["file"])
	case state.PhaseEnd:
		return fmt.Sprintf("passed=%v verdict=%v attempts=%v", m["passed"], m["verdict"], m["attempts"])
	case state.PlanPreflightResult:
		return fmt.Sprintf("dirty=%v problems=%v", m["dirty"], compact(m["problems"]))
	}
	return compact(m)
}

func compact(v any) string {
	if v == nil {
		return "-"
	}
	if s, ok := v.(string); ok {
		return s
	}
	blob, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	s := string(blob)
	if len(s) > 160 {
		s = s[:160] + "..."
	}
	return strings.ReplaceAll(s, "\n", " ")
}

func tokens(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return "-"
	}
	return fmt.Sprintf("%v", m["total_tokens"])
}
