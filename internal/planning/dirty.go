package planning

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"

	"tgate/internal/state"
)

// Graph is the sprint dependency graph read from sprint files.
type Graph struct {
	Sprints    []string
	DependsOn  map[string][]string
	Dependents map[string][]string
}

var sprintFileRe = regexp.MustCompile(`^sprint_([0-9]+)\.md$`)

// LoadGraph reads sprint_N.md manifests from the plan directory.
func LoadGraph(planDir string) (*Graph, error) {
	entries, err := os.ReadDir(planDir)
	if err != nil {
		return nil, err
	}
	g := &Graph{DependsOn: map[string][]string{}, Dependents: map[string][]string{}}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		m := sprintFileRe.FindStringSubmatch(entry.Name())
		if m == nil {
			continue
		}
		blob, err := os.ReadFile(filepath.Join(planDir, entry.Name()))
		if err != nil {
			return nil, err
		}
		manifest, err := ParseManifestText(string(blob))
		if err != nil {
			continue // a half-written plan is not a graph node yet
		}
		id := "sprint_" + m[1]
		g.Sprints = append(g.Sprints, id)
		g.DependsOn[id] = append([]string{}, manifest.DependsOn...)
	}
	sort.Slice(g.Sprints, func(i, j int) bool { return sprintNum(g.Sprints[i]) < sprintNum(g.Sprints[j]) })
	for id, deps := range g.DependsOn {
		for _, dep := range deps {
			g.Dependents[dep] = append(g.Dependents[dep], id)
		}
	}
	for id := range g.Dependents {
		sort.Slice(g.Dependents[id], func(i, j int) bool {
			return sprintNum(g.Dependents[id][i]) < sprintNum(g.Dependents[id][j])
		})
	}
	return g, nil
}

func sprintNum(id string) int {
	m := regexp.MustCompile(`[0-9]+`).FindString(id)
	n, _ := strconv.Atoi(m)
	return n
}

// Downstream returns the transitive closure of sprints that depend on from.
func (g *Graph) Downstream(from string) []string {
	seen := map[string]bool{}
	var out []string
	var walk func(string)
	walk = func(id string) {
		for _, dep := range g.Dependents[id] {
			if seen[dep] {
				continue
			}
			seen[dep] = true
			out = append(out, dep)
			walk(dep)
		}
	}
	walk(from)
	sort.Slice(out, func(i, j int) bool { return sprintNum(out[i]) < sprintNum(out[j]) })
	return out
}

// MarkDirty appends a mark_dirty event to the source sprint's log and to
// every downstream sprint's log, and returns their IDs. The trigger is
// preserved so the status view can explain why a sprint is dirty.
func MarkDirty(outDir, planDir, from, reason string) ([]string, error) {
	g, err := LoadGraph(planDir)
	if err != nil {
		return nil, err
	}
	downstream := g.Downstream(from)
	seen := map[string]bool{from: true}
	targets := []string{from}
	for _, id := range downstream {
		if !seen[id] {
			seen[id] = true
			targets = append(targets, id)
		}
	}
	for _, id := range targets {
		sprintDir := filepath.Join(outDir, id)
		if err := os.MkdirAll(sprintDir, 0o755); err != nil {
			return nil, err
		}
		log, err := state.Open(filepath.Join(sprintDir, "events.jsonl"))
		if err != nil {
			return nil, err
		}
		if _, err := log.Append(state.MarkDirty, 0, "", map[string]any{
			"source": from,
			"reason": reason,
		}); err != nil {
			return nil, err
		}
	}
	return targets, nil
}

// DirtyStatus is one sprint's derived dirtiness.
type DirtyStatus struct {
	Dirty  bool
	Reason string
	Source string
}

// Dirty derives dirtiness by replaying each sprint's event log: mark_dirty
// sets it, a plan_rendered with trigger "replan" clears it.
func Dirty(outDir, planDir string) (map[string]DirtyStatus, error) {
	g, err := LoadGraph(planDir)
	if err != nil {
		return nil, err
	}
	out := make(map[string]DirtyStatus, len(g.Sprints))
	for _, id := range g.Sprints {
		path := filepath.Join(outDir, id, "events.jsonl")
		f, err := os.Open(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		events, _, err := state.ScanTolerant(f)
		f.Close()
		if err != nil {
			return nil, err
		}
		var st DirtyStatus
		for _, ev := range events {
			switch ev.Type {
			case state.MarkDirty:
				var data struct {
					Source string `json:"source"`
					Reason string `json:"reason"`
				}
				if json.Unmarshal(ev.Data, &data) == nil {
					st = DirtyStatus{Dirty: true, Source: data.Source, Reason: data.Reason}
				}
			case state.PlanRendered:
				var data struct {
					Trigger string `json:"trigger"`
				}
				if json.Unmarshal(ev.Data, &data) == nil && data.Trigger == "replan" {
					st = DirtyStatus{}
				}
			}
		}
		if st.Dirty {
			out[id] = st
		}
	}
	// Drift is a graph: a dirty sprint dirties its transitive dependents,
	// even ones whose own log has no mark_dirty (e.g. edges added later).
	// g.Sprints is sorted, so one pass propagates the full closure.
	for _, id := range g.Sprints {
		st, ok := out[id]
		if !ok || !st.Dirty {
			continue
		}
		for _, dep := range g.Downstream(id) {
			if cur, exists := out[dep]; !exists || !cur.Dirty {
				out[dep] = DirtyStatus{Dirty: true, Source: id, Reason: "upstream " + id + " dirty: " + st.Reason}
			}
		}
	}
	return out, nil
}

// FormatStatus renders the graph for `tgate status` in the pre-TUI form.
func FormatStatus(g *Graph, dirty map[string]DirtyStatus) string {
	if len(g.Sprints) == 0 {
		return "no sprint files in the plan directory\n"
	}
	var b []byte
	for _, id := range g.Sprints {
		deps := "(none)"
		if len(g.DependsOn[id]) > 0 {
			deps = fmt.Sprint(g.DependsOn[id])
		}
		state := "clean"
		if d, ok := dirty[id]; ok && d.Dirty {
			state = "DIRTY (" + d.Source + ": " + d.Reason + ")"
		}
		b = append(b, []byte(fmt.Sprintf("%-10s deps=%s  %s\n", id, deps, state))...)
	}
	return string(b)
}
