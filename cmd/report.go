package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"tgate/internal/config"
	"tgate/internal/state"
)

type reportRole struct {
	Role       string `json:"role"`
	Model      string `json:"model"`
	Calls      int    `json:"calls"`
	Prompt     int    `json:"prompt_tokens"`
	Completion int    `json:"completion_tokens"`
	DurationMS int64  `json:"duration_ms"`
}

type reportGate struct {
	Name       string `json:"name"`
	Runs       int    `json:"runs"`
	Passed     int    `json:"passed"`
	Failed     int    `json:"failed"`
	DurationMS int64  `json:"duration_ms"`
}

type reportIntervention struct {
	Type    string `json:"type"`
	Summary string `json:"summary"`
	Stage   string `json:"stage,omitempty"`
	Phase   int    `json:"phase"`
}

type sprintReport struct {
	Sprint        int                  `json:"sprint"`
	Events        int                  `json:"events"`
	Result        string               `json:"result"`
	DurationMS    int64                `json:"duration_ms"`
	Phases        int                  `json:"phases"`
	FixCycles     int                  `json:"fix_cycles"`
	Roles         []reportRole         `json:"roles"`
	Gates         []reportGate         `json:"gates"`
	Interventions []reportIntervention `json:"interventions,omitempty"`
	LastVerdict   string               `json:"last_verdict,omitempty"`
}

func newReportCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "report",
		Short: "Summarize a sprint from the event log",
		RunE: func(cmd *cobra.Command, args []string) error {
			sprint, _ := cmd.Flags().GetInt("sprint")
			output, _ := cmd.Flags().GetString("output")
			asJSON, _ := cmd.Flags().GetBool("json")
			rep, err := loadSprintReport(output, sprint)
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(rep)
			}
			printReport(cmd.OutOrStdout(), rep)
			return nil
		},
	}
	cmd.Flags().IntP("sprint", "s", 1, "sprint number")
	cmd.Flags().String("output", "", "output directory (default: [output].dir, else ./tgate-output)")
	cmd.Flags().Bool("json", false, "machine-readable output")
	return cmd
}

func newExplainCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "explain",
		Short: "Explain the latest gate, verdict, or intervention",
		RunE: func(cmd *cobra.Command, args []string) error {
			sprint, _ := cmd.Flags().GetInt("sprint")
			output, _ := cmd.Flags().GetString("output")
			rep, err := loadSprintReport(output, sprint)
			if err != nil {
				return err
			}
			printExplain(cmd.OutOrStdout(), rep)
			return nil
		},
	}
	cmd.Flags().IntP("sprint", "s", 1, "sprint number")
	cmd.Flags().String("output", "", "output directory (default: [output].dir, else ./tgate-output)")
	return cmd
}

func loadSprintReport(output string, sprint int) (sprintReport, error) {
	if output == "" {
		cfg, err := config.LoadForProject(".")
		if err != nil {
			return sprintReport{}, err
		}
		output = cfg.Output.Dir
	}
	path := filepath.Join(output, "sprint_"+strconv.Itoa(sprint), "events.jsonl")
	f, err := os.Open(path)
	if err != nil {
		return sprintReport{}, fmt.Errorf("no event log at %s: %w", path, err)
	}
	defer f.Close()
	events, _, err := state.ScanTolerant(f)
	if err != nil {
		return sprintReport{}, err
	}
	if len(events) == 0 {
		return sprintReport{}, fmt.Errorf("empty event log at %s", path)
	}
	return summarizeSprint(sprint, events), nil
}

