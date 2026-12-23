// Package loop drives one role: rendered prompt in, tool calls through the
// role's registry, back around until the model stops without a tool call.
// Every turn is logged before it proceeds; the checkpoint hook is where the
// pipeline pauses between turns and before tool execution.
package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"tgate/internal/llm"
	"tgate/internal/state"
	"tgate/internal/tools"
)

// Loop is one agent run for one role. The tool slice is already the role's
// allowlisted registry; the loop never widens it.
type Loop struct {
	Client      llm.Streamer
	Log         *state.Log
	Role        string
	Model       string
	Temperature float64
	Seed        int
	MaxTokens   int
	Thinking    bool
	Tools       []tools.Tool
	// ToolsForTurn can shrink the toolset after N turns. Builder A uses it
	// to make exploration physically unavailable once it must write.
	ToolsForTurn func(turn int) []tools.Tool
	Phase        int
	MaxTurns     int
	Schema       []byte
	SchemaName   string
	SchemaMode   string
	// Checkpoint is called between turns and before each tool call. The
	// pipeline returns ErrPaused here; no tool call is ever cut in half.
	Checkpoint func(context.Context) error
	// Steer returns human guidance for this role before the next turn. It is
	// called after the checkpoint, so pausing still wins. Non-empty text is
	// appended as a user message and audited as a steer event.
	Steer func() string
}

// ToolRecord is the audit trail of one executed (or refused) tool call.
type ToolRecord struct {
	CallID     string
	Tool       string
	Args       tools.Args
	Output     string
	Err        string
	ExitCode   *int
	DurationMS int64
	Path       string
}

// Result is the outcome of one loop.
// ErrLoop is returned when a role repeats the same tool calls without
// changing its approach. The pipeline turns this into LOOP_DETECTED.
var ErrLoop = errors.New("loop: repeated tool calls")

type Result struct {
	Text      string
	Turns     int
	ToolCalls []ToolRecord
	Usage     llm.Usage
	Partial   bool
}

