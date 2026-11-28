package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// requirementCheck is one named plan requirement and its evidence in the
// declared source. It is reviewer input, not a finding: only the Reviewer
// produces findings.
type requirementCheck struct {
	Symbol   string
	Found    bool
	Location string
}

var identRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]{3,}(?:\.[A-Za-z_][A-Za-z0-9_]*)*`)
var codeLikeRe = regexp.MustCompile(`[A-Z]`)
var underscoreRe = regexp.MustCompile(`_`)

// extractRequirements pulls the code-shaped identifiers out of the plan text:
// CamelCase names, snake_case names, and the last segment of dotted names.
// It deliberately ignores the manifest's path strings and prose words.
func extractRequirements(planText string) []string {
	seen := map[string]bool{}
	var out []string
	for _, raw := range identRe.FindAllString(planText, -1) {
		token := raw
		if i := strings.LastIndex(token, "."); i >= 0 {
			token = token[i+1:]
		}
		token = strings.Trim(token, "_")
		if len(token) < 4 || seen[token] {
			continue
		}
		looksCode := codeLikeRe.MatchString(token) || underscoreRe.MatchString(token)
		if !looksCode {
			continue
		}
		// Common prose capitals and file names are noise.
		switch token {
		case "LoggingModule", "<work-org>", "Kotlin", "Android", "Phase", "Sprint":
			continue
		}
		seen[token] = true
		out = append(out, token)
	}
	sort.Strings(out)
	if len(out) > 40 {
		out = out[:40]
	}
	return out
}

// checkRequirements searches only the declared paths. A symbol implemented
// elsewhere is still NOT FOUND here, because the phase manifest is the
// contract; the reviewer can decide whether that is acceptable.
func checkRequirements(root string, paths, symbols []string) []requirementCheck {
	contents := make(map[string][]byte, len(paths))
	for _, p := range paths {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err == nil {
			contents[p] = b
		}
	}
	var out []requirementCheck
	for _, sym := range symbols {
		check := requirementCheck{Symbol: sym}
		for _, p := range paths {
			if i := strings.Index(string(contents[p]), sym); i >= 0 {
				line := 1 + strings.Count(string(contents[p][:i]), "\n")
				check.Found = true
				check.Location = fmt.Sprintf("%s:%d", p, line)
				break
			}
		}
		out = append(out, check)
	}
	return out
}

func traceabilityText(checks []requirementCheck) string {
	if len(checks) == 0 {
		return "(no code-shaped requirements extracted from the plan)"
	}
	var b strings.Builder
	for _, c := range checks {
		if c.Found {
			fmt.Fprintf(&b, "- `%s`: found at %s\n", c.Symbol, c.Location)
		} else {
			fmt.Fprintf(&b, "- `%s`: NOT FOUND in declared paths\n", c.Symbol)
		}
	}
	return b.String()
}
