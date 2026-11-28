package cmd

import (
	"testing"

	"tgate/internal/findings"
	"tgate/internal/pipeline"
)

func TestScoreCase(t *testing.T) {
	res := &pipeline.ReviewEvalResult{
		Verdict:   "FAILED",
		Detection: findings.Review{Findings: []findings.Finding{{ID: "F1", Location: "main.go:7", Claim: "nil pointer"}}},
		Confirmed: findings.Review{Findings: []findings.Finding{{ID: "F1", Location: "main.go:7", Claim: "nil pointer dereference"}, {ID: "F2", Location: "main.go:9", Claim: "other"}}},
	}
	score := scoreCase("nil", []expectedFinding{{Location: "main.go:7", ClaimContains: "nil"}}, res)
	if score.Matched != 1 || score.FalsePositives != 1 || score.Recall != 1 || score.Precision != 0.5 {
		t.Fatalf("score: %+v", score)
	}
	if score.DegenerateEmpty {
		t.Fatal("non-empty result marked degenerate")
	}
	empty := scoreCase("empty", []expectedFinding{{Location: "main.go:7"}}, &pipeline.ReviewEvalResult{Confirmed: findings.Review{}})
	if !empty.DegenerateEmpty || empty.Recall != 0 {
		t.Fatalf("empty: %+v", empty)
	}
}
