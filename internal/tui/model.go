// Package tui is a strictly read-side view over the event log. It renders
// state and writes only the disk sidecars the pipeline consumes
// (turn_control.json, decision.json). It never calls pipeline methods.
package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"tgate/internal/config"
	"tgate/internal/findings"
	"tgate/internal/planning"
	"tgate/internal/state"
)

type tickMsg time.Time
type gateAnim struct {
	Name  string
	Frame int
}
type actionMsg struct {
	status string
	err    error
	temp   *float64
}

type focusPane int

const (
	focusPhases focusPane = iota
	focusDefects
	focusVerifications
	focusIntervention
	focusStream
)

type tabInfo struct {
	ID           string
	Dirty        bool
	DirtySource  string
	DirtyReason  string
	Complete     bool
	Running      bool
	Intervention bool
}

type phaseRow struct {
	Phase    int
	State    string
	Sub      string
	Done     bool
	Passed   bool
	Verdict  string
	Attempts int
	Dirty    bool
	Started  bool
	Chunks   int
	Total    int
}

type gateRow struct {
	Name     string
	Status   string // running, passed, failed, waiting
	Duration int
	Phase    int
	History  []string
	Output   string
}

type defectRow struct {
	ID         string
	Severity   findings.Severity
	Confidence findings.Confidence
	Location   string
	Claim      string
	Evidence   string
	Status     string // confirmed, unresolved, unconfirmed, regressed, resolved
	IsGate     bool
	Seq        int
	History    []string
}

type verdictRow struct {
	Phase  int
	Result string
	Detail string
	Seq    int
}

type interventionRow struct {
	Type    string
	Summary string
	Stage   string
}

// verificationRow is one confirmation pass (the fix cycle's verification
// step): per finding ID a resolved/unresolved/regressed status, plus any new
// findings a patch introduced, and the derived verdict of that pass.
type verificationRow struct {
	Phase   int
	Pass    int
	Verdict string
	Lines   []string // "F1 resolved", ...
	New     int
	Seq     int
}

type Model struct {
	cfg     *config.Config
	outDir  string
	planDir string
	sprint  int

	graph          *planning.Graph
	dirty          map[string]planning.DirtyStatus
	tabs           []tabInfo
	events         []state.Event
	derived        state.DerivedState
	review         float64
	reviewSource   string
	reviewPending  bool
	pauseRequested bool
	steerText      string
	status         string
	width          int
	height         int

	phases             []phaseRow
	phaseCursor        int
	phaseScroll        int
	phasePinned        bool
	gates              []gateRow
	gatesScroll        int
	defects            []defectRow
	defectCursor       int
	defectScroll       int
	defectPinned       bool
	intervention       *interventionRow
	interventionScroll int
	verdicts           []verdictRow
	verdictScroll      int
	verifications      []verificationRow
	verifScroll        int
	gateAnim           *gateAnim
	gateStates         map[string]string

	focus           focusPane
	showHelp        bool
	overlay         string // "", "plan", "defect", "graph"
	overlayTitle    string
	overlayLines    []string
	overlayScroll   int
	overlayIndex    int
	graphOrder      []string
	followStream    bool
	compactStream   bool
	compactSet      bool
	elapsedTime     bool
	streamOffset    int
	phaseBoundaries []int
}

var (
	titleStyle      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(lipgloss.Color("62")).Padding(0, 1)
	subtitleStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("252"))
	panelTitleStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("117"))
	dimStyle        = lipgloss.NewStyle().Faint(true)
	okStyle         = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	badStyle        = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	warnStyle       = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	focusStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("81")).Bold(true)
)

// Snapshot renders the same view once, without entering the alternate screen.
func Snapshot(cfg *config.Config, sprint int) (string, error) {
	outDir := cfg.Output.Dir
	if !filepath.IsAbs(outDir) {
		root, err := cfg.ProjectRoot()
		if err != nil {
			return "", err
		}
		outDir = filepath.Join(root, outDir)
	}
	m := &Model{cfg: cfg, outDir: outDir, planDir: filepath.Join(outDir, "plan"), sprint: sprint, review: cfg.Review.DetectionTempDefault, followStream: true, compactStream: true}
	m.refresh()
	return m.View(), nil
}

func Run(ctx context.Context, cfg *config.Config, sprint int) error {
	outDir := cfg.Output.Dir
	if !filepath.IsAbs(outDir) {
		root, err := cfg.ProjectRoot()
		if err != nil {
			return err
		}
		outDir = filepath.Join(root, outDir)
	}
	m := &Model{cfg: cfg, outDir: outDir, planDir: filepath.Join(outDir, "plan"), sprint: sprint, review: cfg.Review.DetectionTempDefault, followStream: true, compactStream: true}
	m.refresh()
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithContext(ctx))
	_, err := p.Run()
	return err
}

func (m *Model) Init() tea.Cmd { return m.tickCmd() }

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tickMsg:
		m.advanceGateAnim()
		m.refresh()
		return m, m.tickCmd()
	case actionMsg:
		if msg.err != nil {
			m.status = msg.err.Error()
		} else {
			m.status = msg.status
			if msg.temp != nil {
				m.review = *msg.temp
			}
		}
		return m, nil
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.MouseMsg:
		if msg.Action != tea.MouseActionPress {
			return m, nil
		}
		switch msg.Button {
		case tea.MouseButtonWheelUp:
			m.scrollFocused(-1)
		case tea.MouseButtonWheelDown:
			m.scrollFocused(1)
		}
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.overlay != "" {
		if m.overlay == "steer" {
			switch msg.String() {
			case "esc":
				m.closeOverlay()
			case "enter":
				cmd := m.queueSteer()
				if cmd != nil {
					m.closeOverlay()
				}
				return m, cmd
			case "backspace":
				r := []rune(m.steerText)
				if len(r) > 0 {
					m.steerText = string(r[:len(r)-1])
				}
			case "ctrl+u":
				m.steerText = ""
			default:
				m.steerText += string(msg.Runes)
			}
			return m, nil
		}
		switch msg.String() {
		case "esc":
			m.closeOverlay()
		case "j", "down":
			if m.overlay == "graph" {
				m.moveGraph(1)
			} else {
				m.overlayScroll++
			}
		case "k", "up":
			if m.overlay == "graph" {
				m.moveGraph(-1)
			} else {
				m.overlayScroll--
				if m.overlayScroll < 0 {
					m.overlayScroll = 0
				}
			}
		case "enter", " ":
			if m.overlay == "graph" && len(m.graphOrder) > 0 {
				id := m.graphOrder[m.overlayIndex]
				fmt.Sscanf(id, "sprint_%d", &m.sprint)
				m.closeOverlay()
				m.phaseCursor, m.defectCursor, m.streamOffset = 0, 0, 0
				m.refresh()
			}
		case "q", "ctrl+c":
			return m, tea.Quit
		}
		return m, nil
	}
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "?":
		if m.overlay == "help" {
			m.closeOverlay()
		} else {
			m.openHelp()
		}
	case "tab":
		m.focus = m.nextFocus()
	case "[", "left":
		m.switchSprint(-1)
	case "]", "right":
		m.switchSprint(1)
	case "G":
		m.openGraph()
	case "d":
		m.focus = focusDefects
	case "v":
		m.focus = focusVerifications
	case "esc":
		m.followStream = true
	case "i":
		m.overlay = "steer"
		m.steerText = ""
		m.overlayScroll = 0
	case "x":
		return m, m.queuePause()
	case "t":
		if !m.reviewPending {
			m.status = "no review is pending; temp override not sent"
			return m, nil
		}
		return m, m.queueReviewTemp()
	case "y":
		if m.focus == focusIntervention && m.intervention != nil {
			return m, m.queueDecision("retry")
		}
	case "n":
		if m.focus == focusIntervention && m.intervention != nil {
			return m, m.queueDecision("abort")
		}
		if m.focus == focusStream {
			m.jumpPhase(1)
		}
	case "u":
		if m.focus == focusIntervention && m.intervention != nil {
			return m, m.queueDecision("accept")
		}
	case "j", "down":
		m.moveFocused(1)
	case "k", "up":
		m.moveFocused(-1)
	case "enter", " ":
		switch m.focus {
		case focusPhases:
			m.openPlan()
		case focusDefects:
			m.openDefect()
		}
	case "f":
		if m.focus == focusStream {
			m.followStream = !m.followStream
		}
	case "h":
		if m.focus == focusStream {
			m.compactStream = !m.compactStream
			m.compactSet = true
		}
	case "e":
		if m.focus == focusStream {
			m.elapsedTime = !m.elapsedTime
		}
	case "p":
		if m.focus == focusStream {
			m.jumpPhase(-1)
		}
	case "<":
		m.followStream = false
		m.streamOffset = 0
	case ">":
		m.followStream = true
	}
	return m, nil
}

