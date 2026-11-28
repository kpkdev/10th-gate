// Package llm speaks the OpenAI-compatible protocol to llama.cpp/llama-swap.
// Everything is hand-rolled over net/http: no client library, no retries with
// mutation. SSE streaming is line-oriented and abortable: cancelling the
// context keeps the partial content for the caller and returns ErrAborted.
//
// Structured output (Decision 8) is a request mode: Schema != nil attaches a
// JSON schema as response_format, which llama.cpp compiles to a GBNF grammar
// server-side. The line-protocol fallback is the same transport without the
// schema; its parser lives in internal/findings and both paths end in the same
// semantic validator.
package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// ErrAborted means the caller cancelled generation mid-stream. The returned
// Response is non-nil and carries every token received before the abort.
var ErrAborted = errors.New("llm: generation aborted")

// Message is one OpenAI-compatible chat message. Assistant messages may carry
// tool calls; tool result messages carry the matching ToolCallID.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// ToolCall is a model request to invoke a function.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolDef advertises one tool to the model. Parameters is a JSON Schema
// object, which is itself constrained by the transport's json mode.
type ToolDef struct {
	Type     string      `json:"type"`
	Function FunctionDef `json:"function"`
}

type FunctionDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// Usage is token accounting reported by the endpoint.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// Request is one model call. Temperature and Seed are always recorded in the
// llm_start event by callers: every review is reproducible (Decision 7).
type Request struct {
	Model       string
	Role        string // routing key for per-role transports; not serialized
	Messages    []Message
	Temperature float64
	Seed        int
	MaxTokens   int
	Schema      []byte // structured-output schema when non-nil
	SchemaName  string
	SchemaMode  string // json_schema | json_object | guided_json | line
	Thinking    *bool
	Tools       []ToolDef
	// NoStreamOptions drops stream_options for endpoints that reject it.
	NoStreamOptions bool
	// OnDelta receives content deltas as they arrive. It is a UI hook only;
	// the full response is still accumulated and returned. It must not block.
	OnDelta func(string)
}

// Response is the accumulated result of one call. Partial is true when an
// abort cut generation short; Text and already-emitted tool calls are kept.
type Response struct {
	Text         string
	ToolCalls    []ToolCall
	FinishReason string
	Usage        Usage
	Partial      bool
}

// Streamer is the seam the loop and pipeline depend on. *Client is the real
// implementation; tests use a scripted double.
type Streamer interface {
	Stream(ctx context.Context, req Request) (*Response, error)
}

// RoleRouter selects a transport by request role, then by exact model ID,
// then the default transport. It is how one pipeline talks to a local rig for
// the executor and a hosted API for the planner.
type RoleRouter struct {
	Clients map[string]Streamer
	ByModel map[string]Streamer
	Default Streamer
}

func (r *RoleRouter) Stream(ctx context.Context, req Request) (*Response, error) {
	return r.pick(req).Stream(ctx, req)
}

func (r *RoleRouter) Complete(ctx context.Context, req Request) (*Response, error) {
	if c, ok := r.pick(req).(interface {
		Complete(context.Context, Request) (*Response, error)
	}); ok {
		return c.Complete(ctx, req)
	}
	return r.pick(req).Stream(ctx, req)
}

func (r *RoleRouter) pick(req Request) Streamer {
	if r == nil {
		return nil
	}
	if c, ok := r.Clients[req.Role]; ok && c != nil {
		return c
	}
	if c, ok := r.ByModel[req.Model]; ok && c != nil {
		return c
	}
	if r.Default != nil {
		return r.Default
	}
	for _, c := range r.Clients {
		if c != nil {
			return c
		}
	}
	return nil
}

// Client talks to one OpenAI-compatible endpoint.
type Client struct {
	Endpoint string
	APIKey   string
	HTTP     *http.Client
}

func New(endpoint string) *Client {
	return NewWithKey(endpoint, "")
}

func NewWithKey(endpoint, apiKey string) *Client {
	return &Client{
		Endpoint: endpoint,
		APIKey:   apiKey,
		HTTP:     &http.Client{Timeout: 30 * time.Minute},
	}
}

