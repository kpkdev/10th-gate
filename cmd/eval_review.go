package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"tgate/internal/config"
	"tgate/internal/findings"
	"tgate/internal/llm"
	"tgate/internal/pipeline"
)

type expectedFinding struct {
	Location      string `json:"location"`
	File          string `json:"file,omitempty"` // more robust than an exact line
	Severity      string `json:"severity,omitempty"`
	ClaimContains string `json:"claim_contains,omitempty"`
}

type expectedFile struct {
	Findings []expectedFinding `json:"findings"`
}

type caseScore struct {
	Case            string             `json:"case"`
	Verdict         string             `json:"verdict"`
	DetectionCount  int                `json:"detection_count"`
	ConfirmedCount  int                `json:"confirmed_count"`
	ExpectedCount   int                `json:"expected_count"`
	Matched         int                `json:"matched"`
	FalsePositives  int                `json:"false_positives"`
	Recall          float64            `json:"recall"`
	Precision       float64            `json:"precision"`
	DegenerateEmpty bool               `json:"degenerate_empty"`
	Confirmed       []findings.Finding `json:"confirmed"`
	Detection       []findings.Finding `json:"detection"`
}

type evalReport struct {
	Model     string      `json:"model"`
	Temp      float64     `json:"detection_temp"`
	Cases     []caseScore `json:"cases"`
	Recall    float64     `json:"recall"`
	Precision float64     `json:"precision"`
}

// newEvalReviewCmd is the measurement seam for reviewer evidence. It runs the
// real two-pass reviewer against fixture cases and writes machine-readable
// results; k-sample ensembles and retrieval upgrades stay gated on this data.
func newEvalReviewCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "eval-review",
		Short: "Run the two-pass reviewer over fixture cases and score it",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadForProject(".")
			if err != nil {
				return err
			}
			casesDir, _ := cmd.Flags().GetString("cases")
			one, _ := cmd.Flags().GetString("case")
			outPath, _ := cmd.Flags().GetString("out")
			endpoint, _ := cmd.Flags().GetString("endpoint")
			reviewer, _ := cmd.Flags().GetString("reviewer")
			temp, _ := cmd.Flags().GetFloat64("temp")
			jsonOut, _ := cmd.Flags().GetBool("json")
			samples, _ := cmd.Flags().GetInt("samples")
			ensemble, _ := cmd.Flags().GetInt("ensemble")
			thinking, _ := cmd.Flags().GetBool("thinking")
			maxTokens, _ := cmd.Flags().GetInt("max-tokens")
			if maxTokens > 0 {
				cfg.LLM.MaxTokens = maxTokens
			}
			if ensemble > 0 {
				cfg.Review.DetectionSamples = ensemble
			}
			if samples < 1 {
				samples = 1
			}
			if endpoint != "" {
				cfg.LLM.Endpoint = endpoint
			}
			if reviewer != "" {
				cfg.Models["reviewer"] = reviewer
			}
			if cfg.Models["executor"] == "" {
				cfg.Models["executor"] = "unused"
			}
			if cfg.Models["builder_b"] == "" {
				cfg.Models["builder_b"] = "unused"
			}
			var dirs []string
			if one != "" {
				dirs = []string{filepath.Join(casesDir, one)}
			} else {
				entries, err := os.ReadDir(casesDir)
				if err != nil {
					return fmt.Errorf("eval-review: %w", err)
				}
				for _, e := range entries {
					if e.IsDir() {
						dirs = append(dirs, filepath.Join(casesDir, e.Name()))
					}
				}
			}
			sort.Strings(dirs)
			if len(dirs) == 0 {
				return fmt.Errorf("eval-review: no cases in %s", casesDir)
			}
			baseSeed := cfg.Review.DetectionSeed
			report := evalReport{Model: cfg.Models["reviewer"], Temp: temp}
			for _, dir := range dirs {
				name := filepath.Base(dir)
				var expected expectedFile
				if blob, err := os.ReadFile(filepath.Join(dir, "expected.json")); err == nil {
					if err := json.Unmarshal(blob, &expected); err != nil {
						return fmt.Errorf("eval-review: %s expected.json: %w", name, err)
					}
				}
				gate := ""
				if blob, err := os.ReadFile(filepath.Join(dir, "gate.txt")); err == nil {
					gate = string(blob)
				}
				for sample := 0; sample < samples; sample++ {
					cfg.Review.DetectionSeed = baseSeed + sample
					caseName := name
					if samples > 1 {
						caseName = fmt.Sprintf("%s#%d", name, sample+1)
					}
					work, err := os.MkdirTemp("", "tgate-eval-"+name+"-")
					if err != nil {
						return err
					}
					key, err := cfg.ResolveAPIKeyFor("reviewer")
					if err != nil {
						return err
					}
					res, err := pipeline.EvaluateReview(cmd.Context(), cfg, llm.NewWithKey(cfg.EndpointFor("reviewer"), key), pipeline.ReviewEvalOptions{
						CaseDir: dir, CaseName: caseName, WorkDir: work, GateText: gate, ReviewTemp: &temp, Thinking: &thinking,
					})
					if err != nil {
						return fmt.Errorf("eval-review: %s: %w", caseName, err)
					}
					score := scoreCase(caseName, expected.Findings, res)
					report.Cases = append(report.Cases, score)
					if !jsonOut {
						fmt.Printf("%-32s verdict=%-6s detected=%d confirmed=%d expected=%d matched=%d fp=%d recall=%.2f precision=%.2f\n",
							caseName, score.Verdict, score.DetectionCount, score.ConfirmedCount, score.ExpectedCount,
							score.Matched, score.FalsePositives, score.Recall, score.Precision)
					}
				}
			}
			var matched, confirmed int
			for _, c := range report.Cases {
				matched += c.Matched
				confirmed += c.ConfirmedCount
			}
			if confirmed > 0 {
				report.Precision = float64(matched) / float64(confirmed)
			}
			var expectedTotal int
			for _, c := range report.Cases {
				expectedTotal += c.ExpectedCount
			}
			if expectedTotal > 0 {
				report.Recall = float64(matched) / float64(expectedTotal)
			}
			blob, err := json.MarshalIndent(report, "", "  ")
			if err != nil {
				return err
			}
			if outPath == "" {
				if err := os.MkdirAll("evals/results", 0o755); err != nil {
					return err
				}
				outPath = filepath.Join("evals/results", "review-"+time.Now().UTC().Format("20060102T150405Z")+".json")
			}
			if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(outPath, append(blob, '\n'), 0o644); err != nil {
				return err
			}
			if jsonOut {
				fmt.Println(string(blob))
			} else {
				fmt.Printf("aggregate: recall=%.2f precision=%.2f -> %s\n", report.Recall, report.Precision, outPath)
			}
			return nil
		},
	}
	cmd.Flags().String("cases", "evals/cases", "fixture cases directory")
	cmd.Flags().String("case", "", "run one case by directory name")
	cmd.Flags().String("out", "", "results JSON path")
	cmd.Flags().String("endpoint", "", "override endpoint")
	cmd.Flags().String("reviewer", "", "override reviewer model")
	cmd.Flags().Float64("temp", 0.8, "detection temperature")
	cmd.Flags().Int("samples", 1, "independent full reviews per case (reports variance)")
	cmd.Flags().Int("ensemble", 0, "detection samples unioned inside one review (0 = config)")
	cmd.Flags().Bool("thinking", true, "reviewer thinking mode")
	cmd.Flags().Int("max-tokens", 0, "per-call output cap (0 = endpoint default)")
	cmd.Flags().Bool("json", false, "print JSON only")
	return cmd
}