func (m *Model) tickCmd() tea.Cmd {
	delay := time.Second
	if m.gateAnim != nil {
		return tea.Tick(70*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
	}
	for _, g := range m.gates {
		if g.Status == "running" {
			delay = 200 * time.Millisecond
			break
		}
	}
	return tea.Tick(delay, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *Model) refresh() {
	if g, err := planning.LoadGraph(m.planDir); err == nil {
		m.graph = g
	}
	if d, err := planning.Dirty(m.outDir, m.planDir); err == nil {
		m.dirty = d
	}
	m.loadTabs()

	path := filepath.Join(m.outDir, fmt.Sprintf("sprint_%d", m.sprint), "events.jsonl")
	f, err := os.Open(path)
	if err != nil {
		m.events = nil
		m.derived = state.DerivedState{}
		m.rebuild(nil)
		return
	}
	events, _, err := state.ScanTolerant(f)
	f.Close()
	if err != nil {
		m.status = "event log unreadable: " + err.Error()
		return
	}
	m.events = events
	m.derived = state.Derive(events)
	prev := make(map[string]string, len(m.gates))
	for _, g := range m.gates {
		prev[g.Name] = g.Status
	}
	m.rebuild(events)
	for _, g := range m.gates {
		if prev[g.Name] == "running" && g.Status == "passed" {
			m.gateAnim = &gateAnim{Name: g.Name}
			break
		}
	}
	m.gateStates = prev
}

func (m *Model) loadTabs() {
	m.tabs = nil
	if m.graph == nil {
		return
	}
	order := topoSprints(m.graph)
	for _, id := range order {
		t := tabInfo{ID: id}
		if d, ok := m.dirty[id]; ok && d.Dirty {
			t.Dirty = true
			t.DirtySource = d.Source
			t.DirtyReason = d.Reason
		}
		path := filepath.Join(m.outDir, id, "events.jsonl")
		if f, err := os.Open(path); err == nil {
			events, _, _ := state.ScanTolerant(f)
			f.Close()
			if len(events) > 0 {
				t.Running = true
				open := false
				for _, ev := range events {
					switch ev.Type {
					case state.SprintEnd:
						t.Complete = true
						t.Running = false
						open = false
					case state.Intervention:
						open = true
					case state.Decision, state.PhaseEnd:
						open = false
					}
				}
				t.Intervention = open
			}
		}
		m.tabs = append(m.tabs, t)
	}
}

func topoSprints(g *planning.Graph) []string {
	remaining := map[string]bool{}
	for _, id := range g.Sprints {
		remaining[id] = true
	}
	var out []string
	for len(remaining) > 0 {
		progressed := false
		for _, id := range g.Sprints {
			if !remaining[id] {
				continue
			}
			ready := true
			for _, dep := range g.DependsOn[id] {
				if remaining[dep] {
					ready = false
					break
				}
			}
			if ready {
				out = append(out, id)
				delete(remaining, id)
				progressed = true
			}
		}
		if !progressed {
			for _, id := range g.Sprints {
				if remaining[id] {
					out = append(out, id)
					delete(remaining, id)
				}
			}
		}
	}
	return out
}

func (m *Model) rebuild(events []state.Event) {
	m.phases = nil
	m.gates = nil
	m.defects = nil
	m.verdicts = nil
	m.verifications = nil
	m.intervention = nil
	m.phaseBoundaries = nil
	phaseIdx := map[int]int{}
	var lastReview *findings.Review
	verdictMap := map[int]verdictRow{}
	reviewPending := false
	confirm := map[string]string{}
	confirmHistory := map[string][]string{}
	confirmPass := 0
	gateOutput := map[string]string{}
	gateFail := map[string]bool{}
	gateSeen := map[string]bool{}
	var curPhase int
	for _, ev := range events {
		switch ev.Type {
		case state.PhaseStart:
			m.phases = append(m.phases, phaseRow{Phase: ev.Phase, State: "pending", Started: true, Total: m.phaseTotal(ev.Phase)})
			phaseIdx[ev.Phase] = len(m.phases) - 1
			curPhase = ev.Phase
			m.phaseBoundaries = append(m.phaseBoundaries, ev.Seq)
		case state.PhaseEnd:
			m.intervention = nil
			if i, ok := phaseIdx[ev.Phase]; ok {
				m.phases[i].Done = true
				var d struct {
					Passed  bool   `json:"passed"`
					Verdict string `json:"verdict"`
					Attempt int    `json:"attempts"`
				}
				_ = json.Unmarshal(ev.Data, &d)
				m.phases[i].Passed = d.Passed
				m.phases[i].Verdict = d.Verdict
				m.phases[i].Attempts = d.Attempt
				if d.Passed {
					m.phases[i].State = "passed"
				} else {
					m.phases[i].State = "failed"
				}
				m.phases[i].Sub = "v " + d.Verdict
			}
		case state.Stage:
			var d struct {
				From, To, Kind string
				Attempt        int `json:"attempt"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			if d.To == "NEXT_PHASE" || d.To == "PLANNING" {
				m.intervention = nil
			}
			if d.To == "FIX_B" {
				if i, ok := phaseIdx[curPhase]; ok {
					m.phases[i].Attempts++
				}
			}
			if i, ok := phaseIdx[curPhase]; ok && d.To != "" {
				m.phases[i].State = d.To
				m.phases[i].Sub = stageSub(d.To, d.Kind)
			}
		case state.ToolCall:
			if ev.Role == "executor" {
				var d struct {
					Tool string `json:"tool"`
				}
				if json.Unmarshal(ev.Data, &d) == nil && (d.Tool == "write" || d.Tool == "edit") {
					if i, ok := phaseIdx[curPhase]; ok {
						m.phases[i].Sub = "writing"
					}
				}
			}
		case state.GateStart:
			var d struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(ev.Data, &d)
			if d.Name != "" {
				m.upsertGate(gateRow{Name: d.Name, Status: "running", Phase: curPhase})
			}
		case state.GateResult:
			var d struct {
				Name       string `json:"name"`
				Passed     bool   `json:"passed"`
				DurationMS int    `json:"duration_ms"`
				OutputTail string `json:"output_tail"`
			}
			if json.Unmarshal(ev.Data, &d) == nil && d.Name != "" {
				gateSeen[d.Name] = true
				status := "failed"
				if d.Passed {
					status = "passed"
					delete(gateFail, d.Name)
				} else {
					gateFail[d.Name] = true
					gateOutput[d.Name] = d.OutputTail
				}
				m.upsertGate(gateRow{Name: d.Name, Status: status, Duration: d.DurationMS, Phase: curPhase, Output: d.OutputTail})
			}
		case state.Findings:
			var d struct {
				Kind   string          `json:"kind"`
				Review json.RawMessage `json:"review"`
			}
			if json.Unmarshal(ev.Data, &d) == nil && d.Kind != "malformed" && d.Kind != "schema_fallback" && d.Kind != "deduped" {
				if d.Kind == "plan_gap" {
					if i, ok := phaseIdx[ev.Phase]; ok {
						m.phases[i].Dirty = true
					}
					continue
				}
				var r findings.Review
				if json.Unmarshal(d.Review, &r) == nil && len(r.Findings) > 0 {
					lastReview = &r
				}
			}
		case state.Confirmation:
			var d struct {
				Pass    findings.Pass `json:"pass"`
				Verdict string        `json:"verdict"`
			}
			if json.Unmarshal(ev.Data, &d) == nil {
				confirmPass++
				vrow := verificationRow{Phase: ev.Phase, Pass: confirmPass, Verdict: d.Verdict, New: len(d.Pass.NewFindings), Seq: ev.Seq}
				for _, c := range d.Pass.Confirmations {
					confirm[c.FindingID] = string(c.Status)
					confirmHistory[c.FindingID] = append(confirmHistory[c.FindingID], fmt.Sprintf("pass %d: %s", confirmPass, c.Status))
					vrow.Lines = append(vrow.Lines, fmt.Sprintf("%s %s", c.FindingID, c.Status))
				}
				m.verifications = append(m.verifications, vrow)
			}
		case state.Verdict:
			var d struct {
				Result         string   `json:"result"`
				ConfirmedCount int      `json:"confirmed_count"`
				Blocking       []string `json:"blocking"`
			}
			if json.Unmarshal(ev.Data, &d) == nil {
				detail := fmt.Sprintf("%d confirmed", d.ConfirmedCount)
				if len(d.Blocking) > 0 {
					detail += " · " + strings.Join(d.Blocking, " ")
				}
				verdictMap[ev.Phase] = verdictRow{Phase: ev.Phase, Result: d.Result, Detail: detail, Seq: ev.Seq}
				reviewPending = false
			}
		case state.Intervention:
			var d struct{ Type, Summary, Stage string }
			if json.Unmarshal(ev.Data, &d) == nil {
				m.intervention = &interventionRow{Type: d.Type, Summary: d.Summary, Stage: d.Stage}
			}
		case state.Decision:
			m.intervention = nil
		case state.ReviewPending:
			var d struct {
				Temp   float64 `json:"temp"`
				Source string  `json:"source"`
			}
			if json.Unmarshal(ev.Data, &d) == nil && d.Temp > 0 {
				m.review = d.Temp
				m.reviewSource = d.Source
				reviewPending = true
			}
		}
	}
	// Gates configured but not yet started are visible as waiting.
	for _, name := range []string{"compile", "test"} {
		if (name == "compile" && len(m.cfg.Gates.Compile) == 0) || (name == "test" && len(m.cfg.Gates.Test) == 0) {
			continue
		}
		found := false
		for _, g := range m.gates {
			if g.Name == name {
				found = true
			}
		}
		if !found {
			m.gates = append(m.gates, gateRow{Name: name, Status: "waiting", Phase: curPhase})
		}
	}
	m.reviewPending = reviewPending
	for _, v := range verdictMap {
		m.verdicts = append(m.verdicts, v)
	}
	sort.SliceStable(m.verdicts, func(i, j int) bool { return m.verdicts[i].Seq > m.verdicts[j].Seq })
	// Findings population.
	if lastReview != nil {
		for _, f := range lastReview.Findings {
			status := confirm[f.ID]
			if status == "" {
				status = "unconfirmed"
			}
			m.defects = append(m.defects, defectRow{
				ID: f.ID, Severity: f.Severity, Confidence: f.Confidence, Location: f.Location,
				Claim: f.Claim, Evidence: f.Evidence, Status: status, Seq: len(m.defects),
				History: append([]string{}, confirmHistory[f.ID]...),
			})
		}
	}
	// Synthesized gate defects.
	n := 0
	for name := range gateFail {
		n++
		m.defects = append(m.defects, defectRow{
			ID: fmt.Sprintf("G%d", n), Severity: findings.SeverityBlocker, Confidence: "high",
			Location: name, Claim: "gate " + name + " failed: " + firstErrorLine(gateOutput[name]), Evidence: firstLines(gateOutput[name], 40), Status: "failed", IsGate: true, Seq: 1000 + n,
		})
	}
	sort.SliceStable(m.defects, func(i, j int) bool {
		a, b := m.defects[i], m.defects[j]
		ra, rb := severityRank(a.Severity), severityRank(b.Severity)
		if ra != rb {
			return ra > rb
		}
		sa, sb := statusRank(a.Status), statusRank(b.Status)
		if sa != sb {
			return sa > sb
		}
		return a.Seq > b.Seq
	})
	for i := range m.phases {
		if m.phases[i].State == "FIX_B" {
			unresolved := 0
			for _, d := range m.defects {
				if d.Status != "resolved" {
					unresolved++
				}
			}
			m.phases[i].Sub = fmt.Sprintf("fix %d · %d unresolved", m.phases[i].Attempts+1, unresolved)
		}
	}
	if m.defectCursor >= len(m.defects) {
		m.defectCursor = max(0, len(m.defects)-1)
	}
	m.loadPendingPhases()
	if !m.currentTabDirty() {
		for i := range m.phases {
			m.phases[i].Dirty = false
		}
	}
	if len(m.phases) == 0 {
		m.phaseCursor = 0
	} else if m.phaseCursor >= len(m.phases) {
		m.phaseCursor = len(m.phases) - 1
	}
	if !m.phasePinned || m.focus != focusPhases {
		m.phaseScroll = windowStart(m.phaseCursor, len(m.phases), 8)
	}
	if !m.defectPinned || m.focus != focusDefects {
		m.defectScroll = max(0, len(m.defects)-8)
	}
	m.gatesScroll = max(0, len(m.gates)-6)
	m.verdictScroll = 0
	if m.derived.SprintEnd && !m.compactSet {
		m.compactStream = true
	}
	if _, err := os.Stat(filepath.Join(m.outDir, fmt.Sprintf("sprint_%d", m.sprint), "decision.json")); err == nil {
		// A queued answer is still an open intervention for display purposes.
	}
}

func stageSub(to, kind string) string {
	switch to {
	case "EXECUTING":
		return "implementing"
	case "GATE_SOFT":
		return "gates"
	case "REVIEWING":
		return "reviewing"
	case "FIX_B":
		return "fix cycle"
	case "CONFIRMING":
		return "confirming"
	case "NEXT_PHASE":
		return "passed"
	default:
		return strings.ToLower(to)
	}
}

func (m *Model) upsertGate(g gateRow) {
	for i := range m.gates {
		if m.gates[i].Name == g.Name {
			if g.Status == "passed" || g.Status == "failed" {
				entry := g.StatusGlyph()
				if g.Duration > 0 {
					entry += fmt.Sprintf(" %dms", g.Duration)
				}
				m.gates[i].History = append(m.gates[i].History, entry)
				if len(m.gates[i].History) > 5 {
					m.gates[i].History = m.gates[i].History[len(m.gates[i].History)-5:]
				}
			}
			m.gates[i].Status = g.Status
			m.gates[i].Duration = g.Duration
			m.gates[i].Phase = g.Phase
			return
		}
	}
	m.gates = append(m.gates, g)
}

func (g gateRow) StatusGlyph() string {
	switch g.Status {
	case "passed":
		return "✓"
	case "failed":
		return "✗"
	case "running":
		return "⏱"
	default:
		return "○"
	}
}

func defectSeverityStyle(s findings.Severity) lipgloss.Style {
	if s == findings.SeverityBlocker || s == findings.SeverityMajor {
		return badStyle
	}
	return warnStyle
}

func defectStatusStyle(status string) lipgloss.Style {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "resolved":
		return okStyle
	case "failed", "unresolved", "regressed":
		return badStyle
	case "confirmed":
		return warnStyle
	default:
		return dimStyle
	}
}

func severityRank(s findings.Severity) int {
	switch s {
	case findings.SeverityBlocker:
		return 3
	case findings.SeverityMajor:
		return 2
	default:
		return 1
	}
}

func statusRank(s string) int {
	switch s {
	case "confirmed":
		return 4
	case "unresolved", "regressed":
		return 3
	case "unconfirmed":
		return 2
	case "resolved":
		return 1
	default:
		return 0
	}
}

func firstErrorLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		l := strings.TrimSpace(line)
		if l == "" {
			continue
		}
		if strings.Contains(l, "error") || strings.Contains(l, "FAIL") || strings.Contains(l, "e: ") {
			return truncate(l, 120)
		}
	}
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			return truncate(strings.TrimSpace(line), 120)
		}
	}
	return ""
}

func (m *Model) loadPendingPhases() {
	re := regexp.MustCompile(fmt.Sprintf(`^sprint_%d_phase_([0-9]+)\.md$`, m.sprint))
	seen := map[int]bool{}
	for _, p := range m.phases {
		seen[p.Phase] = true
	}
	entries, err := os.ReadDir(m.planDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		mt := re.FindStringSubmatch(e.Name())
		if mt == nil {
			continue
		}
		var phase int
		fmt.Sscanf(mt[1], "%d", &phase)
		if seen[phase] {
			continue
		}
		sub := "not started"
		if blob, err := os.ReadFile(filepath.Join(m.planDir, e.Name())); err == nil {
			if man, err := planning.ParseManifestText(string(blob)); err == nil && len(man.DependsOn) > 0 {
				sub = "deps: " + strings.Join(man.DependsOn, ",")
			}
		}
		m.phases = append(m.phases, phaseRow{Phase: phase, State: "pending", Sub: sub})
	}
}

func (m *Model) View() string {
	w, h := m.width, m.height
	if w <= 0 {
		w = 120
	}
	if h <= 0 {
		h = 40
	}
	if h < 20 {
		return "terminal too small: need at least 20 rows\n"
	}
	header := m.headerView(w)
	if m.overlay != "" || m.showHelp {
		if m.overlay == "steer" {
			return header + m.steerView(w, h) + m.footerView(w)
		}
		return header + m.overlayView(w, h) + m.footerView(w)
	}
	bodyH := h - 4
	gridH := bodyH * 60 / 100
	if gridH < 6 {
		gridH = 6
	}
	streamH := bodyH - gridH
	if streamH < 3 {
		streamH = 3
		gridH = bodyH - streamH
	}
	leftW := w * 2 / 3
	rightW := w - leftW
	leftPhasesH := gridH * 65 / 100
	if leftPhasesH < 3 {
		leftPhasesH = 3
	}
	leftGatesH := gridH - leftPhasesH
	if leftGatesH < 3 {
		leftGatesH = 3
		leftPhasesH = gridH - leftGatesH
	}
	rightDefH := gridH * 45 / 100
	rightVerifH := gridH * 25 / 100
	rightIntH := gridH * 15 / 100
	rightVerdH := gridH - rightDefH - rightVerifH - rightIntH
	for rightDefH < 3 || rightVerifH < 3 || rightIntH < 3 || rightVerdH < 3 {
		// Steal from the largest box until every pane fits its minimum.
		biggest := rightDefH
		which := 0
		if rightVerifH > biggest {
			biggest, which = rightVerifH, 1
		}
		if rightIntH > biggest {
			biggest, which = rightIntH, 2
		}
		if rightVerdH > biggest {
			biggest, which = rightVerdH, 3
		}
		if biggest <= 3 || gridH < 12 {
			break
		}
		switch which {
		case 0:
			rightDefH--
		case 1:
			rightVerifH--
		case 2:
			rightIntH--
		case 3:
			rightVerdH--
		}
		switch {
		case rightDefH < 3:
			rightDefH = 3
		case rightVerifH < 3:
			rightVerifH = 3
		case rightIntH < 3:
			rightIntH = 3
		case rightVerdH < 3:
			rightVerdH = 3
		}
	}
	gatesBody := m.gatesBody(leftW-2, leftGatesH-2)
	gatesTitle := "gates · current phase"
	if m.gateAnim != nil {
		gatesBody = m.gateAnimBody(leftW-2, leftGatesH-2)
		gatesTitle = "gates · opening"
	}
	left := lipgloss.JoinVertical(lipgloss.Left,
		m.box(m.phaseTitle(), m.phasesBody(leftW-2, leftPhasesH-2), leftW, leftPhasesH, m.focus == focusPhases),
		m.box(gatesTitle, gatesBody, leftW, leftGatesH, false),
	)
	right := lipgloss.JoinVertical(lipgloss.Left,
		m.box(m.defectTitle(), m.defectsBody(rightW-2, rightDefH-2), rightW, rightDefH, m.focus == focusDefects),
		m.box("verifications", m.verificationsBody(rightW-2, rightVerifH-2), rightW, rightVerifH, m.focus == focusVerifications),
		m.box("intervention", m.interventionBody(rightW-2, rightIntH-2), rightW, rightIntH, m.focus == focusIntervention),
		m.box("verdict history", m.verdictsBody(rightW-2, rightVerdH-2), rightW, rightVerdH, false),
	)
	grid := lipgloss.JoinHorizontal(lipgloss.Top, left, right)
	stream := m.box(m.streamTitle(), m.streamBody(w-2, streamH-2), w, streamH, m.focus == focusStream)
	return header + m.tabsView(w) + grid + stream + m.footerView(w)
}

func (m *Model) box(title, body string, w, h int, focused bool) string {
	if w < 8 {
		w = 8
	}
	if h < 3 {
		h = 3
	}
	titleRendered := panelTitleStyle.Render(title)
	border := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("240")).
		Padding(0, 1).
		Width(w - 4)
	if focused {
		border = border.BorderForeground(lipgloss.Color("81"))
		titleRendered = focusStyle.Render("› " + title)
	}
	lines := clipLines(body, max(1, h-3), w-4)
	return fitBlock(border.Render(titleRendered+"\n"+lines), w, h)
}

func fitBlock(s string, w, h int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > h {
		lines = lines[:h]
	}
	for len(lines) < h {
		lines = append(lines, strings.Repeat(" ", max(0, w)))
	}
	for i := range lines {
		lines[i] = truncateWidth(lines[i], w)
	}
	return strings.Join(lines, "\n")
}

func clipLines(body string, height, width int) string {
	if height < 1 {
		height = 1
	}
	raw := strings.Split(body, "\n")
	if len(raw) == 0 {
		raw = []string{""}
	}
	if len(raw) > height {
		raw = raw[:height]
	}
	for i := range raw {
		raw[i] = truncateWidth(raw[i], width)
	}
	for len(raw) < height {
		raw = append(raw, "")
	}
	return strings.Join(raw, "\n")
}

func (m *Model) headerView(w int) string {
	state := fmt.Sprintf("sprint_%d phase_%d %s · attempts %d/%d", m.sprint, m.derived.Phase, orDash(m.derived.Stage), m.derived.Attempts, m.cfg.Pipeline.MaxGateAttempts)
	line1 := titleStyle.Render(" THE 10TH GATE ") + " " + dimStyle.Render("read-only") + "  " + subtitleStyle.Render(state)
	passed, failed := 0, 0
	for _, v := range m.verdicts {
		if v.Result == "PASSED" {
			passed++
		} else if v.Result != "" {
			failed++
		}
	}
	line2 := dimStyle.Render(fmt.Sprintf("events %d · verdicts %d passed / %d failed · review temp %.2f %s", m.derived.Events, passed, failed, m.review, m.tempLabel()))
	return truncateWidth(line1, w) + "\n" + truncateWidth(line2, w) + "\n"
}

func (m *Model) currentTabDirty() bool {
	id := fmt.Sprintf("sprint_%d", m.sprint)
	for _, t := range m.tabs {
		if t.ID == id {
			return t.Dirty
		}
	}
	return false
}

func (m *Model) tempLabel() string {
	switch m.reviewSource {
	case "schedule":
		if len(m.cfg.Review.DetectionTempSchedule) > 0 {
			parts := make([]string, 0, len(m.cfg.Review.DetectionTempSchedule))
			for _, v := range m.cfg.Review.DetectionTempSchedule {
				parts = append(parts, fmt.Sprintf("%.2f", v))
			}
			return "(sched " + strings.Join(parts, "→") + ")"
		}
		return "(schedule)"
	case "cli", "live":
		return "(override)"
	default:
		return "(default)"
	}
}

func (m *Model) tabsView(w int) string {
	if len(m.tabs) == 0 {
		return dimStyle.Render("no sprint files") + "\n"
	}
	var parts []string
	for _, t := range m.tabs {
		label := t.ID
		switch {
		case t.Dirty:
			label += " ▲dirty"
		case t.Intervention:
			label += " ●"
		case t.Complete:
			label += " ✓"
		case t.Running:
			label += " …"
		}
		style := dimStyle
		if t.ID == fmt.Sprintf("sprint_%d", m.sprint) {
			style = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(lipgloss.Color("62")).Padding(0, 1)
		}
		parts = append(parts, style.Render("[ "+label+" ]"))
	}
	return truncateWidth(strings.Join(parts, " "), w) + "\n"
}

func (m *Model) phaseTitle() string {
	if len(m.phases) == 0 {
		return "phases"
	}
	if len(m.phases) > 1 {
		return fmt.Sprintf("phases  %d/%d", m.phaseCursor+1, len(m.phases))
	}
	return "phases"
}

func (m *Model) defectTitle() string {
	if len(m.defects) > 1 {
		return fmt.Sprintf("defects [j/k]  %d/%d", m.defectCursor+1, len(m.defects))
	}
	return "defects [j/k]"
}

const gateAnimFrames = 12

func (m *Model) advanceGateAnim() {
	if m.gateAnim == nil {
		return
	}
	m.gateAnim.Frame++
	if m.gateAnim.Frame >= gateAnimFrames {
		m.gateAnim = nil
	}
}

func (m *Model) gateAnimBody(w, h int) string {
	if m.gateAnim == nil {
		return ""
	}
	f := m.gateAnim.Frame
	name := truncate(m.gateAnim.Name, max(10, w-16))
	var lines []string
	if f < 3 {
		lines = []string{
			"",
			"        ╭──────────────╮",
			"        │   " + name + "   │",
			"        ╰──────────────╯",
			"",
			dimStyle.Render("       the gate is opening"),
		}
	} else if f < 9 {
		gap := strings.Repeat(" ", (f-2)*2)
		lines = []string{
			"",
			"   ╭──────╮" + gap + "╭──────╮",
			"   │      │" + gap + "│      │",
			"   │ " + name + " │" + gap + "│      │",
			"   │      │" + gap + "│      │",
			"   ╰──────╯" + gap + "╰──────╯",
			"",
		}
	} else {
		lines = []string{
			"",
			okStyle.Render("        ╔══════════════════╗"),
			okStyle.Render("        ║   GATE  PASSED   ║"),
			okStyle.Render("        ║   " + name + "   ║"),
			okStyle.Render("        ╚══════════════════╝"),
			"",
			dimStyle.Render("        the way is open"),
		}
	}
	return strings.Join(lines, "\n")
}

func (m *Model) phasesBody(w, h int) string {
	rows := m.phases
	if len(rows) == 0 {
		return dimStyle.Render("no phases yet")
	}
	start := m.phaseScroll
	if start > len(rows)-1 {
		start = max(0, len(rows)-1)
	}
	var b strings.Builder
	for i := start; i < len(rows) && i < start+h; i++ {
		p := rows[i]
		glyph := phaseGlyph(p)
		marker := "  "
		if i == m.phaseCursor {
			marker = warnStyle.Render("› ")
		}
		sub := p.Sub
		if sub == "" {
			sub = strings.ToLower(p.State)
		}
		line := fmt.Sprintf("%s%s phase_%d  %s · %s", marker, glyph, p.Phase, p.State, sub)
		if p.Dirty {
			line += "  ▲"
		}
		b.WriteString(truncateWidth(line, w) + "\n")
	}
	b.WriteString(dimStyle.Render("enter: plan"))
	return strings.TrimRight(b.String(), "\n")
}

func phaseGlyph(p phaseRow) string {
	if p.Done {
		if p.Passed {
			return okStyle.Render("✓")
		}
		return badStyle.Render("✗")
	}
	switch p.State {
	case "EXECUTING":
		return warnStyle.Render("▶")
	case "GATE_SOFT":
		return warnStyle.Render("⚙")
	case "FIX_B":
		return warnStyle.Render("✎")
	case "REVIEWING", "CONFIRMING":
		return warnStyle.Render("⚙")
	case "pending":
		return dimStyle.Render("○")
	default:
		return dimStyle.Render("○")
	}
}

func (m *Model) gatesBody(w, h int) string {
	if len(m.gates) == 0 {
		return dimStyle.Render("no gate results for this phase")
	}
	var b strings.Builder
	start := m.gatesScroll
	if start > len(m.gates)-1 {
		start = max(0, len(m.gates)-1)
	}
	for _, g := range m.gates[start:] {
		status := g.Status
		if g.Status == "passed" || g.Status == "failed" {
			status = fmt.Sprintf("%s %dms", g.Status, g.Duration)
		}
		b.WriteString(truncateWidth(fmt.Sprintf("%s %-10s %s", g.StatusGlyph(), g.Name, status), w) + "\n")
		if len(g.History) > 0 {
			b.WriteString(dimStyle.Render("   history: "+strings.Join(g.History, " ")) + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m *Model) defectsBody(w, h int) string {
	if len(m.defects) == 0 {
		return dimStyle.Render("no defects")
	}
	visible := max(1, h-2)
	start := m.defectScroll
	if m.defectCursor < start {
		start = m.defectCursor
	}
	if m.defectCursor >= start+visible {
		start = m.defectCursor - visible + 1
	}
	if start < 0 {
		start = 0
	}
	if start > len(m.defects)-1 {
		start = max(0, len(m.defects)-1)
	}
	var b strings.Builder
	for i := start; i < len(m.defects) && i < start+visible; i++ {
		d := m.defects[i]
		sev := strings.ToUpper(string(d.Severity))
		style := defectSeverityStyle(d.Severity)
		marker := "  "
		if i == m.defectCursor {
			marker = "▸ "
		}
		status := ""
		if d.Status == "resolved" {
			status = " ✓"
		}
		plain := fmt.Sprintf("%s%s %-7s %s %s%s", marker, d.ID, sev, d.Location, truncate(d.Claim, max(8, w-34)), status)
		line := style.Render(truncate(plain, max(10, w-8)))
		b.WriteString(line + "\n")
	}
	blockers, majors, minors := 0, 0, 0
	for _, d := range m.defects {
		switch d.Severity {
		case findings.SeverityBlocker:
			blockers++
		case findings.SeverityMajor:
			majors++
		default:
			minors++
		}
	}
	b.WriteString(dimStyle.Render(fmt.Sprintf("B%d M%d m%d · enter details", blockers, majors, minors)))
	return strings.TrimRight(b.String(), "\n")
}

func (m *Model) interventionBody(w, h int) string {
	if m.intervention == nil {
		return dimStyle.Render("none — the phase is moving or clean")
	}
	body := badStyle.Render(m.intervention.Type)
	if m.intervention.Stage != "" {
		body += dimStyle.Render(" · " + m.intervention.Stage)
	}
	body += "\n" + wrap(m.intervention.Summary, max(20, w))
	if m.interventionOpen() {
		body += "\n" + warnStyle.Render("y retry · n abort · u accept")
	}
	lines := strings.Split(body, "\n")
	start := m.interventionScroll
	if start > len(lines)-1 {
		start = max(0, len(lines)-1)
	}
	return strings.Join(lines[start:], "\n")
}

// verifLineCount is the number of rendered lines in the verifications panel
// (one header line per pass, one line per confirmed finding).
func (m *Model) verifLineCount() int {
	n := 0
	for _, v := range m.verifications {
		n += 1 + len(v.Lines)
	}
	if n == 0 {
		n = 1
	}
	return n
}

func (m *Model) verificationsBody(w, h int) string {
	if len(m.verifications) == 0 {
		return dimStyle.Render("no confirmation passes yet (fix cycles verify here)")
	}
	var b strings.Builder
	for _, v := range m.verifications {
		verdict := okStyle.Render("PASSED")
		if v.Verdict != "PASSED" {
			verdict = badStyle.Render(v.Verdict)
		}
		b.WriteString(fmt.Sprintf("phase %d · pass %d → %s", v.Phase, v.Pass, verdict))
		if v.New > 0 {
			b.WriteString(warnStyle.Render(fmt.Sprintf(" · +%d new", v.New)))
		}
		b.WriteString("\n")
		for _, line := range v.Lines {
			parts := strings.SplitN(line, " ", 2)
			status := ""
			if len(parts) == 2 {
				status = parts[1]
			}
			b.WriteString("  " + parts[0] + " " + defectStatusStyle(status).Render(status) + "\n")
		}
	}
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	start := m.verifScroll
	if start > len(lines)-1 {
		start = max(0, len(lines)-1)
	}
	return strings.Join(lines[start:], "\n")
}

func (m *Model) verdictsBody(w, h int) string {
	if len(m.verdicts) == 0 {
		return dimStyle.Render("no verdicts yet")
	}
	var b strings.Builder
	hasLive := false
	for _, v := range m.verdicts {
		if v.Phase == m.derived.Phase {
			hasLive = true
		}
	}
	if m.derived.Phase > 0 && !hasLive && !m.derived.PhaseDone {
		b.WriteString(truncateWidth(fmt.Sprintf("ph_%d — · %s", m.derived.Phase, strings.ToLower(m.derived.Stage)), w) + "\n")
	}
	start := m.verdictScroll
	if start > len(m.verdicts)-1 {
		start = max(0, len(m.verdicts)-1)
	}
	for i := len(m.verdicts) - 1; i >= start; i-- {
		v := m.verdicts[i]
		style := badStyle
		if v.Result == "PASSED" {
			style = okStyle
		}
		b.WriteString(truncateWidth(fmt.Sprintf("ph_%d %s · %s", v.Phase, style.Render(v.Result), v.Detail), w) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m *Model) streamTitle() string {
	mode := "verbose"
	if m.compactStream {
		mode = "compact"
	}
	follow := "follow off"
	if m.followStream {
		follow = "follow on"
	}
	pos := ""
	if !m.followStream && len(m.events) > 0 {
		pos = fmt.Sprintf(" · %d/%d", m.streamOffset+1, len(m.events))
	}
	return fmt.Sprintf("event stream · %s · %s%s", mode, follow, pos)
}

func (m *Model) streamBody(w, h int) string {
	limit := max(1, h)
	events := m.visibleEvents()
	start := 0
	if m.followStream {
		if len(events) > limit {
			start = len(events) - limit
		}
	} else {
		start = m.streamOffset
		if start > len(events)-1 {
			start = max(0, len(events)-1)
		}
	}
	var b strings.Builder
	lastRole := ""
	count := 0
	for i := start; i < len(events) && count < limit; i++ {
		ev := events[i]
		role := roleForEvent(ev)
		if role != lastRole {
			sameReviewer := strings.HasPrefix(role, "rev") && strings.HasPrefix(lastRole, "rev")
			if lastRole != "" && !sameReviewer {
				b.WriteString(dimStyle.Render("├─ handoff: "+lastRole+" → "+role+" ──") + "\n")
				count++
				if count >= limit {
					break
				}
			}
			lastRole = role
		}
		summary := eventSummary(ev)
		if strings.TrimSpace(summary) == "" {
			continue
		}
		line := m.streamRow(ev, role, w)
		b.WriteString(truncateWidth(line, w) + "\n")
		count++
	}
	if count == 0 {
		return dimStyle.Render("no events")
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m *Model) visibleEvents() []state.Event {
	if !m.compactStream {
		return m.events
	}
	var out []state.Event
	for _, ev := range m.events {
		switch ev.Type {
		case state.Findings:
			var d struct {
				Kind string `json:"kind"`
			}
			if json.Unmarshal(ev.Data, &d) == nil && (d.Kind == "malformed" || d.Kind == "schema_fallback" || d.Kind == "deduped") {
				continue
			}
			out = append(out, ev)
		case state.Message, state.Verdict, state.GateResult, state.Intervention, state.PhaseStart, state.PhaseEnd, state.SprintStart, state.SprintEnd, state.Stage, state.ReviewPending, state.Steer:
			out = append(out, ev)
		case state.ScopeCheck, state.FixPlan, state.Confirmation, state.Metrics, state.GotchaCaptured, state.Decision:
			// Rare and high-signal: keep them even in compact mode.
			out = append(out, ev)
		}
	}
	return out
}

func (m *Model) streamRow(ev state.Event, role string, w int) string {
	ts := ev.TS.Format("15:04:05")
	if m.elapsedTime {
		ts = "T+" + ev.TS.Sub(firstEventTime(m.events)).Truncate(time.Second).String()
	}
	body := eventSummary(ev)
	line := fmt.Sprintf("%s │ %-5s %s", dimStyle.Render(ts), roleStyle(role).Render(role), truncate(body, max(10, w-20)))
	if emphatic(ev) {
		line = lipgloss.NewStyle().Bold(true).Render(line)
	}
	return line
}

func firstEventTime(events []state.Event) time.Time {
	if len(events) == 0 {
		return time.Now()
	}
	return events[0].TS
}

func roleForEvent(ev state.Event) string {
	if ev.Role == "reviewer" {
		if ev.Type == state.Findings {
			var d struct {
				Kind string `json:"kind"`
			}
			if json.Unmarshal(ev.Data, &d) == nil {
				switch d.Kind {
				case "candidate", "candidate_union":
					return "rev_d"
				case "confirmed", "confirmation":
					return "rev_a"
				}
			}
		}
	}
	return shortRole(ev.Role)
}

func shortRole(role string) string {
	switch role {
	case "executor":
		return "exec"
	case "reviewer":
		return "rev"
	case "builder_a":
		return "plan"
	case "builder_b":
		return "fix"
	case "architect":
		return "arch"
	case "planner":
		return "arch"
	case "gate":
		return "gate"
	case "":
		return "sys"
	default:
		return truncate(role, 5)
	}
}

func roleStyle(role string) lipgloss.Style {
	switch role {
	case "exec":
		return lipgloss.NewStyle().Foreground(lipgloss.Color("81"))
	case "rev":
		return lipgloss.NewStyle().Foreground(lipgloss.Color("177"))
	case "b_a", "b_b":
		return lipgloss.NewStyle().Foreground(lipgloss.Color("222"))
	case "plt":
		return lipgloss.NewStyle().Foreground(lipgloss.Color("117"))
	default:
		return dimStyle
	}
}

func eventSummary(ev state.Event) string {
	var m map[string]any
	_ = json.Unmarshal(ev.Data, &m)
	str := func(k string) string {
		if v, ok := m[k].(string); ok {
			return v
		}
		return ""
	}
	num := func(k string) int {
		if v, ok := m[k].(float64); ok {
			return int(v)
		}
		return 0
	}
	strSlice := func(k string) []string {
		raw, ok := m[k].([]any)
		if !ok {
			return nil
		}
		out := make([]string, 0, len(raw))
		for _, v := range raw {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	switch ev.Type {
	case state.Message:
		return summarizeMessage(str("content"))
	case state.ToolCall:
		return "tool " + str("tool") + " " + firstArg(m)
	case state.ToolResult:
		if ok, _ := m["ok"].(bool); ok {
			return "tool ok"
		}
		return "tool failed: " + str("error")
	case state.LLMStart:
		return "model " + str("model")
	case state.LLMEnd:
		return fmt.Sprintf("model done %dms", num("duration_ms"))
	case state.GateResult:
		if ok, _ := m["passed"].(bool); ok {
			return fmt.Sprintf("gate %s passed %dms", str("name"), num("duration_ms"))
		}
		return fmt.Sprintf("gate %s FAILED", str("name"))
	case state.Stage:
		return str("from") + " → " + str("to")
	case state.Verdict:
		return "verdict " + str("result")
	case state.Findings:
		kind := str("kind")
		if kind == "malformed" || kind == "schema_fallback" || kind == "deduped" {
			return kind
		}
		return fmt.Sprintf("%s: %d finding(s)", kind, num("count"))
	case state.Intervention:
		return str("type") + ": " + str("summary")
	case state.Steer:
		return "human steer: " + str("message")
	case state.Decision:
		return "human decision " + str("decision") + " on " + str("intervention")
	case state.ScopeCheck:
		if ok, _ := m["passed"].(bool); ok {
			return "scope check ok"
		}
		return "SCOPE VIOLATION: " + strings.Join(strSlice("violations"), ", ")
	case state.FixPlan:
		return fmt.Sprintf("fix plan attempt %d (%d findings)", num("attempt"), len(strSlice("findings")))
	case state.Confirmation:
		return "confirmation " + str("verdict")
	case state.Metrics:
		return fmt.Sprintf("metrics: fix_cycles=%d reviews=%d degenerate=%d total=%dms",
			num("fix_cycles"), num("detection_passes"), num("degenerate_empty"), num("total_ms"))
	case state.GotchaCaptured:
		return fmt.Sprintf("gotcha #%d captured", num("gotcha_id"))
	case state.PhaseStart:
		return fmt.Sprintf("phase %d start", ev.Phase)
	case state.PhaseEnd:
		return fmt.Sprintf("phase %d end", ev.Phase)
	case state.SprintStart:
		return "sprint start"
	case state.SprintEnd:
		return "sprint end"
	case state.ReviewPending:
		return fmt.Sprintf("review temp %.2f (%s)", floatVal(m["temp"]), str("source"))
	case state.TurnStart, state.TurnEnd:
		return fmt.Sprintf("%s turn %d", ev.Type, num("turn"))
	default:
		return string(ev.Type) + " " + oneLine(string(ev.Data))
	}
}

func firstArg(m map[string]any) string {
	if a, ok := m["args"].(map[string]any); ok {
		if p, ok := a["path"].(string); ok {
			return p
		}
		if p, ok := a["program"].(string); ok {
			return p
		}
	}
	return ""
}

func summarizeMessage(content string) string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return ""
	}
	if !strings.HasPrefix(trimmed, "{") {
		if strings.Contains(trimmed, "\"findings\"") || strings.Contains(trimmed, "\"confirmations\"") {
			return "review payload (unparsed)"
		}
		return oneLine(trimmed)
	}
	var obj map[string]any
	dec := json.NewDecoder(strings.NewReader(trimmed))
	if dec.Decode(&obj) != nil {
		if strings.Contains(trimmed, "\"areas_reviewed\"") || strings.Contains(trimmed, "\"findings\"") {
			if n := strings.Count(trimmed, "\"claim\""); n > 0 {
				return fmt.Sprintf("review: %d finding(s)", n)
			}
			return "review: payload"
		}
		return oneLine(trimmed)
	}
	if raw, ok := obj["findings"].([]any); ok {
		n := len(raw)
		if n == 0 {
			return "review: no findings"
		}
		out := fmt.Sprintf("review: %d finding(s)", n)
		if f, ok := raw[0].(map[string]any); ok {
			if claim, ok := f["claim"].(string); ok {
				out += " · " + truncate(claim, 70)
			}
		}
		return out
	}
	if raw, ok := obj["confirmations"].([]any); ok {
		return fmt.Sprintf("confirmation: %d checked", len(raw))
	}
	return oneLine(trimmed)
}

func (m *Model) footerView(w int) string {
	keys := ""
	switch m.focus {
	case focusPhases:
		keys = "j/k phases · enter plan · tab focus"
	case focusDefects:
		keys = "j/k defects · enter details · tab focus"
	case focusIntervention:
		keys = "y retry · n abort · u accept · tab focus"
	case focusStream:
		keys = "j/k scroll · f follow · h compact · e time · p/n phase · </> top/tail · tab focus"
	}
	keys += " · i steer · x pause · [ ] sprint · G graph · ? help · q quit"
	if m.reviewPending && m.focus != focusIntervention {
		keys += " · t temp"
	}
	if m.intervention != nil && m.focus != focusIntervention {
		keys += " · y retry n abort u accept (focus intervention)"
	}
	left := dimStyle.Render(truncateWidth(keys, w-24))
	right := dimStyle.Render(fmt.Sprintf("temp %.2f %s", m.review, m.tempLabel()))
	return left + "  " + right + "\n"
}

func windowStart(cursor, n, h int) int {
	if n <= h {
		return 0
	}
	start := cursor - h/2
	if start < 0 {
		start = 0
	}
	if start > n-h {
		start = n - h
	}
	return start
}

func (m *Model) nextFocus() focusPane {
	if m.focus == focusPhases {
		m.phasePinned = false
	}
	if m.focus == focusDefects {
		m.defectPinned = false
	}
	next := (m.focus + 1) % 5
	if next == focusIntervention && m.intervention == nil {
		next = focusStream
	}
	return next
}

func (m *Model) moveFocused(delta int) {
	switch m.focus {
	case focusPhases:
		m.phaseCursor += delta
		if m.phaseCursor < 0 {
			m.phaseCursor = 0
		}
		if m.phaseCursor >= len(m.phases) {
			m.phaseCursor = max(0, len(m.phases)-1)
		}
	case focusDefects:
		m.defectCursor += delta
		if m.defectCursor < 0 {
			m.defectCursor = 0
		}
		for i := range m.phases {
			if m.phases[i].State == "FIX_B" {
				unresolved := 0
				for _, d := range m.defects {
					if d.Status != "resolved" {
						unresolved++
					}
				}
				m.phases[i].Sub = fmt.Sprintf("fix %d · %d unresolved", m.phases[i].Attempts+1, unresolved)
			}
		}
		if m.defectCursor >= len(m.defects) {
			m.defectCursor = max(0, len(m.defects)-1)
		}
	case focusVerifications:
		m.verifScroll += delta
		if m.verifScroll < 0 {
			m.verifScroll = 0
		}
		if maxLines := m.verifLineCount(); m.verifScroll > maxLines-1 {
			m.verifScroll = max(0, maxLines-1)
		}
	case focusStream:
		m.followStream = false
		m.streamOffset += delta
		if m.streamOffset < 0 {
			m.streamOffset = 0
		}
		if m.streamOffset > len(m.visibleEvents())-1 {
			m.streamOffset = max(0, len(m.visibleEvents())-1)
		}
	}
}

func (m *Model) scrollFocused(delta int) { m.moveFocused(delta * 3) }

func (m *Model) switchSprint(delta int) {
	if len(m.tabs) == 0 {
		return
	}
	idx := 0
	for i, t := range m.tabs {
		if t.ID == fmt.Sprintf("sprint_%d", m.sprint) {
			idx = i
			break
		}
	}
	idx = (idx + delta + len(m.tabs)) % len(m.tabs)
	fmt.Sscanf(m.tabs[idx].ID, "sprint_%d", &m.sprint)
	m.phaseCursor, m.defectCursor, m.streamOffset = 0, 0, 0
	m.compactSet = false
	m.compactStream = false
	m.refresh()
}

func (m *Model) jumpPhase(delta int) {
	if len(m.phaseBoundaries) == 0 {
		return
	}
	events := m.visibleEvents()
	curSeq := 0
	if m.streamOffset < len(events) {
		curSeq = events[m.streamOffset].Seq
	}
	if delta > 0 {
		for _, b := range m.phaseBoundaries {
			if b > curSeq {
				m.followStream = false
				m.streamOffset = eventIndexAtOrAfter(events, b)
				return
			}
		}
	} else {
		for i := len(m.phaseBoundaries) - 1; i >= 0; i-- {
			if m.phaseBoundaries[i] < curSeq {
				m.followStream = false
				m.streamOffset = eventIndexAtOrAfter(events, m.phaseBoundaries[i])
				return
			}
		}
	}
}

func eventIndexAtOrAfter(events []state.Event, seq int) int {
	for i, ev := range events {
		if ev.Seq >= seq {
			return i
		}
	}
	return max(0, len(events)-1)
}

func (m *Model) queuePause() tea.Cmd {
	dir := filepath.Join(m.outDir, fmt.Sprintf("sprint_%d", m.sprint))
	return func() tea.Msg {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return actionMsg{err: err}
		}
		if err := os.WriteFile(filepath.Join(dir, "pause"), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644); err != nil {
			return actionMsg{err: err}
		}
		return actionMsg{status: "pause requested; the pipeline stops at the next checkpoint. Resume with `tgate resume`"}
	}
}

func (m *Model) queueSteer() tea.Cmd {
	dir := filepath.Join(m.outDir, fmt.Sprintf("sprint_%d", m.sprint))
	text := strings.TrimSpace(m.steerText)
	if text == "" {
		m.status = "steer not sent: empty message"
		return nil
	}
	return func() tea.Msg {
		payload := map[string]any{"message": text, "signed_by": "tui"}
		blob, _ := json.MarshalIndent(payload, "", "  ")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return actionMsg{err: err}
		}
		if err := os.WriteFile(filepath.Join(dir, "steer.json"), append(blob, '\n'), 0o644); err != nil {
			return actionMsg{err: err}
		}
		return actionMsg{status: "steer queued; it is injected before the active role's next turn"}
	}
}

func (m *Model) steerView(w, h int) string {
	body := "Tell the active role what to change. It is injected as a HUMAN STEER\nmessage before the next model turn.\n\n"
	body += "> " + m.steerText + "█\n\n"
	body += dimStyle.Render("enter: send · esc: cancel · ctrl+u: clear")
	return m.box("steer the running sprint", body, w, max(8, h-4), true)
}

func (m *Model) openPlan() {
	if m.phaseCursor >= len(m.phases) {
		return
	}
	p := m.phases[m.phaseCursor]
	path := filepath.Join(m.planDir, fmt.Sprintf("sprint_%d_phase_%d.md", m.sprint, p.Phase))
	blob, err := os.ReadFile(path)
	if err != nil {
		path = filepath.Join(m.planDir, fmt.Sprintf("sprint_%d.md", m.sprint))
		blob, err = os.ReadFile(path)
	}
	title := fmt.Sprintf("plan · phase_%d", p.Phase)
	if err != nil {
		m.overlay = "plan"
		m.overlayTitle = title
		m.overlayLines = []string{"no plan file for this phase"}
		m.overlayScroll = 0
		return
	}
	raw := strings.Split(strings.ReplaceAll(string(blob), "\t", "    "), "\n")
	var lines []string
	lines = append(lines, "binding: paths / create / modify / depends_on / exit_criteria", "")
	inBlock := false
	for _, line := range raw {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```tgate:plan") {
			inBlock = true
			continue
		}
		if inBlock && strings.HasPrefix(trim, "```") {
			inBlock = false
			lines = append(lines, "", "advisory: prose", "")
			continue
		}
		if inBlock {
			lines = append(lines, "  "+line)
		} else {
			lines = append(lines, line)
		}
	}
	m.overlay = "plan"
	m.overlayTitle = title
	m.overlayLines = lines
	m.overlayScroll = 0
}

func (m *Model) openDefect() {
	for i := range m.phases {
		if m.phases[i].State == "FIX_B" {
			unresolved := 0
			for _, d := range m.defects {
				if d.Status != "resolved" {
					unresolved++
				}
			}
			m.phases[i].Sub = fmt.Sprintf("fix %d · %d unresolved", m.phases[i].Attempts+1, unresolved)
		}
	}
	if m.defectCursor >= len(m.defects) {
		return
	}
	d := m.defects[m.defectCursor]
	sev := defectSeverityStyle(d.Severity).Render(strings.ToUpper(string(d.Severity)))
	lines := []string{
		fmt.Sprintf("%s  %s  %s", d.ID, sev, dimStyle.Render(string(d.Confidence))),
		"location: " + d.Location,
		"status:   " + defectStatusStyle(d.Status).Render(d.Status),
		"",
		"claim:",
	}
	lines = append(lines, strings.Split(wrap(d.Claim, 96), "\n")...)
	lines = append(lines, "", "evidence:")
	if d.IsGate {
		lines = append(lines, strings.Split(d.Evidence, "\n")...)
	} else {
		lines = append(lines, strings.Split(wrap(d.Evidence, 96), "\n")...)
	}
	if len(d.History) > 0 {
		lines = append(lines, "", "confirmation:")
		for _, h := range d.History {
			status := ""
			if i := strings.LastIndex(h, ": "); i >= 0 {
				status = strings.TrimSpace(h[i+2:])
			}
			lines = append(lines, defectStatusStyle(status).Render(h))
		}
	}
	m.overlay = "defect"
	m.overlayTitle = "defect " + d.ID
	m.overlayLines = lines
	m.overlayScroll = 0
}

func (m *Model) openGraph() {
	m.graphOrder = nil
	m.overlayIndex = 0
	if m.graph != nil {
		m.graphOrder = topoSprints(m.graph)
		for i, id := range m.graphOrder {
			if id == fmt.Sprintf("sprint_%d", m.sprint) {
				m.overlayIndex = i
			}
		}
	}
	m.overlay = "graph"
	m.overlayTitle = "sprint graph"
	m.rebuildGraphOverlay()
	m.overlayScroll = 0
}

func (m *Model) moveGraph(delta int) {
	if len(m.graphOrder) == 0 {
		return
	}
	m.overlayIndex += delta
	if m.overlayIndex < 0 {
		m.overlayIndex = 0
	}
	if m.overlayIndex >= len(m.graphOrder) {
		m.overlayIndex = len(m.graphOrder) - 1
	}
	m.rebuildGraphOverlay()
}

func (m *Model) rebuildGraphOverlay() {
	var lines []string
	if m.graph == nil {
		m.overlayLines = []string{"no sprint graph"}
		return
	}
	for _, id := range m.graphOrder {
		for _, dep := range m.graph.DependsOn[id] {
			lines = append(lines, dimStyle.Render(fmt.Sprintf("%s → %s", dep, id)))
		}
	}
	if len(lines) > 0 {
		lines = append(lines, "")
	}
	for i, id := range m.graphOrder {
		mark := "○"
		if i == m.overlayIndex {
			mark = "▶"
		}
		line := fmt.Sprintf("%s %-10s deps=%v", mark, id, m.graph.DependsOn[id])
		if d, ok := m.dirty[id]; ok && d.Dirty {
			line += "  ▲ " + d.Source + ": " + d.Reason
		}
		lines = append(lines, line)
	}
	m.overlayLines = lines
}

func (m *Model) openHelp() {
	m.overlay = "help"
	m.overlayTitle = "help · the TUI renders the event log"
	m.overlayLines = []string{
		"[ ] sprint tab   tab focus   d defects   v verifications   G graph   ? help   q quit",
		"phases: j/k move · enter plan",
		"defects: j/k move · enter details",
		"verifications: j/k scroll (confirmation passes: F-id resolved/unresolved)",
		"stream: j/k scroll · f follow · h compact · e time · p/n phase · < > top/tail",
		"t review temp · y retry · n abort · u accept (intervention only)",
		"i steer the active role · x request pause",
		"",
		"data: phases ← phase_start/end + stage · gates ← gate_start/result",
		"defects ← findings + confirmation + failing gates · verdicts ← verdict",
		"verifications ← confirmation events (per-ID status + derived verdict)",
		"stream ← every event, handoff separators are frame decoration only",
		"",
		"if the log says it, it is here; if it is not in the log, it does not exist.",
	}
	m.overlayScroll = 0
}

func (m *Model) closeOverlay() {
	m.overlay = ""
	m.overlayLines = nil
	m.overlayScroll = 0
	m.showHelp = false
}

func (m *Model) overlayView(w, h int) string {
	lines := m.overlayLines
	if len(lines) == 0 {
		lines = []string{"empty"}
	}
	bodyH := h - 4
	if bodyH < 3 {
		bodyH = 3
	}
	start := m.overlayScroll
	if start > len(lines)-1 {
		start = max(0, len(lines)-1)
	}
	end := start + bodyH - 2
	if end > len(lines) {
		end = len(lines)
	}
	body := strings.Join(lines[start:end], "\n")
	return m.box(m.overlayTitle, body, w, bodyH, true) + "\n" + dimStyle.Render("j/k scroll · esc close")
}

func (m *Model) interventionOpen() bool {
	return m.intervention != nil
}

func (m *Model) queueReviewTemp() tea.Cmd {
	next := nextTemp(m.review)
	dir := filepath.Join(m.outDir, fmt.Sprintf("sprint_%d", m.sprint))
	return func() tea.Msg {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return actionMsg{err: err}
		}
		blob, _ := json.Marshal(map[string]float64{"detection_temp": next})
		if err := os.WriteFile(filepath.Join(dir, "turn_control.json"), blob, 0o644); err != nil {
			return actionMsg{err: err}
		}
		return actionMsg{status: fmt.Sprintf("queued detection_temp=%.2f for the next review_pending", next), temp: &next}
	}
}

func (m *Model) queueDecision(decision string) tea.Cmd {
	dir := filepath.Join(m.outDir, fmt.Sprintf("sprint_%d", m.sprint))
	return func() tea.Msg {
		payload := map[string]any{"decision": decision, "signed_by": "tui"}
		blob, _ := json.MarshalIndent(payload, "", "  ")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return actionMsg{err: err}
		}
		if err := os.WriteFile(filepath.Join(dir, "decision.json"), append(blob, '\n'), 0o644); err != nil {
			return actionMsg{err: err}
		}
		return actionMsg{status: "queued decision=" + decision + "; run `tgate resume` to consume it"}
	}
}

func nextTemp(cur float64) float64 {
	values := []float64{0.4, 0.8, 1.2}
	for i, v := range values {
		if v == cur {
			return values[(i+1)%len(values)]
		}
	}
	return values[0]
}

func truncateWidth(s string, n int) string {
	if n <= 0 || lipgloss.Width(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:max(0, n-1)]) + "…"
}

func truncate(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func wrap(s string, width int) string {
	words := strings.Fields(s)
	if len(words) == 0 {
		return ""
	}
	var lines []string
	var line string
	for _, word := range words {
		if line == "" {
			line = word
		} else if len(line)+1+len(word) <= width {
			line += " " + word
		} else {
			lines = append(lines, line)
			line = word
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\n", " ")), " ")
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func floatVal(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}

func emphatic(ev state.Event) bool {
	switch ev.Type {
	case state.Verdict, state.Intervention, state.PhaseStart, state.PhaseEnd, state.SprintStart, state.SprintEnd:
		return true
	}
	return false
}

func (m *Model) phaseTotal(phase int) int {
	path := filepath.Join(m.planDir, fmt.Sprintf("sprint_%d_phase_%d.md", m.sprint, phase))
	blob, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	man, err := planning.ParseManifestText(string(blob))
	if err != nil {
		return 0
	}
	return len(man.AllPaths())
}

func firstLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}
