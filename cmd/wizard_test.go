package cmd

import (
	"bufio"
	"bytes"
	"strings"
	"testing"
)

func TestWizardBannerAndSummary(t *testing.T) {
	var out bytes.Buffer
	ui := newWizardUI(&out)
	ui.Banner()
	ui.Step(1, 5, "Endpoint", "hint")
	ui.Info("endpoint %s", "http://example")
	ui.Summary("/tmp/project", "Go", "http://example", "SPEC.md",
		[]string{"go build ./...", "go test ./..."}, "a", "b", "e", "r", 0.8)
	s := out.String()
	for _, want := range []string{"THE 10TH GATE", "1/5", "endpoint", "ready", "detection temp"} {
		if !strings.Contains(s, want) {
			t.Fatalf("wizard output missing %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "\x1b[") {
		t.Fatal("non-terminal output should not contain ANSI escapes")
	}
}

func TestWizardChooseModelByNumber(t *testing.T) {
	var out bytes.Buffer
	ui := newWizardUI(&out)
	got := ui.ChooseModel(bufio.NewReader(strings.NewReader("2\n")), "Executor model", []string{"alpha", "beta"}, "alpha")
	if got != "beta" {
		t.Fatalf("chosen model = %q", got)
	}
	if !strings.Contains(out.String(), "available models") || !strings.Contains(out.String(), "›  1. alpha") {
		t.Fatalf("picker output:\n%s", out.String())
	}
}

func TestWizardFitKeepsTail(t *testing.T) {
	if got := wizardFit("abcdefghij", 5); got != "…ghij" {
		t.Fatalf("wizardFit = %q", got)
	}
	if got := wizardFit("short", 10); got != "short" {
		t.Fatalf("wizardFit = %q", got)
	}
}