// Stream performs one streaming completion. It reads SSE lines until
// `data: [DONE]`, accumulating content and tool-call deltas. A cancelled
// context returns (partial response, ErrAborted), never a silent truncation.
func (c *Client) Stream(ctx context.Context, req Request) (*Response, error) {
	var httpResp *http.Response
	for compat := 0; compat < 3; compat++ {
		body, err := requestBody(req, true)
		if err != nil {
			return nil, err
		}
		httpResp, err = c.post(ctx, body)
		if err == nil {
			break
		}
		msg := strings.ToLower(err.Error())
		switch {
		case strings.Contains(msg, "chat_template_kwargs") || strings.Contains(msg, "enable_thinking"):
			if req.Thinking == nil {
				return nil, err
			}
			req.Thinking = nil
		case strings.Contains(msg, "stream_options"):
			if req.NoStreamOptions {
				return nil, err
			}
			req.NoStreamOptions = true
		case strings.Contains(msg, "seed"):
			if req.Seed == 0 {
				return nil, err
			}
			req.Seed = 0
		default:
			return nil, err
		}
	}
	if httpResp == nil {
		return nil, fmt.Errorf("llm: endpoint compatibility retries exhausted")
	}
	defer httpResp.Body.Close()

	resp := &Response{}
	acc := map[int]*toolAcc{}
	finish := ""
	done := false
	sc := bufio.NewScanner(httpResp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue // comments, event: lines, blank keep-alives
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			done = true
			break
		}
		if payload == "" {
			continue
		}
		var chunk streamChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			return resp, fmt.Errorf("llm: malformed SSE chunk: %w", err)
		}
		if chunk.Usage != nil {
			resp.Usage = *chunk.Usage
		}
		if chunk.Error != nil {
			return resp, fmt.Errorf("llm: endpoint stream error: %s", chunk.Error.Message)
		}
		for _, choice := range chunk.Choices {
			resp.Text += choice.Delta.Content
			if req.OnDelta != nil && choice.Delta.Content != "" {
				req.OnDelta(choice.Delta.Content)
			}
			for _, tc := range choice.Delta.ToolCalls {
				acc[tc.Index] = acc[tc.Index].merge(tc)
			}
			if choice.FinishReason != "" {
				finish = choice.FinishReason
			}
		}
	}

	if err := sc.Err(); err != nil {
		if ctx.Err() != nil {
			resp.Partial = true
			resp.FinishReason = finish
			resp.ToolCalls = finalize(acc)
			return resp, ErrAborted
		}
		return resp, fmt.Errorf("llm: reading stream: %w", err)
	}
	if ctx.Err() != nil {
		resp.Partial = true
		resp.FinishReason = finish
		resp.ToolCalls = finalize(acc)
		return resp, ErrAborted
	}
	if !done && finish == "" {
		return resp, fmt.Errorf("llm: stream ended without a completion or [DONE]")
	}
	resp.FinishReason = finish
	resp.ToolCalls = finalize(acc)
	return resp, nil
}

// Complete performs one non-streaming completion. It exists for the small,
// bounded calls (future gotcha summarization); the agent loop always streams.
func (c *Client) Complete(ctx context.Context, req Request) (*Response, error) {
	body, err := requestBody(req, false)
	if err != nil {
		return nil, err
	}
	httpResp, err := c.post(ctx, body)
	if err != nil {
		return nil, err
	}
	defer httpResp.Body.Close()
	var parsed struct {
		Choices []struct {
			Message      Message `json:"message"`
			FinishReason string  `json:"finish_reason"`
		} `json:"choices"`
		Usage Usage `json:"usage"`
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("llm: decoding response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return nil, fmt.Errorf("llm: empty response")
	}
	return &Response{
		Text:         parsed.Choices[0].Message.Content,
		ToolCalls:    parsed.Choices[0].Message.ToolCalls,
		FinishReason: parsed.Choices[0].FinishReason,
		Usage:        parsed.Usage,
	}, nil
}

func (c *Client) post(ctx context.Context, body []byte) (*http.Response, error) {
	url := c.chatURL()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if c.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	httpResp, err := c.HTTP.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ErrAborted
		}
		return nil, fmt.Errorf("llm: %w", err)
	}
	if httpResp.StatusCode != http.StatusOK {
		defer httpResp.Body.Close()
		tail, _ := io.ReadAll(io.LimitReader(httpResp.Body, 4096))
		return nil, fmt.Errorf("llm: endpoint returned %s: %s", httpResp.Status, strings.TrimSpace(string(tail)))
	}
	return httpResp, nil
}

