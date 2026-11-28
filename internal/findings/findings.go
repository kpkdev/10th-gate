// Package findings is the only probabilistic input to the state machine.
// Models report grounded defects; verdicts are derived here, in code.
// The word PASSED does not exist in model vocabulary (Decisions 7-8).
//
// Two serialization paths deliver into the same validator: grammar-constrained
// JSON (response_format -> GBNF server-side) and a strict line protocol for
// backends without schema support. Neither path reaches the pipeline raw.
package findings

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type Severity string

const (
	SeverityBlocker Severity = "blocker"
	SeverityMajor   Severity = "major"
	SeverityMinor   Severity = "minor"
)

type Confidence string

const (
	ConfidenceHigh   Confidence = "high"
	ConfidenceMedium Confidence = "medium"
	ConfidenceLow    Confidence = "low"
)

var (
	idRe       = regexp.MustCompile(`^F[0-9]+$`)
	locationRe = regexp.MustCompile(`^[^:\s][^:]*:[0-9]+$`)
)

// Finding is one adjudicated defect. IDs are stable across passes: the
// handoff contract into fix plans and confirmations.
type Finding struct {
	Type       string     `json:"type,omitempty"` // defect (default) or plan_gap
	ID         string     `json:"id"`
	Severity   Severity   `json:"severity"`
	Confidence Confidence `json:"confidence"`
	Location   string     `json:"location"`
	Claim      string     `json:"claim"`
	Evidence   string     `json:"evidence"`
}

// Review is the schema-constrained output of the detection and adjudication
// passes. The non-empty coverage attestation closes the degenerate hatch:
// {findings: []} alone can never silently derive PASSED, because the model
// must attest what it reviewed first.
type Review struct {
	AreasReviewed []string  `json:"areas_reviewed"`
	Findings      []Finding `json:"findings"`
}

// Validate is layer 2 of the enforcement chain: semantic validation the
// grammar cannot see (enums, path:line, grounding, caps, stable IDs).
var locationRangeRe = regexp.MustCompile(`^(.*):(\d+)\s*[-–]\s*\d+$`)

// Normalize accepts the common "path:57-63" citation and keeps the start
// line. It does not invent a path or a line; validation still runs after it.
func (r *Review) Normalize() {
	for i := range r.Findings {
		if m := locationRangeRe.FindStringSubmatch(r.Findings[i].Location); m != nil {
			r.Findings[i].Location = m[1] + ":" + m[2]
		}
	}
}

func (r Review) Validate(maxFindings int) error {
	if len(r.AreasReviewed) == 0 {
		return fmt.Errorf("findings: areas_reviewed must be a non-empty coverage attestation")
	}
	for _, area := range r.AreasReviewed {
		if strings.TrimSpace(area) == "" {
			return fmt.Errorf("findings: areas_reviewed contains an empty area")
		}
	}
	if maxFindings > 0 && len(r.Findings) > maxFindings {
		return fmt.Errorf("findings: %d findings exceed max_findings=%d", len(r.Findings), maxFindings)
	}
	seen := make(map[string]bool, len(r.Findings))
	for _, f := range r.Findings {
		if err := validateFinding(f); err != nil {
			return err
		}
		if seen[f.ID] {
			return fmt.Errorf("findings: duplicate finding id %s", f.ID)
		}
		seen[f.ID] = true
	}
	return nil
}

func validateFinding(f Finding) error {
	if !idRe.MatchString(f.ID) {
		return fmt.Errorf("findings: %q: id must look like F1, F2, ...", f.ID)
	}
	if err := validateEnums(f); err != nil {
		return err
	}
	if !locationRe.MatchString(f.Location) {
		return fmt.Errorf("findings: %s: location %q must be path:line", f.ID, f.Location)
	}
	parts := strings.Split(f.Location, ":")
	if n, err := strconv.Atoi(parts[len(parts)-1]); err != nil || n < 1 {
		return fmt.Errorf("findings: %s: location %q must name a positive line", f.ID, f.Location)
	}
	if strings.TrimSpace(f.Claim) == "" || strings.TrimSpace(f.Evidence) == "" {
		return fmt.Errorf("findings: %s: grounding rule requires claim and evidence", f.ID)
	}
	return nil
}

