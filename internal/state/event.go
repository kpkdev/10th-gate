// Package state is the event log: append-only JSONL, current state always
// derived by replay, never stored. The process is disposable: crash, pause,
// resume, replay. Pause is "stop appending"; resume is "replay and continue".
package state

import (
	"encoding/json"
	"time"
)

// SchemaVersion is bumped whenever the closed event-type set changes.
//
// 0.2 added: message, stage, scope_check, fix_plan, confirmation, metrics.
// 0.3 added: gotcha_captured (the stack-scoped lesson written after a gate
// failure or intervention).
// 0.4 added: decision (the human sidecar response to an intervention).
// 0.5 added: steer (human guidance injected into the active role's next turn).
const SchemaVersion = "0.5"

type EventType string

const (
	SprintStart  EventType = "sprint_start"
	SprintEnd    EventType = "sprint_end"
	PhaseStart   EventType = "phase_start"
	PhaseEnd     EventType = "phase_end"
	PlanRendered EventType = "plan_rendered"

	// Plan drift machinery (Decision 9).
	PlanPreflightResult EventType = "plan_preflight_result"
	MarkDirty           EventType = "mark_dirty"

	// Stage is the deterministic state-machine transition, appended before
	// the transition proceeds (T1.5).
	Stage EventType = "stage"

	TurnStart  EventType = "turn_start"
	TurnEnd    EventType = "turn_end"
	ToolCall   EventType = "tool_call"
	ToolResult EventType = "tool_result"
	Message    EventType = "message"

	// LLMStart logs the resolved temperature and seed: every review in the
	// log is exactly reproducible.
	LLMStart EventType = "llm_start"
	LLMEnd   EventType = "llm_end"

	GateStart  EventType = "gate_start"
	GateResult EventType = "gate_result"

	ScopeCheck EventType = "scope_check"

	ReviewPending EventType = "review_pending"
	Findings      EventType = "findings"
	Verdict       EventType = "verdict"

	// FixPlan and Confirmation are the fix-cycle artifacts: Builder B's
	// output path, and the confirmation-scoped re-review result by ID.
	FixPlan      EventType = "fix_plan"
	Confirmation EventType = "confirmation"

	Metrics EventType = "metrics"

	// GotchaCaptured records a stack-scoped lesson written to ~/.tgate/gotchas.db
	// after a gate failure or intervention (Stage 2).
	GotchaCaptured EventType = "gotcha_captured"

	// Decision is the audited human response from decision.json.
	Decision EventType = "decision"

	Intervention EventType = "intervention"
	Steer        EventType = "steer"
)

// Event is one line in events.jsonl. The set of types is closed and
// versioned; interventions carry their type (GATE_FAIL_EXHAUSTED,
// LOOP_DETECTED, OUTPUT_MALFORMED, ...) in Data.
type Event struct {
	Seq   int             `json:"seq"`
	TS    time.Time       `json:"ts"`
	Type  EventType       `json:"type"`
	Phase int             `json:"phase,omitempty"`
	Role  string          `json:"role,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}
