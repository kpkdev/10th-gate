package findings

import (
	"encoding/json"
	"strings"
	"testing"
)

func validReview() Review {
	return Review{
		AreasReviewed: []string{"concurrency", "lifecycle"},
		Findings: []Finding{{
			ID:         "F1",
			Severity:   SeverityBlocker,
			Confidence: ConfidenceHigh,
			Location:   "internal/worker.go:88",
			Claim:      "channel closed while the worker consumes",
			Evidence:   "close() at L72 races with receive() at L88",
		}},
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Review)
		wantErr string
	}{
		{"valid", func(r *Review) {}, ""},
		{"empty attestation", func(r *Review) { r.AreasReviewed = nil }, "areas_reviewed"},
		{"blank area", func(r *Review) { r.AreasReviewed = []string{" "} }, "empty area"},
		{"bad severity", func(r *Review) { r.Findings[0].Severity = "critical" }, "invalid severity"},
		{"bad confidence", func(r *Review) { r.Findings[0].Confidence = "sure" }, "invalid confidence"},
		{"bad location", func(r *Review) { r.Findings[0].Location = "main.go" }, "must be path:line"},
		{"zero line", func(r *Review) { r.Findings[0].Location = "main.go:0" }, "positive line"},
		{"empty evidence", func(r *Review) { r.Findings[0].Evidence = " " }, "grounding"},
		{"bad id", func(r *Review) { r.Findings[0].ID = "X1" }, "F1"},
		{"duplicate id", func(r *Review) { r.Findings = append(r.Findings, r.Findings[0]) }, "duplicate"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := validReview()
			tc.mutate(&r)
			err := r.Validate(20)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got %v, want error containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestValidateMaxFindings(t *testing.T) {
	r := validReview()
	r.Findings = append(r.Findings, r.Findings[0])
	r.Findings[1].ID = "F2"
	if err := r.Validate(1); err == nil || !strings.Contains(err.Error(), "max_findings") {
		t.Fatalf("got %v, want max_findings error", err)
	}
}

func TestDeriveVerdict(t *testing.T) {
	failOn := []string{"blocker", "major"}
	r := validReview()
	if got := DeriveVerdict(r, failOn); got != "FAILED" {
		t.Fatalf("blocker: got %s", got)
	}
	r.Findings[0].Severity = SeverityMinor
	if got := DeriveVerdict(r, failOn); got != "PASSED" {
		t.Fatalf("minor must never block: got %s", got)
	}
	r.Findings = nil
	if got := DeriveVerdict(r, failOn); got != "PASSED" {
		t.Fatalf("empty: got %s", got)
	}
}

func TestParseReviewJSON(t *testing.T) {
	blob, _ := json.Marshal(validReview())
	r, err := ParseReview(string(blob))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(20); err != nil {
		t.Fatal(err)
	}
	if r.Findings[0].ID != "F1" {
		t.Fatalf("got %+v", r)
	}
}

func TestParseReviewLineProtocol(t *testing.T) {
	text := "AREAS: concurrency, lifecycle\n" +
		"FINDING: F1 | blocker | high | internal/worker.go:88 | channel closed | close at L72 races with receive at L88\n"
	r, err := ParseReview(text)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Validate(20); err != nil {
		t.Fatal(err)
	}
	if len(r.AreasReviewed) != 2 || len(r.Findings) != 1 {
		t.Fatalf("got %+v", r)
	}
}

func TestParseReviewRejectsGarbage(t *testing.T) {
	for _, text := range []string{"", "I found nothing.", "{not json", "AREAS: x\nrandom line"} {
		if _, err := ParseReview(text); err == nil {
			t.Fatalf("expected error for %q", text)
		}
	}
}

func TestParseConfirmation(t *testing.T) {
	text := "CONFIRMED: F1 | resolved\nCONFIRMED: F2 | unresolved\n" +
		"NEW: F3 | major | medium | main.go:4 | new bug | introduced by patch\n"
	p, err := ParseConfirmation(text)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.ValidateComplete([]string{"F1", "F2"}, 20); err != nil {
		t.Fatal(err)
	}
	if p.DerivedVerdict() != "FAILED" {
		t.Fatal("unresolved must keep the cycle failed")
	}
}

func TestConfirmationCompleteness(t *testing.T) {
	p := Pass{Confirmations: []Confirmation{{FindingID: "F1", Status: Resolved}}}
	if err := p.ValidateComplete([]string{"F1", "F2"}, 20); err == nil || !strings.Contains(err.Error(), "F2") {
		t.Fatalf("missing decision must be rejected: %v", err)
	}
}

func TestReviewOfKeepsUnresolved(t *testing.T) {
	prior := validReview()
	prior.Findings = append(prior.Findings, Finding{
		ID: "F2", Severity: SeverityMajor, Confidence: ConfidenceMedium,
		Location: "main.go:2", Claim: "c", Evidence: "e",
	})
	p := Pass{
		Confirmations: []Confirmation{
			{FindingID: "F1", Status: Resolved},
			{FindingID: "F2", Status: Unresolved},
		},
		NewFindings: []Finding{{
			ID: "F3", Severity: SeverityMinor, Confidence: ConfidenceLow,
			Location: "main.go:3", Claim: "c", Evidence: "e",
		}},
	}
	merged := p.ReviewOf(prior)
	if len(merged.Findings) != 2 {
		t.Fatalf("got %+v", merged.Findings)
	}
	if got := DeriveVerdict(merged, []string{"blocker", "major"}); got != "FAILED" {
		t.Fatalf("unresolved major must block: %s", got)
	}
}

func TestSchemasAreValidJSON(t *testing.T) {
	for name, blob := range map[string][]byte{"review": ReviewSchema(), "confirmation": ConfirmationSchema()} {
		if !json.Valid(blob) {
			t.Fatalf("%s schema is not valid JSON", name)
		}
		var v map[string]any
		if err := json.Unmarshal(blob, &v); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestParseReviewNormalizesJSONRanges(t *testing.T) {
	r, err := ParseReview(`{"areas_reviewed":["x"],"findings":[{"id":"F1","severity":"blocker","confidence":"high","location":"ledger/ledger.go:194-207","claim":"c","evidence":"e"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if r.Findings[0].Location != "ledger/ledger.go:194" {
		t.Fatalf("location = %q", r.Findings[0].Location)
	}
}
