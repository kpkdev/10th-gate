package cmd

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// wizardUI is deliberately small: the init wizard is a sequence of prompts,
// not a full-screen app. It still gets a frame, numbered steps, and a
// reviewable summary.
type wizardUI struct {
	out   io.Writer
	color bool
}

func newWizardUI(out io.Writer) *wizardUI {
	color := false
	if f, ok := out.(*os.File); ok {
		if info, err := f.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
			color = true
		}
	}
	return &wizardUI{out: out, color: color}
}

func (w *wizardUI) paint(style lipgloss.Style, s string) string {
	if !w.color {
		return s
	}
	return style.Render(s)
}

func (w *wizardUI) Banner() {
	title := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Render("THE 10TH GATE")
	sub := "rigid sprints · one gate at a time"
	body := title + "\n" + w.paint(lipgloss.NewStyle().Foreground(lipgloss.Color("245")), sub)
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("62")).
		Padding(0, 2).
		Width(58)
	fmt.Fprintln(w.out, box.Render(body))
}

func (w *wizardUI) Step(n, total int, title, hint string) {
	fmt.Fprintf(w.out, "\n%s %s\n", w.paint(lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("81")), fmt.Sprintf("%d/%d", n, total)), w.paint(lipgloss.NewStyle().Bold(true), title))
	if hint != "" {
		fmt.Fprintln(w.out, "     "+w.paint(lipgloss.NewStyle().Faint(true), hint))
	}
}

func (w *wizardUI) Ask(reader *bufio.Reader, label, def string) string {
	fmt.Fprintf(w.out, "  %s %s", w.paint(lipgloss.NewStyle().Foreground(lipgloss.Color("81")).Bold(true), "?"), label)
	if def != "" {
		fmt.Fprintf(w.out, " %s", w.paint(lipgloss.NewStyle().Faint(true), "["+def+"]"))
	}
	fmt.Fprint(w.out, " › ")
	line, _ := reader.ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" {
		return def
	}
	return line
}

func (w *wizardUI) Info(format string, args ...any) {
	fmt.Fprintf(w.out, "  %s %s\n", w.paint(lipgloss.NewStyle().Foreground(lipgloss.Color("245")), "·"), fmt.Sprintf(format, args...))
}

func (w *wizardUI) Warn(format string, args ...any) {
	fmt.Fprintf(w.out, "  %s %s\n", w.paint(lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Bold(true), "!"), fmt.Sprintf(format, args...))
}

func (w *wizardUI) Found(models []string) {
	if len(models) == 0 {
		return
	}
	w.Info("discovered %d model(s): %s", len(models), strings.Join(models, ", "))
}

func (w *wizardUI) Assignments(architect, builder, executor, reviewer string) {
	fmt.Fprintln(w.out)
	for _, row := range [][2]string{
		{"architect", architect}, {"builder", builder},
		{"executor", executor}, {"reviewer", reviewer},
	} {
		fmt.Fprintf(w.out, "  %-9s %s\n", w.paint(lipgloss.NewStyle().Faint(true), row[0]), row[1])
	}
}

func (w *wizardUI) Summary(root, stack, endpoint, spec string, gates []string, architect, builder, executor, reviewer string, temp float64) {
	fmt.Fprintln(w.out)
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("62")).
		Padding(0, 2).
		Width(64)
	var b strings.Builder
	b.WriteString(w.paint(lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("81")), "ready") + "\n")
	rows := [][2]string{
		{"project", root},
		{"stack", stack},
		{"spec", spec},
		{"default endpoint", endpoint},
		{"gates", strings.Join(gates, " · ")},
		{"architect", architect},
		{"builder", builder},
		{"executor", executor},
		{"reviewer", reviewer},
		{"detection temp", fmt.Sprintf("%.2f", temp)},
	}
	for _, row := range rows {
		fmt.Fprintf(&b, "%-15s %s\n", w.paint(lipgloss.NewStyle().Faint(true), row[0]), wizardFit(row[1], 42))
	}
	fmt.Fprintln(w.out, box.Render(strings.TrimRight(b.String(), "\n")))
}

func (w *wizardUI) Next(spec string) {
	fmt.Fprintln(w.out)
	fmt.Fprintln(w.out, w.paint(lipgloss.NewStyle().Bold(true), "next"))
	fmt.Fprintf(w.out, "  tgate plan --spec %s --sprints 1\n", spec)
	fmt.Fprintln(w.out, "  tgate run -s 1")
}

func wizardFit(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n < 2 {
		return s[:n]
	}
	return "…" + s[len(s)-(n-1):]
}

// ChooseModel shows discovered model IDs as a numbered list, with the default
// preselected, and accepts either a number or an exact ID.
func (w *wizardUI) ChooseModel(reader *bufio.Reader, label string, models []string, def string) string {
	if len(models) == 0 {
		return w.Ask(reader, label, def)
	}
	fmt.Fprintf(w.out, "  %s\n", w.paint(lipgloss.NewStyle().Faint(true), "available models"))
	for i, m := range models {
		mark := " "
		if m == def {
			mark = "›"
		}
		fmt.Fprintf(w.out, "   %s %2d. %s\n", mark, i+1, m)
	}
	raw := w.Ask(reader, label+" (number or ID)", def)
	if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= len(models) {
		return models[n-1]
	}
	return raw
}
