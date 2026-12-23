package gotchas

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"tgate/internal/llm"
)

func TestAddDeduplicatesOnNormalizedWhat(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()

	id1, inserted, err := db.Add(ctx, Gotcha{TechStack: "Go", What: "Always close the response body.", Why: "leaks connections"})
	if err != nil || !inserted {
		t.Fatalf("first add: id=%d inserted=%v err=%v", id1, inserted, err)
	}
	id2, inserted, err := db.Add(ctx, Gotcha{TechStack: "Go", What: "  always   CLOSE the response body. ", Why: "leak"})
	if err != nil {
		t.Fatal(err)
	}
	if inserted || id2 != id1 {
		t.Fatalf("dedup failed: id=%d inserted=%v", id2, inserted)
	}
	if n, err := db.Count(ctx, "Go"); err != nil || n != 1 {
		t.Fatalf("count=%d err=%v", n, err)
	}
	if n, _ := db.Count(ctx, "Kotlin"); n != 0 {
		t.Fatal("tech stacks must not leak into each other")
	}
}

func TestSearchRanksKeywordOverlapAndCaps(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	for i := 0; i < 30; i++ {
		what := fmt.Sprintf("Unrelated lesson number %d about widgets", i)
		if i == 7 {
			what = "Gradle daemon keeps the old Kotlin compiler after an Android upgrade"
		}
		if _, _, err := db.Add(ctx, Gotcha{TechStack: "Android/Kotlin", What: what, Why: "stale daemon"}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.Search(ctx, "Android/Kotlin", "Kotlin compiler upgrade daemon", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !strings.Contains(got[0].What, "Gradle daemon") {
		t.Fatalf("ranking failed: %+v", got)
	}
	got, err = db.Search(ctx, "Android/Kotlin", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != MaxPerPlan {
		t.Fatalf("empty query cap: got %d", len(got))
	}
}

func TestFormat(t *testing.T) {
	out := Format([]Gotcha{{TechStack: "Go", What: "close bodies", Why: "leaks", Source: "gate:test", Sprint: "sprint_1"}})
	for _, want := range []string{"close bodies", "leaks", "gate:test", "sprint_1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %q", want, out)
		}
	}
	if !strings.Contains(Format(nil), "no gotchas") {
		t.Fatal("empty format")
	}
}

type fakeCompleter struct {
	text string
	err  error
	req  llm.Request
}

func (f *fakeCompleter) Complete(ctx context.Context, req llm.Request) (*llm.Response, error) {
	f.req = req
	if f.err != nil {
		return nil, f.err
	}
	return &llm.Response{Text: f.text}, nil
}

func TestCapture(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fc := &fakeCompleter{text: "WHAT: Gradle daemons keep stale compiler state across upgrades\nWHY: the daemon survives the build that changed the toolchain"}
	g, err := db.Capture(context.Background(), fc, "summarizer", "Android/Kotlin", "sprint_3", "gate:compile", "error: stale compiler")
	if err != nil {
		t.Fatal(err)
	}
	if g.ID == 0 || !strings.Contains(g.What, "Gradle daemons") {
		t.Fatalf("got %+v", g)
	}
	if fc.req.Model != "summarizer" || fc.req.Temperature != 0 {
		t.Fatalf("request: %+v", fc.req)
	}

	fc.text = "I could not summarize this."
	if _, err := db.Capture(context.Background(), fc, "summarizer", "Go", "sprint_1", "gate:test", "boom"); err == nil {
		t.Fatal("malformed summary must be an error")
	}
	fc.text = "WHAT: x\nWHY: y"
	fc.err = errors.New("endpoint down")
	if _, err := db.Capture(context.Background(), fc, "summarizer", "Go", "sprint_1", "gate:test", "boom"); err == nil {
		t.Fatal("completer error must surface")
	}
}

func TestNormalize(t *testing.T) {
	if got := Normalize("  A  B\nC "); got != "a b c" {
		t.Fatalf("got %q", got)
	}
}

func TestNormalizeStripsPunctuation(t *testing.T) {
	if got := Normalize("Retry on 4xx."); got != "retry on 4xx" {
		t.Fatalf("Normalize = %q", got)
	}
	if Normalize("A: B!") != Normalize("a b") {
		t.Fatal("punctuation/casing must not change the dedup key")
	}
}

func TestMemoryDBVisibleAcrossPool(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if _, _, err := db.Add(ctx, Gotcha{TechStack: "Go", What: "x", Why: "y"}); err != nil {
		t.Fatal(err)
	}
	// A second logical use of the pool must see the row (single pinned conn).
	got, err := db.Search(ctx, "Go", "x", 10)
	if err != nil || len(got) != 1 {
		t.Fatalf("search = %v, %v", got, err)
	}
}