// Run executes the loop. A tool policy violation becomes a tool error and is
// fed back to the model; only harness failures return Go errors. Unknown tool
// names are tool errors too (T1.2).
func (l *Loop) Run(ctx context.Context, system, user string) (*Result, error) {
	if l.Client == nil || l.Log == nil {
		return nil, fmt.Errorf("loop: client and log are required")
	}
	maxTurns := l.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 60
	}
	messages := []llm.Message{
		{Role: "system", Content: system},
		{Role: "user", Content: user},
	}
	res := &Result{}
	lastSig := ""
	repeats := 0

	for turn := 1; turn <= maxTurns; turn++ {
		turnTools := l.Tools
		if l.ToolsForTurn != nil {
			turnTools = l.ToolsForTurn(turn)
		}
		byName := make(map[string]tools.Tool, len(turnTools))
		for _, t := range turnTools {
			byName[t.Name()] = t
		}
		if err := l.checkpoint(ctx); err != nil {
			return res, err
		}
		if l.Steer != nil {
			if msg := l.Steer(); msg != "" {
				if _, err := l.Log.Append(state.Steer, l.Phase, l.Role, map[string]any{"message": msg}); err != nil {
					return res, err
				}
				messages = append(messages, llm.Message{Role: "user", Content: "HUMAN STEER: " + msg})
			}
		}
		if _, err := l.Log.Append(state.TurnStart, l.Phase, l.Role, map[string]any{"turn": turn}); err != nil {
			return res, err
		}
		start := time.Now()
		if _, err := l.Log.Append(state.LLMStart, l.Phase, l.Role, map[string]any{
			"model":       l.Model,
			"temperature": l.Temperature,
			"seed":        l.Seed,
			"thinking":    l.Thinking,
			"schema":      l.Schema != nil,
			"turn":        turn,
		}); err != nil {
			return res, err
		}
		resp, err := l.Client.Stream(ctx, llm.Request{
			Model:       l.Model,
			Role:        l.Role,
			Messages:    messages,
			Temperature: l.Temperature,
			Seed:        l.Seed,
			MaxTokens:   l.MaxTokens,
			Schema:      l.Schema,
			SchemaName:  l.SchemaName,
			SchemaMode:  l.SchemaMode,
			Thinking:    boolPtr(l.Thinking),
			Tools:       toolDefs(turnTools),
		})
		elapsed := time.Since(start).Milliseconds()
		if resp == nil {
			resp = &llm.Response{}
		}
		endData := map[string]any{
			"usage":         resp.Usage,
			"duration_ms":   elapsed,
			"finish_reason": resp.FinishReason,
			"partial":       resp.Partial,
			"turn":          turn,
		}
		if len(resp.DroppedOptions) > 0 {
			// A compat retry removed these request options; the logged seed/
			// temp in llm_start are what was requested, this is what was sent.
			endData["dropped_options"] = resp.DroppedOptions
		}
		if err != nil {
			endData["error"] = err.Error()
		}
		if _, logErr := l.Log.Append(state.LLMEnd, l.Phase, l.Role, endData); logErr != nil {
			return res, logErr
		}
		if err != nil {
			res.Partial = resp.Partial
			res.Text = resp.Text
			if _, lErr := l.Log.Append(state.TurnEnd, l.Phase, l.Role, map[string]any{
				"turn": turn, "finish_reason": resp.FinishReason, "aborted": true,
			}); lErr != nil {
				return res, lErr
			}
			return res, err
		}
		res.Turns = turn
		res.Usage = addUsage(res.Usage, resp.Usage)

		if resp.Text != "" || len(resp.ToolCalls) > 0 {
			messages = append(messages, llm.Message{
				Role:      "assistant",
				Content:   resp.Text,
				ToolCalls: resp.ToolCalls,
			})
			if _, err := l.Log.Append(state.Message, l.Phase, l.Role, map[string]any{
				"turn":       turn,
				"content":    truncate(resp.Text, 16*1024),
				"tool_calls": len(resp.ToolCalls),
			}); err != nil {
				return res, err
			}
		}

		if len(resp.ToolCalls) == 0 {
			res.Text = resp.Text
			if _, err := l.Log.Append(state.TurnEnd, l.Phase, l.Role, map[string]any{
				"turn": turn, "finish_reason": resp.FinishReason,
			}); err != nil {
				return res, err
			}
			return res, nil
		}

		sig := toolSignature(resp.ToolCalls)
		if sig == lastSig {
			repeats++
			if repeats >= 2 {
				_ = l.endTurn(turn, resp.FinishReason, map[string]any{"loop_detected": true})
				return res, fmt.Errorf("%w: %s repeated the same %d tool call(s) three turns in a row",
					ErrLoop, l.Role, len(resp.ToolCalls))
			}
		} else {
			lastSig, repeats = sig, 0
		}
		for _, call := range resp.ToolCalls {
			if err := l.checkpoint(ctx); err != nil {
				_ = l.endTurn(turn, resp.FinishReason, map[string]any{"paused": true})
				return res, err
			}
			args, parseErr := parseArgs(call.Function.Arguments)
			rec := ToolRecord{CallID: call.ID, Tool: call.Function.Name, Args: args}
			if parseErr != nil {
				rec.Err = parseErr.Error()
				if _, err := l.Log.Append(state.ToolCall, l.Phase, l.Role, map[string]any{
					"id": call.ID, "tool": call.Function.Name, "args_error": parseErr.Error(),
				}); err != nil {
					return res, err
				}
				if err := l.logToolResult(turn, rec, 0); err != nil {
					return res, err
				}
				messages = append(messages, toolMessage(call.ID, "tool error: "+rec.Err))
				res.ToolCalls = append(res.ToolCalls, rec)
				continue
			}
			rec.Path, _ = args["path"].(string)
			if _, err := l.Log.Append(state.ToolCall, l.Phase, l.Role, map[string]any{
				"id": call.ID, "tool": call.Function.Name, "args": redact(args),
			}); err != nil {
				return res, err
			}
			tool, ok := byName[call.Function.Name]
			if !ok {
				rec.Err = fmt.Sprintf("tool error: %q is not in the %s tool registry", call.Function.Name, l.Role)
				if err := l.logToolResult(turn, rec, 0); err != nil {
					return res, err
				}
				messages = append(messages, toolMessage(call.ID, rec.Err))
				res.ToolCalls = append(res.ToolCalls, rec)
				continue
			}
			invokeStart := time.Now()
			out := tool.Invoke(ctx, args)
			rec.Output, rec.Err, rec.ExitCode = out.Out, out.Err, out.ExitCode
			rec.DurationMS = time.Since(invokeStart).Milliseconds()
			if err := l.logToolResult(turn, rec, rec.DurationMS); err != nil {
				return res, err
			}
			payload := out.Out
			if out.Err != "" {
				payload = "tool error: " + out.Err
			}
			messages = append(messages, toolMessage(call.ID, payload))
			res.ToolCalls = append(res.ToolCalls, rec)
		}
		if _, err := l.Log.Append(state.TurnEnd, l.Phase, l.Role, map[string]any{
			"turn": turn, "finish_reason": resp.FinishReason, "tool_calls": len(resp.ToolCalls),
		}); err != nil {
			return res, err
		}
	}
	return res, fmt.Errorf("loop: %s exceeded the %d-turn limit", l.Role, maxTurns)
}