// chatURL accepts both deployment styles: a base such as
// http://host:8080 and an OpenAI-style base that already ends in /v1.
// The config should not need to know which one llama-swap was launched with.
func (c *Client) chatURL() string {
	base := strings.TrimRight(c.Endpoint, "/")
	if strings.HasSuffix(base, "/v1") {
		return base + "/chat/completions"
	}
	return base + "/v1/chat/completions"
}

func requestBody(req Request, stream bool) ([]byte, error) {
	body := map[string]any{
		"model":       req.Model,
		"messages":    req.Messages,
		"temperature": req.Temperature,
		"stream":      stream,
	}
	if stream && !req.NoStreamOptions {
		body["stream_options"] = map[string]any{"include_usage": true}
	}
	if req.Seed != 0 {
		body["seed"] = req.Seed
	}
	if req.MaxTokens > 0 {
		body["max_tokens"] = req.MaxTokens
	}
	if req.Schema != nil {
		name := req.SchemaName
		if name == "" {
			name = "tgate_response"
		}
		switch req.SchemaMode {
		case "json_object":
			body["response_format"] = map[string]any{"type": "json_object"}
		case "guided_json":
			// vLLM/SGLang extension; no response_format.
			body["guided_json"] = json.RawMessage(req.Schema)
		default: // json_schema, including llama.cpp / OpenAI
			body["response_format"] = map[string]any{
				"type": "json_schema",
				"json_schema": map[string]any{
					"name":   name,
					"schema": json.RawMessage(req.Schema),
					"strict": true,
				},
			}
		}
	}
	if req.Thinking != nil {
		// llama.cpp's OpenAI-compatible server reads chat_template_kwargs.
		body["chat_template_kwargs"] = map[string]any{"enable_thinking": *req.Thinking}
	}
	if len(req.Tools) > 0 {
		body["tools"] = req.Tools
		body["tool_choice"] = "auto"
	}
	return json.Marshal(body)
}

type streamChunk struct {
	Choices []struct {
		Delta struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int          `json:"index"`
				ID       string       `json:"id"`
				Type     string       `json:"type"`
				Function FunctionCall `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *Usage `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type toolAcc struct {
	id   string
	typ  string
	name string
	args strings.Builder
}

func (a *toolAcc) merge(delta struct {
	Index    int          `json:"index"`
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}) *toolAcc {
	if a == nil {
		a = &toolAcc{}
	}
	if delta.ID != "" {
		a.id = delta.ID
	}
	if delta.Type != "" {
		a.typ = delta.Type
	}
	a.name += delta.Function.Name
	a.args.WriteString(delta.Function.Arguments)
	return a
}

func finalize(acc map[int]*toolAcc) []ToolCall {
	if len(acc) == 0 {
		return nil
	}
	indexes := make([]int, 0, len(acc))
	for i := range acc {
		indexes = append(indexes, i)
	}
	sort.Ints(indexes)
	out := make([]ToolCall, 0, len(indexes))
	for _, i := range indexes {
		a := acc[i]
		id := a.id
		if id == "" {
			// Some backends omit ids. Tool result messages still need one;
			// synthesize a stable id per call index (not a model capability).
			id = fmt.Sprintf("call_%d", i)
		}
		typ := a.typ
		if typ == "" {
			typ = "function"
		}
		out = append(out, ToolCall{
			ID:       id,
			Type:     typ,
			Function: FunctionCall{Name: a.name, Arguments: a.args.String()},
		})
	}
	return out
}
