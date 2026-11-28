package gates

import (
	"context"
	"os/exec"
	"testing"
	"time"
)

func TestRunExitCodeIsTruth(t *testing.T) {
	if _, err := exec.LookPath("true"); err != nil {
		t.Skip("needs true")
	}
	dir := t.TempDir()
	ok, err := Run(context.Background(), "compile", dir, []string{"true"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !ok.Passed || ok.ExitCode != 0 || ok.Duration <= 0 {
		t.Fatalf("true: %+v", ok)
	}
	bad, err := Run(context.Background(), "test", dir, []string{"false"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if bad.Passed || bad.ExitCode == 0 {
		t.Fatalf("false: %+v", bad)
	}
}

func TestRunRejectsEmptyAndMissing(t *testing.T) {
	if _, err := Run(context.Background(), "compile", t.TempDir(), nil, time.Minute); err == nil {
		t.Fatal("empty argv must error")
	}
	if _, err := Run(context.Background(), "compile", t.TempDir(), []string{"definitely-not-a-real-binary-xyz"}, time.Minute); err == nil {
		t.Fatal("missing binary must error, not fake a pass")
	}
}
