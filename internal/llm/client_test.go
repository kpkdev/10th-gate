package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStreamAccumulatesContentToolsAndUsage(t *testing.T) {
	var gotBody map[string]any
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blob, _ := io.ReadAll(r.Body)
		mu.Lock()
		_ = json.Unmarshal(blob, &gotBody)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		chunks := []string{
			`{"choices":[{"delta":{"content":"Hel"}}]}`,
			`{"choices":[{"delta":{"content":"lo"}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read","arguments":"{\"path\":"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"main.go\"}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`,
			`[DONE]`,
		}
		for _, c := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", c)
			fl.Flush()
		}
	}))
	defer srv.Close()

	c := New(srv.URL)
	thinking := true
	var deltas []string
	resp, err := c.Stream(context.Background(), Request{
		Model:       "m",
		Messages:    []Message{{Role: "user", Content: "hi"}},
		Temperature: 0.3,
		Seed:        42,
		Schema:      []byte(`{"type":"object"}`),
		Thinking:    &thinking,
		OnDelta:     func(s string) { deltas = append(deltas, s) },
		Tools: []ToolDef{{Type: "function", Function: FunctionDef{
			Name: "read", Description: "read", Parameters: json.RawMessage(`{"type":"object"}`),
		}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "Hello" {
		t.Fatalf("text %q", resp.Text)
	}
	if strings.Join(deltas, "") != "Hello" || len(deltas) != 2 {
		t.Fatalf("deltas %q", deltas)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("tool calls: %+v", resp.ToolCalls)
	}
	if resp.ToolCalls[0].ID != "call_1" || resp.ToolCalls[0].Function.Name != "read" {
		t.Fatalf("tool call: %+v", resp.ToolCalls[0])
	}
	if resp.ToolCalls[0].Function.Arguments != `{"path":"main.go"}` {
		t.Fatalf("arguments: %q", resp.ToolCalls[0].Function.Arguments)
	}
	if resp.Usage.TotalTokens != 7 || resp.FinishReason != "tool_calls" {
		t.Fatalf("usage/finish: %+v", resp)
	}

	mu.Lock()
	defer mu.Unlock()
	if _, ok := gotBody["response_format"]; !ok {
		t.Fatal("schema was not sent as response_format")
	}
	if gotBody["seed"].(float64) != 42 {
		t.Fatalf("seed: %v", gotBody["seed"])
	}
	ctk, _ := gotBody["chat_template_kwargs"].(map[string]any)
	if ctk["enable_thinking"] != true {
		t.Fatalf("thinking: %v", gotBody["chat_template_kwargs"])
	}
	if _, ok := gotBody["stream_options"]; !ok {
		t.Fatal("stream_options missing")
	}
}

func TestStreamAbortKeepsPartial(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial text\"}}]}\n\n")
		fl.Flush()
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-started
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	c := New(srv.URL)
	resp, err := c.Stream(ctx, Request{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})
	if !errors.Is(err, ErrAborted) {
		t.Fatalf("want ErrAborted, got %v", err)
	}
	if resp == nil || resp.Text != "partial text" || !resp.Partial {
		t.Fatalf("partial content lost: %+v", resp)
	}
}

func TestHTTPErrorSurfacesBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "model exploded", http.StatusInternalServerError)
	}))
	defer srv.Close()
	_, err := New(srv.URL).Stream(context.Background(), Request{Model: "m"})
	if err == nil || !strings.Contains(err.Error(), "model exploded") {
		t.Fatalf("got %v", err)
	}
}

func TestMalformedChunkIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {not json}\n\n")
	}))
	defer srv.Close()
	_, err := New(srv.URL).Stream(context.Background(), Request{Model: "m"})
	if err == nil || !strings.Contains(err.Error(), "malformed SSE") {
		t.Fatalf("got %v", err)
	}
}

func TestChatURLAcceptsBothDeploymentStyles(t *testing.T) {
	cases := map[string]string{
		"http://host:8080":     "http://host:8080/v1/chat/completions",
		"http://host:8080/":    "http://host:8080/v1/chat/completions",
		"http://host:8080/v1":  "http://host:8080/v1/chat/completions",
		"http://host:8080/v1/": "http://host:8080/v1/chat/completions",
	}
	for in, want := range cases {
		if got := New(in).chatURL(); got != want {
			t.Fatalf("%s: got %s want %s", in, got, want)
		}
	}
}

