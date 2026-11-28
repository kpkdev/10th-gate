// Package tools is the enforcement layer. Anything a prompt can only
// request becomes a tool that says no: sandbox, chunking, allowlists.
// Policy violations are tool errors visible to the model; harness failures
// are Go errors visible to the pipeline.
package tools

import (
	"context"
	"encoding/json"
)

// Args is a decoded JSON argument object from a model tool call.
type Args map[string]any

// Result is what returns to the model and what gets logged for the audit
// trail.
type Result struct {
	Out      string
	Err      string
	ExitCode *int // run_command only; nil for in-process tools
}

// Tool is a role-callable capability. Invoke enforces policy before
// executing. Enforcement over instruction.
type Tool interface {
	Name() string
	Description() string
	Parameters() json.RawMessage
	Invoke(ctx context.Context, args Args) Result
}

// Registry hands each role only its allowlisted tools (Decisions 5-6).
type Registry map[string][]Tool

func (r Registry) For(role string) []Tool {
	return r[role]
}

// ObjectSchema renders a JSON Schema parameter object. Tool schemas are
// data, not prompt text: the model's function-calling contract is generated
// from these.
func ObjectSchema(props map[string]any, required ...string) json.RawMessage {
	if required == nil {
		required = []string{}
	}
	blob, err := json.Marshal(map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties":           props,
		"required":             required,
	})
	if err != nil {
		panic("tools: schema marshal: " + err.Error())
	}
	return blob
}

func stringProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}