func summarizeSprint(sprint int, events []state.Event) sprintReport {
	rep := sprintReport{Sprint: sprint, Events: len(events)}
	roles := map[string]*reportRole{}
	gates := map[string]*reportGate{}
	model := ""
	last := events[len(events)-1].TS
	first := events[0].TS
	runStart := time.Time{}
	for _, ev := range events {
		if ev.TS.Before(first) {
			first = ev.TS
		}
		if ev.TS.After(last) {
			last = ev.TS
		}
		var m map[string]any
		_ = json.Unmarshal(ev.Data, &m)
		switch ev.Type {
		case state.SprintStart:
			runStart = ev.TS
		case state.PhaseEnd:
			rep.Phases++
		case state.Verdict:
			if s, ok := m["result"].(string); ok {
				rep.Result = s
				rep.LastVerdict = s
			}
		case state.Metrics:
			if v, ok := m["fix_cycles"].(float64); ok {
				rep.FixCycles += int(v)
			}
		case state.Intervention:
			iv := reportIntervention{
				Type: str(m["type"]), Summary: str(m["summary"]), Stage: str(m["stage"]), Phase: ev.Phase,
			}
			rep.Interventions = append(rep.Interventions, iv)
		case state.GateResult:
			name := str(m["name"])
			if name == "" {
				continue
			}
			g := gates[name]
			if g == nil {
				g = &reportGate{Name: name}
				gates[name] = g
			}
			g.Runs++
			if b, _ := m["passed"].(bool); b {
				g.Passed++
			} else {
				g.Failed++
			}
			if v, ok := m["duration_ms"].(float64); ok {
				g.DurationMS += int64(v)
			}
		case state.LLMStart:
			if s := str(m["model"]); s != "" {
				model = s
			}
		case state.LLMEnd:
			r := roles[ev.Role]
			if r == nil {
				r = &reportRole{Role: ev.Role}
				roles[ev.Role] = r
			}
			r.Calls++
			r.Model = model
			if v, ok := m["duration_ms"].(float64); ok {
				r.DurationMS += int64(v)
			}
			if usage, ok := m["usage"].(map[string]any); ok {
				r.Prompt += int(num(usage["prompt_tokens"]))
				r.Completion += int(num(usage["completion_tokens"]))
			}
		}
	}
	if !runStart.IsZero() {
		first = runStart
	}
	rep.DurationMS = last.Sub(first).Milliseconds()
	for _, r := range roles {
		rep.Roles = append(rep.Roles, *r)
	}
	sort.Slice(rep.Roles, func(i, j int) bool { return rep.Roles[i].Role < rep.Roles[j].Role })
	for _, g := range gates {
		rep.Gates = append(rep.Gates, *g)
	}
	sort.Slice(rep.Gates, func(i, j int) bool { return rep.Gates[i].Name < rep.Gates[j].Name })
	if rep.Result == "" && len(rep.Interventions) > 0 {
		rep.Result = "INTERVENED"
	}
	return rep
}

func printReport(w interface{ Write([]byte) (int, error) }, rep sprintReport) {
	fmt.Fprintf(w, "Sprint %d · %s · %s\n\n", rep.Sprint, rep.Result, time.Duration(rep.DurationMS)*time.Millisecond)
	fmt.Fprintf(w, "events=%d phases=%d fix_cycles=%d\n\n", rep.Events, rep.Phases, rep.FixCycles)
	fmt.Fprintln(w, "roles")
	for _, r := range rep.Roles {
		fmt.Fprintf(w, "  %-10s %-16s calls=%-3d tokens=%-8d time=%s\n",
			friendlyRole(r.Role), r.Model, r.Calls, r.Prompt+r.Completion, time.Duration(r.DurationMS)*time.Millisecond)
	}
	if len(rep.Gates) > 0 {
		fmt.Fprintln(w, "\ngates")
		for _, g := range rep.Gates {
			fmt.Fprintf(w, "  %-10s runs=%-3d passed=%-3d failed=%-3d time=%s\n",
				g.Name, g.Runs, g.Passed, g.Failed, time.Duration(g.DurationMS)*time.Millisecond)
		}
	}
	if len(rep.Interventions) > 0 {
		fmt.Fprintln(w, "\ninterventions")
		for _, iv := range rep.Interventions {
			fmt.Fprintf(w, "  ph_%d %-20s %s\n", iv.Phase, iv.Type, iv.Summary)
		}
	}
}

func printExplain(w interface{ Write([]byte) (int, error) }, rep sprintReport) {
	if len(rep.Interventions) > 0 {
		iv := rep.Interventions[len(rep.Interventions)-1]
		fmt.Fprintf(w, "Intervention: %s\nPhase: %d\n", iv.Type, iv.Phase)
		if iv.Stage != "" {
			fmt.Fprintf(w, "Stage: %s\n", iv.Stage)
		}
		fmt.Fprintf(w, "Summary: %s\n", iv.Summary)
		fmt.Fprintln(w, "Next: fix the cause, then `tgate resume -s "+strconv.Itoa(rep.Sprint)+"`")
		return
	}
	if rep.LastVerdict != "" {
		fmt.Fprintf(w, "Last verdict: %s\n", rep.LastVerdict)
		if rep.Result == "PASSED" {
			fmt.Fprintln(w, "Next: none — the sprint passed.")
		} else {
			fmt.Fprintln(w, "Next: inspect defects in `tgate status`, then resume.")
		}
		return
	}
	fmt.Fprintln(w, "No intervention or verdict recorded yet.")
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func num(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}