func TestComplete(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		blob, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(blob, &body)
		if body["stream"] != false {
			t.Errorf("Complete must not stream: %v", body["stream"])
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{"total_tokens":2}}`)
	}))
	defer srv.Close()
	resp, err := New(srv.URL).Complete(context.Background(), Request{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "done" || resp.Usage.TotalTokens != 2 {
		t.Fatalf("got %+v", resp)
	}
}

func TestStreamRetriesWithoutUnsupportedStreamOptions(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blob, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(blob, &body)
		mu.Lock()
		bodies = append(bodies, body)
		n := len(bodies)
		mu.Unlock()
		if n == 1 {
			http.Error(w, `{"error":{"message":"unsupported stream_options"}}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		w.(http.Flusher).Flush()
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	c := New(srv.URL)
	resp, err := c.Stream(context.Background(), Request{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "ok" {
		t.Fatalf("text %q", resp.Text)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("requests=%d", len(bodies))
	}
	if _, ok := bodies[1]["stream_options"]; ok {
		t.Fatal("stream_options was not dropped on retry")
	}
}

func TestRequestBodySchemaModes(t *testing.T) {
	schema := []byte(`{"type":"object"}`)
	obj, _ := requestBody(Request{Model: "m", Schema: schema, SchemaMode: "json_object"}, false)
	var body map[string]any
	_ = json.Unmarshal(obj, &body)
	if body["response_format"].(map[string]any)["type"] != "json_object" {
		t.Fatalf("json_object: %s", obj)
	}
	guided, _ := requestBody(Request{Model: "m", Schema: schema, SchemaMode: "guided_json"}, false)
	body = nil
	_ = json.Unmarshal(guided, &body)
	if _, ok := body["guided_json"]; !ok {
		t.Fatalf("guided_json: %s", guided)
	}
	if _, ok := body["response_format"]; ok {
		t.Fatalf("guided_json should not send response_format: %s", guided)
	}
}

func TestAPIKeyBearerHeader(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		w.(http.Flusher).Flush()
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	c := NewWithKey(srv.URL, "sk-test")
	if _, err := c.Stream(context.Background(), Request{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}}); err != nil {
		t.Fatal(err)
	}
	if got != "Bearer sk-test" {
		t.Fatalf("authorization = %q", got)
	}
}

type recordingStreamer struct {
	name string
	seen *string
}

func (r *recordingStreamer) Stream(ctx context.Context, req Request) (*Response, error) {
	if r.seen != nil {
		*r.seen = r.name
	}
	return &Response{Text: r.name}, nil
}

func TestRoleRouterPrefersRoleThenModel(t *testing.T) {
	seen := ""
	planner := &recordingStreamer{name: "planner", seen: &seen}
	exec := &recordingStreamer{name: "exec", seen: &seen}
	router := &RoleRouter{
		Clients: map[string]Streamer{"planner": planner, "executor": exec},
		ByModel: map[string]Streamer{"qwen38": planner},
		Default: exec,
	}
	resp, _ := router.Stream(context.Background(), Request{Role: "planner", Model: "qwen38"})
	if resp.Text != "planner" || seen != "planner" {
		t.Fatalf("role routing: %+v seen=%s", resp, seen)
	}
	resp, _ = router.Stream(context.Background(), Request{Role: "unknown", Model: "qwen38"})
	if resp.Text != "planner" || seen != "planner" {
		t.Fatalf("model routing: %+v seen=%s", resp, seen)
	}
	resp, _ = router.Stream(context.Background(), Request{Model: "other"})
	if resp.Text != "exec" || seen != "exec" {
		t.Fatalf("default routing: %+v seen=%s", resp, seen)
	}
}

// A spec-compliant server may split one event across several data: lines;
// the client must reassemble them (joined with \n) before parsing.
func TestStreamMultiLineDataEvent(t *testing.T) {
	// One JSON event split across two data: lines (between tokens).
	line1 := `{"choices":[{"delta":{"content":"{\"ok\":true}"},`
	line2 := `"finish_reason":"stop"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n", line1)
		fmt.Fprintf(w, "data: %s\n", line2)
		fmt.Fprint(w, "\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	c := New(srv.URL)
	resp, err := c.Stream(context.Background(), Request{Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatalf("multi-line data event failed: %v", err)
	}
	if resp.Text != `{"ok":true}` {
		t.Fatalf("text = %q", resp.Text)
	}
}

// A compatibility retry that drops the seed must report it, so the logged
// review reflects what was actually sent.
func TestStreamDroppedSeedIsReported(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, hasSeed := body["seed"]; hasSeed {
			http.Error(w, "seed not supported", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	c := New(srv.URL)
	resp, err := c.Stream(context.Background(), Request{Model: "m", Seed: 42, Messages: []Message{{Role: "user", Content: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.DroppedOptions) != 1 || resp.DroppedOptions[0] != "seed" {
		t.Fatalf("dropped = %v, want [seed]", resp.DroppedOptions)
	}
	if calls != 2 {
		t.Fatalf("calls = %d", calls)
	}
}