func scoreCase(name string, expected []expectedFinding, res *pipeline.ReviewEvalResult) caseScore {
	score := caseScore{
		Case:            name,
		Verdict:         res.Verdict,
		DetectionCount:  len(res.Detection.Findings),
		ConfirmedCount:  len(res.Confirmed.Findings),
		ExpectedCount:   len(expected),
		Confirmed:       res.Confirmed.Findings,
		Detection:       res.Detection.Findings,
		DegenerateEmpty: len(res.Confirmed.Findings) == 0 && len(expected) > 0,
	}
	used := map[int]bool{}
	for _, exp := range expected {
		for i, got := range res.Confirmed.Findings {
			if used[i] {
				continue
			}
			if exp.File != "" {
				if !strings.HasPrefix(got.Location, exp.File+":") {
					continue
				}
			} else if got.Location != exp.Location {
				continue
			}
			if exp.ClaimContains != "" && !strings.Contains(strings.ToLower(got.Claim), strings.ToLower(exp.ClaimContains)) {
				continue
			}
			used[i] = true
			score.Matched++
			break
		}
	}
	score.FalsePositives = len(res.Confirmed.Findings) - score.Matched
	if score.ExpectedCount > 0 {
		score.Recall = float64(score.Matched) / float64(score.ExpectedCount)
	}
	if score.ConfirmedCount > 0 {
		score.Precision = float64(score.Matched) / float64(score.ConfirmedCount)
	}
	return score
}
