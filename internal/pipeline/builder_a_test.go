package pipeline

import (
	"encoding/json"
	"testing"
)

func TestNormalizeGapJSONMapsPathAndDropsProse(t *testing.T) {
	in := []byte(`{"areas_reviewed":["source reality"],"findings":[{"id":"F1","type":"plan_gap","severity":"high","confidence":"high","path":"a.kt:3","claim":"c","evidence":"e","recommendation":"do x"}]}`)
	out := normalizeGapJSON(in)
	var root struct {
		Findings []map[string]any `json:"findings"`
	}
	if err := json.Unmarshal(out, &root); err != nil {
		t.Fatal(err)
	}
	if len(root.Findings) != 1 {
		t.Fatalf("findings: %+v", root.Findings)
	}
	f := root.Findings[0]
	if f["location"] != "a.kt:3" {
		t.Fatalf("location: %+v", f)
	}
	if _, ok := f["path"]; ok {
		t.Fatalf("path should be removed: %+v", f)
	}
	if f["severity"] != "major" {
		t.Fatalf("severity alias: %+v", f)
	}
	if _, ok := f["recommendation"]; ok {
		t.Fatalf("recommendation should be removed: %+v", f)
	}
}