func validateEnums(f Finding) error {
	switch f.Severity {
	case SeverityBlocker, SeverityMajor, SeverityMinor:
	default:
		return fmt.Errorf("findings: %s: invalid severity %q", f.ID, f.Severity)
	}
	switch f.Type {
	case "", "defect", "plan_gap":
	default:
		return fmt.Errorf("findings: %s: invalid type %q", f.ID, f.Type)
	}
	switch f.Confidence {
	case ConfidenceHigh, ConfidenceMedium, ConfidenceLow:
	default:
		return fmt.Errorf("findings: %s: invalid confidence %q", f.ID, f.Confidence)
	}
	return nil
}

// Blocking returns the confirmed findings whose severity is in failOn.
func Blocking(r Review, failOn []string) []Finding {
	blocking := make(map[Severity]bool, len(failOn))
	for _, s := range failOn {
		blocking[Severity(s)] = true
	}
	var out []Finding
	for _, f := range r.Findings {
		if blocking[f.Severity] {
			out = append(out, f)
		}
	}
	return out
}

// DeriveVerdict is the state machine's only review input: FAILED iff any
// confirmed finding's severity is in failOn. Minors never block; this rule
// kills the nit-death-spiral where a reviewer that always finds something
// burns the attempt budget forever.
func DeriveVerdict(r Review, failOn []string) string {
	if len(Blocking(r, failOn)) > 0 {
		return "FAILED"
	}
	return "PASSED"
}

type ConfirmationStatus string

const (
	Resolved   ConfirmationStatus = "resolved"
	Unresolved ConfirmationStatus = "unresolved"
	Regressed  ConfirmationStatus = "regressed"
)

// Confirmation is the enum-constrained confirmation pass: "it might be
// resolved now" is not representable.
type Confirmation struct {
	FindingID string             `json:"finding_id"`
	Status    ConfirmationStatus `json:"status"`
}

// Pass is the confirmation-scoped re-review output of a fix cycle: for each
// prior finding, resolved / unresolved / regressed; new findings only if a
// patch introduced them. The cycle converges instead of orbiting.
type Pass struct {
	Confirmations []Confirmation `json:"confirmations"`
	NewFindings   []Finding      `json:"new_findings"`
}

// Validate confirms the pass is well formed.
func (p Pass) Validate(maxFindings int) error {
	seen := make(map[string]bool, len(p.Confirmations))
	for _, c := range p.Confirmations {
		if !idRe.MatchString(c.FindingID) {
			return fmt.Errorf("findings: confirmation id %q must look like F1, F2, ...", c.FindingID)
		}
		switch c.Status {
		case Resolved, Unresolved, Regressed:
		default:
			return fmt.Errorf("findings: confirmation %s: status must be resolved, unresolved or regressed", c.FindingID)
		}
		if seen[c.FindingID] {
			return fmt.Errorf("findings: duplicate confirmation for %s", c.FindingID)
		}
		seen[c.FindingID] = true
	}
	if maxFindings > 0 && len(p.NewFindings) > maxFindings {
		return fmt.Errorf("findings: %d new findings exceed max_findings=%d", len(p.NewFindings), maxFindings)
	}
	for _, f := range p.NewFindings {
		if err := validateFinding(f); err != nil {
			return err
		}
	}
	return nil
}

