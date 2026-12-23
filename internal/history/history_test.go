package history

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestRecordAndListRoundTrip(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	id, err := db.Record(ctx, Entry{
		ProjectRoot: "/proj/a", TechStack: "Go", Sprint: 1, SpecHash: "abc",
		Passed: true, Outcome: "passed", Events: 59, Phases: 1,
		FixCycles: 1, GateFailures: 0, Reviews: 2, DegenerateEmpty: 1,
		GenerationMS: 1000, ReviewMS: 200, GateMS: 300, TotalMS: 1500,
		Verdicts:     []string{"FAILED", "PASSED"},
		Models:       map[string]string{"executor": "qwen36", "reviewer": "qwen38"},
		PhaseMetrics: []json.RawMessage{[]byte(`{"phase":1,"passed":true}`)},
	})
	if err != nil || id != 1 {
		t.Fatalf("record: id=%d err=%v", id, err)
	}
	if _, err := db.Record(ctx, Entry{ProjectRoot: "/proj/b", TechStack: "Android/Kotlin", Sprint: 2, Passed: false, Outcome: "GATE_FAIL_EXHAUSTED"}); err != nil {
		t.Fatal(err)
	}
	all, err := db.List(ctx, 10)
	if err != nil || len(all) != 2 {
		t.Fatalf("list: %v %v", all, err)
	}
	// Newest first.
	if all[0].ProjectRoot != "/proj/b" || all[1].Sprint != 1 {
		t.Fatalf("order: %+v", all)
	}
	e := all[1]
	if !e.Passed || e.Outcome != "passed" || e.FixCycles != 1 || e.DegenerateEmpty != 1 || e.TotalMS != 1500 {
		t.Fatalf("entry: %+v", e)
	}
	if len(e.Verdicts) != 2 || e.Verdicts[0] != "FAILED" || e.Models["reviewer"] != "qwen38" || len(e.PhaseMetrics) != 1 {
		t.Fatalf("json fields: %+v", e)
	}
	if e.RecordedAt.IsZero() || e.RecordedAt.After(time.Now().Add(time.Minute)) {
		t.Fatalf("recorded_at: %v", e.RecordedAt)
	}
	proj, err := db.ListProject(ctx, "/proj/a", 10)
	if err != nil || len(proj) != 1 || proj[0].Sprint != 1 {
		t.Fatalf("listproject: %v %v", proj, err)
	}
	if _, err := db.Record(ctx, Entry{ProjectRoot: "", Sprint: 1}); err == nil {
		t.Fatal("empty project root must be rejected")
	}
}