// endTurn closes the audit trail for a turn that is exiting mid-iteration
// (loop detection, pause). Every turn_start has exactly one turn_end.
func (l *Loop) endTurn(turn int, finish string, extra map[string]any) error {
	data := map[string]any{"turn": turn, "finish_reason": finish}
	for k, v := range extra {
		data[k] = v
	}
	_, err := l.Log.Append(state.TurnEnd, l.Phase, l.Role, data)
	return err
}

func (l *Loop) checkpoint(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.Checkpoint != nil {
		return l.Checkpoint(ctx)
	}
	return nil
}

func (l *Loop) logToolResult(turn int, rec ToolRecord, durationMS int64) error {
	data := map[string]any{
		"id":          rec.CallID,
		"tool":        rec.Tool,
		"turn":        turn,
		"ok":          rec.Err == "",
		"duration_ms": durationMS,
	}
	if rec.Err != "" {
		data["error"] = rec.Err
	}
	if rec.Output != "" {
		data["output"] = truncate(rec.Output, 2048)
	}
	if rec.ExitCode != nil {
		data["exit_code"] = *rec.ExitCode
	}
	_, err := l.Log.Append(state.ToolResult, l.Phase, l.Role, data)
	return err
}

func toolMessage(id, content string) llm.Message {
	return llm.Message{Role: "tool", ToolCallID: id, Content: content}
}

func parseArgs(raw string) (tools.Args, error) {
	if strings.TrimSpace(raw) == "" {
		return tools.Args{}, nil
	}
	var args tools.Args
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, fmt.Errorf("tool arguments are not a JSON object: %w", err)
	}
	if args == nil {
		args = tools.Args{}
	}
	return args, nil
}

func toolDefs(list []tools.Tool) []llm.ToolDef {
	out := make([]llm.ToolDef, 0, len(list))
	for _, t := range list {
		out = append(out, llm.ToolDef{
			Type: "function",
			Function: llm.FunctionDef{
				Name:        t.Name(),
				Description: t.Description(),
				Parameters:  t.Parameters(),
			},
		})
	}
	return out
}

// redact keeps the audit trail useful without duplicating large payloads.
func redact(args tools.Args) map[string]any {
	out := make(map[string]any, len(args))
	for k, v := range args {
		if s, ok := v.(string); ok {
			switch k {
			case "content", "old", "new":
				out["<"+k+">"] = fmt.Sprintf("<%d chars>", len(s))
				continue
			}
		}
		out[k] = v
	}
	return out
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n<truncated>"
}

func boolPtr(b bool) *bool { return &b }

func addUsage(a, b llm.Usage) llm.Usage {
	return llm.Usage{
		PromptTokens:     a.PromptTokens + b.PromptTokens,
		CompletionTokens: a.CompletionTokens + b.CompletionTokens,
		TotalTokens:      a.TotalTokens + b.TotalTokens,
	}
}

func toolSignature(calls []llm.ToolCall) string {
	type sigCall struct {
		Name string `json:"name"`
		Args string `json:"args"`
	}
	sigs := make([]sigCall, 0, len(calls))
	for _, c := range calls {
		sigs = append(sigs, sigCall{Name: c.Function.Name, Args: c.Function.Arguments})
	}
	blob, _ := json.Marshal(sigs)
	return string(blob)
}