// ValidateComplete additionally requires a decision for every prior finding
// ID. A confirmation pass that silently drops a finding is malformed: the
// fix cycle's convergence accounting depends on total coverage.
func (p Pass) ValidateComplete(expected []string, maxFindings int) error {
	if err := p.Validate(maxFindings); err != nil {
		return err
	}
	got := make(map[string]bool, len(p.Confirmations))
	for _, c := range p.Confirmations {
		got[c.FindingID] = true
	}
	var missing []string
	for _, id := range expected {
		if !got[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("findings: confirmation pass missing decisions for %s", strings.Join(missing, ", "))
	}
	return nil
}

// ReviewOf turns a confirmation pass into the Review used by the verdict
// derivation: unresolved/regressed confirmations are rebuilt from the prior
// findings (by ID), and new findings are appended. Resolution is a code fact
// here, never a model verdict.
func (p Pass) ReviewOf(prior Review) Review {
	byID := make(map[string]Finding, len(prior.Findings))
	for _, f := range prior.Findings {
		byID[f.ID] = f
	}
	out := Review{AreasReviewed: prior.AreasReviewed}
	for _, c := range p.Confirmations {
		switch c.Status {
		case Resolved:
			continue
		case Unresolved, Regressed:
			if f, ok := byID[c.FindingID]; ok {
				f.Confidence = ConfidenceLow
				out.Findings = append(out.Findings, f)
			}
		}
	}
	out.Findings = append(out.Findings, p.NewFindings...)
	return out
}

// DerivedVerdict for a confirmation pass: unresolved, regressed, or any new
// findings keep the cycle FAILED.
func (p Pass) DerivedVerdict() string {
	for _, c := range p.Confirmations {
		if c.Status != Resolved {
			return "FAILED"
		}
	}
	if len(p.NewFindings) > 0 {
		return "FAILED"
	}
	return "PASSED"
}

// --- serialization -------------------------------------------------------

// ReviewSchema is the JSON schema attached as response_format. It closes the
// degenerate hatch structurally (minItems on areas_reviewed) and enumerates
// severity/confidence so off-schema output is unrepresentable under grammar.
func ReviewSchema() []byte {
	return mustJSON(map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"areas_reviewed", "findings"},
		"properties": map[string]any{
			"areas_reviewed": map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "string"},
			},
			"findings": map[string]any{
				"type":  "array",
				"items": findingSchema(),
			},
		},
	})
}

// ConfirmationSchema is the schema for the smaller confirmation re-review.
func ConfirmationSchema() []byte {
	return mustJSON(map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"confirmations", "new_findings"},
		"properties": map[string]any{
			"confirmations": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"finding_id", "status"},
					"properties": map[string]any{
						"finding_id": map[string]any{"type": "string"},
						"status":     map[string]any{"type": "string", "enum": []string{"resolved", "unresolved", "regressed"}},
					},
				},
			},
			"new_findings": map[string]any{
				"type":  "array",
				"items": findingSchema(),
			},
		},
	})
}

func findingSchema() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"id", "severity", "confidence", "location", "claim", "evidence"},
		"properties": map[string]any{
			"id":         map[string]any{"type": "string"},
			"severity":   map[string]any{"type": "string", "enum": []string{"blocker", "major", "minor"}},
			"confidence": map[string]any{"type": "string", "enum": []string{"high", "medium", "low"}},
			"location":   map[string]any{"type": "string"},
			"claim":      map[string]any{"type": "string"},
			"evidence":   map[string]any{"type": "string"},
		},
	}
}

func mustJSON(v any) []byte {
	blob, err := json.Marshal(v)
	if err != nil {
		panic("findings: schema marshal: " + err.Error())
	}
	return blob
}

// ParseReview decodes either grammar JSON or the strict line protocol. It
// does not validate semantics; callers always run Validate after parsing.
func ParseReview(text string) (Review, error) {
	trimmed := strings.TrimSpace(text)
	// Line-protocol findings can contain braces in evidence; only attempt
	// JSON extraction when the output actually starts as JSON or a fence.
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "```") {
		if jsonText, ok := extractJSON(trimmed); ok {
			var r Review
			if err := json.Unmarshal([]byte(jsonText), &r); err != nil {
				return Review{}, fmt.Errorf("findings: malformed JSON: %w", err)
			}
			r.Normalize()
			return r, nil
		}
	}
	r, err := parseLineReview(trimmed)
	if err == nil {
		r.Normalize()
	}
	return r, err
}

// ParseConfirmation decodes either grammar JSON or the confirmation line
// protocol.
func ParseConfirmation(text string) (Pass, error) {
	trimmed := strings.TrimSpace(text)
	if jsonText, ok := extractJSON(trimmed); ok {
		var p Pass
		if err := json.Unmarshal([]byte(jsonText), &p); err != nil {
			return Pass{}, fmt.Errorf("findings: malformed confirmation JSON: %w", err)
		}
		return p, nil
	}
	return parseLineConfirmation(trimmed)
}

func extractJSON(s string) (string, bool) {
	// Grammar output is pure JSON. Tolerate a fenced block or leading prose
	// by taking the outermost braces; the semantic validator still decides.
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start < 0 || end <= start {
		return "", false
	}
	candidate := s[start : end+1]
	if !json.Valid([]byte(candidate)) {
		return "", false
	}
	return candidate, true
}

// ReviewLineProtocol is appended to the detection prompt when the backend
// cannot enforce a schema (structured_output = "line"). It is a transport
// format, not a relaxation of validation.
const ReviewLineProtocol = `Respond ONLY in this line protocol, no prose:
AREAS: <area>, <area>, ...
FINDING: <id> | <severity> | <confidence> | <path>:<line> | <claim> | <evidence>
Emit one AREAS line, then zero or more FINDING lines. Severity is blocker,
major or minor. Confidence is high, medium or low.`

// ConfirmationLineProtocol is the line-protocol form of the confirmation pass.
const ConfirmationLineProtocol = `Respond ONLY in this line protocol, no prose:
CONFIRMED: <finding_id> | <resolved|unresolved|regressed>
NEW: <id> | <severity> | <confidence> | <path>:<line> | <claim> | <evidence>
Emit one CONFIRMED line per prior finding, then zero or more NEW lines.`

func parseLineReview(text string) (Review, error) {
	var r Review
	lines := protocolLines(text)
	if len(lines) == 0 {
		return r, fmt.Errorf("findings: empty output")
	}
	for _, line := range lines {
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "AREAS:"):
			for _, area := range strings.Split(line[len("AREAS:"):], ",") {
				if a := strings.TrimSpace(area); a != "" {
					r.AreasReviewed = append(r.AreasReviewed, a)
				}
			}
		case strings.HasPrefix(upper, "FINDING:"):
			f, err := parseFindingFields(strings.TrimSpace(line[len("FINDING:"):]))
			if err != nil {
				return Review{}, err
			}
			r.Findings = append(r.Findings, f)
		default:
			return Review{}, fmt.Errorf("findings: line protocol: unrecognized line %q", line)
		}
	}
	if len(r.AreasReviewed) == 0 {
		return r, fmt.Errorf("findings: line protocol: missing AREAS attestation")
	}
	return r, nil
}

func parseLineConfirmation(text string) (Pass, error) {
	var p Pass
	lines := protocolLines(text)
	if len(lines) == 0 {
		return p, fmt.Errorf("findings: empty confirmation output")
	}
	for _, line := range lines {
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "CONFIRMED:"):
			fields := strings.SplitN(strings.TrimSpace(line[len("CONFIRMED:"):]), "|", 2)
			if len(fields) != 2 {
				return Pass{}, fmt.Errorf("findings: confirmation protocol: expected id | status, got %q", line)
			}
			p.Confirmations = append(p.Confirmations, Confirmation{
				FindingID: strings.TrimSpace(fields[0]),
				Status:    ConfirmationStatus(strings.TrimSpace(fields[1])),
			})
		case strings.HasPrefix(upper, "NEW:"):
			f, err := parseFindingFields(strings.TrimSpace(line[len("NEW:"):]))
			if err != nil {
				return Pass{}, err
			}
			p.NewFindings = append(p.NewFindings, f)
		default:
			return Pass{}, fmt.Errorf("findings: confirmation protocol: unrecognized line %q", line)
		}
	}
	return p, nil
}

func parseFindingFields(s string) (Finding, error) {
	parts := strings.SplitN(s, "|", 6)
	if len(parts) != 6 {
		return Finding{}, fmt.Errorf("findings: line protocol: finding needs 6 fields (id | severity | confidence | location | claim | evidence), got %d", len(parts))
	}
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return Finding{
		ID:         parts[0],
		Severity:   Severity(parts[1]),
		Confidence: Confidence(parts[2]),
		Location:   parts[3],
		Claim:      parts[4],
		Evidence:   parts[5],
	}, nil
}

func protocolLines(text string) []string {
	var out []string
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "```") {
			continue
		}
		out = append(out, line)
	}
	return out
}

// ReviewJSONProtocol is appended when the endpoint supports JSON mode but
// not JSON Schema. Semantic validation and one regeneration still apply.
const ReviewJSONProtocol = `Respond ONLY with a JSON object:
{"areas_reviewed":["..."],"findings":[{"id":"F1","severity":"blocker|major|minor","confidence":"high|medium|low","location":"path:line","claim":"...","evidence":"..."}]}
Emit zero or more findings. No prose outside the JSON object.`

// ConfirmationJSONProtocol is the JSON-mode fallback for confirmation.
const ConfirmationJSONProtocol = `Respond ONLY with a JSON object:
{"confirmations":[{"finding_id":"F1","status":"resolved|unresolved|regressed"}],"new_findings":[]}
Emit one confirmation per prior finding. No prose outside the JSON object.`
