// Command fakemodel is an offline OpenAI-compatible SSE endpoint used by the
// demo and crash-test scripts. It is a test double, not a model: it lets the
// harness be exercised end to end without claiming anything about inference
// quality. Production runs point at llama.cpp / llama-swap.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

type request struct {
	Model    string `json:"model"`
	Stream   bool   `json:"stream"`
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
}

var (
	execCalls     atomic.Int64
	initCalls     atomic.Int64
	fixCalls      atomic.Int64
	builderCalls  atomic.Int64
	builderACalls atomic.Int64
	plannerCalls  atomic.Int64
	chunks        = flag.Int("chunks", 4, "number of write chunks the fake executor emits")
	delay         = flag.Duration("delay", time.Second, "delay before executor calls after the first")
	addr          = flag.String("addr", "127.0.0.1:18080", "listen address")
	fixMode       = flag.Bool("fix", false, "script a find -> fix -> confirm cycle instead of a clean phase")
)

func main() {
	flag.Parse()
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"object":"list","data":[{"id":"fake-planner"},{"id":"fake-builder-a"},{"id":"fake-exec"},{"id":"fake-review"},{"id":"fake-builder"}]}`)
	})
	mux.HandleFunc("/v1/chat/completions", handle)
	log.Printf("fakemodel listening on %s (chunks=%d delay=%s)", *addr, *chunks, *delay)
	if err := http.ListenAndServe(*addr, mux); err != nil {
		log.Fatal(err)
	}
}

func handle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	system := ""
	if len(req.Messages) > 0 {
		system = req.Messages[0].Content
	}
	user := ""
	if len(req.Messages) > 1 {
		user = req.Messages[1].Content
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	fl, _ := w.(http.Flusher)

	switch {
	case strings.Contains(req.Model, "planner"):
		if plannerCalls.Add(1)%2 == 1 {
			target := planTarget(user)
			if target == "" {
				sendText(w, fl, "no target path in prompt")
				return
			}
			sendTool(w, fl, "write", map[string]any{
				"path": target, "mode": "write", "content": plannerPlan,
			})
			return
		}
		sendText(w, fl, "sprint plan written")
	case strings.Contains(req.Model, "exec"):
		if *fixMode {
			if strings.Contains(user, "Fix cycle attempt") {
				if fixCalls.Add(1) == 1 {
					sendTool(w, fl, "edit", map[string]any{
						"path": "main.go",
						"old":  `func main() { println("ok") }`,
						"new":  `func main() { println("fixed") }`,
					})
					return
				}
				sendText(w, fl, "fix applied")
				return
			}
			if initCalls.Add(1) == 1 {
				sendTool(w, fl, "write", map[string]any{
					"path": "main.go", "mode": "write",
					"content": "package main\n\nfunc main() { println(\"ok\") }\n",
				})
				return
			}
			sendText(w, fl, "executor finished")
			return
		}
		n := int(execCalls.Add(1))
		if n > 1 && *delay > 0 {
			time.Sleep(*delay)
		}
		if n <= *chunks {
			content := chunkContent(n, *chunks)
			mode := "write"
			if n > 1 {
				mode = "append"
			}
			sendTool(w, fl, "write", map[string]any{
				"path": "main.go", "mode": mode, "content": content,
			})
			return
		}
		sendText(w, fl, "executor finished")
	case strings.Contains(req.Model, "builder-a"):
		if builderACalls.Add(1)%2 == 1 {
			target, gap := builderAPaths(user)
			if target == "" || gap == "" {
				sendText(w, fl, "builder A paths missing")
				return
			}
			sendTwoWrites(w, fl, target, gap)
			return
		}
		sendText(w, fl, "phase plan written")
	case strings.Contains(req.Model, "builder"):
		if *fixMode {
			if builderCalls.Add(1) == 1 {
				path := artifactPath(user)
				sendTool(w, fl, "write", map[string]any{
					"path": path, "mode": "write",
					"content": "# Fix plan — F1\n\nApply inside the declared path only.\n\n" +
						"FILE: main.go\nOLD:\n" + "```\nfunc main() { println(\"ok\") }\n```\n" +
						"NEW:\n" + "```\nfunc main() { println(\"fixed\") }\n```\n",
				})
				return
			}
			sendText(w, fl, "fix plan written")
			return
		}
		sendText(w, fl, "fix plan written")
	case strings.Contains(req.Model, "review"):
		if *fixMode {
			finding := `{"areas_reviewed":["lifecycle","error handling"],"findings":[{"id":"F1","severity":"major","confidence":"high","location":"main.go:3","claim":"main only prints ok","evidence":"func main() has no guard beyond println(ok)"}]}`
			switch {
			case strings.Contains(system, "adjudication pass"):
				sendText(w, fl, finding)
			case strings.Contains(system, "confirmation-scoped"):
				sendText(w, fl, `{"confirmations":[{"finding_id":"F1","status":"resolved"}],"new_findings":[]}`)
			default:
				sendText(w, fl, finding)
			}
			return
		}
		switch {
		case strings.Contains(system, "adjudication pass"):
			sendText(w, fl, `{"areas_reviewed":["lifecycle"],"findings":[]}`)
		case strings.Contains(system, "confirmation-scoped"):
			sendText(w, fl, `{"confirmations":[],"new_findings":[]}`)
		default:
			sendText(w, fl, `{"areas_reviewed":["lifecycle","error handling"],"findings":[]}`)
		}
	default:
		sendText(w, fl, "unknown model")
	}
}

// artifactPath pulls the path Builder B was told to write from the prompt.
func artifactPath(prompt string) string {
	i := strings.Index(prompt, "`")
	if i < 0 {
		return ""
	}
	rest := prompt[i+1:]
	j := strings.Index(rest, "`")
	if j < 0 {
		return ""
	}
	return rest[:j]
}

func planTarget(prompt string) string {
	const marker = "Write the file to `"
	i := strings.Index(prompt, marker)
	if i < 0 {
		return ""
	}
	rest := prompt[i+len(marker):]
	j := strings.Index(rest, "`")
	if j < 0 {
		return ""
	}
	return rest[:j]
}

const plannerPlan = "```tgate:plan\n" +
	"paths = [\"main.go\", \"main_test.go\"]\n" +
	"create = [\"main.go\", \"main_test.go\"]\n" +
	"modify = []\n" +
	"depends_on = []\n" +
	"exit_criteria = [\"go build . succeeds\", \"go test . succeeds\"]\n" +
	"```\n\n" +
	"Create a small Go program with one function and a table-driven test. " +
	"The executor writes source; the reviewer checks it against this plan.\n"

func chunkContent(n, total int) string {
	var b strings.Builder
	if n == 1 {
		b.WriteString("package main\n\nfunc main() {\n")
	}
	for i := 0; i < 160; i++ {
		fmt.Fprintf(&b, "\tprintln(\"chunk %d line %d padding padding padding\")\n", n, i)
	}
	if n == total {
		b.WriteString("}\n")
	}
	return b.String()
}

func sendText(w http.ResponseWriter, fl http.Flusher, text string) {
	chunk := map[string]any{"choices": []any{map[string]any{
		"delta":         map[string]any{"content": text},
		"finish_reason": "stop",
	}}}
	send(w, fl, chunk)
	fmt.Fprint(w, "data: [DONE]\n\n")
	fl.Flush()
}

func sendTool(w http.ResponseWriter, fl http.Flusher, name string, args map[string]any) {
	argsJSON, _ := json.Marshal(args)
	chunk := map[string]any{"choices": []any{map[string]any{
		"delta": map[string]any{"tool_calls": []any{map[string]any{
			"index": 0,
			"id":    "call_demo",
			"type":  "function",
			"function": map[string]any{
				"name":      name,
				"arguments": string(argsJSON),
			},
		}}},
		"finish_reason": "tool_calls",
	}}}
	send(w, fl, chunk)
	fmt.Fprint(w, "data: [DONE]\n\n")
	fl.Flush()
}

func send(w http.ResponseWriter, fl http.Flusher, v any) {
	blob, err := json.Marshal(v)
	if err != nil {
		log.Printf("marshal: %v", err)
		return
	}
	fmt.Fprintf(w, "data: %s\n\n", blob)
	fl.Flush()
}

const builderAPhase = "```tgate:plan\npaths = [\"main.go\"]\ncreate = [\"main.go\"]\nmodify = []\ndepends_on = []\nexit_criteria = [\"go build . succeeds\", \"go test . succeeds\"]\n```\n\nDetailed phase plan: create main.go with a small function and a test.\n"

func builderAPaths(prompt string) (target, gap string) {
	target = pathAfter(prompt, "Write the phase plan to ")
	gap = pathAfter(prompt, "gap report to")
	return target, gap
}

func pathAfter(prompt, marker string) string {
	i := strings.Index(prompt, marker)
	if i < 0 {
		return ""
	}
	start := strings.IndexByte(prompt[i+len(marker):], '`')
	if start < 0 {
		return ""
	}
	rest := prompt[i+len(marker)+start+1:]
	end := strings.IndexByte(rest, '`')
	if end < 0 {
		return ""
	}
	return rest[:end]
}

func sendTwoWrites(w http.ResponseWriter, fl http.Flusher, target, gap string) {
	args1, _ := json.Marshal(map[string]any{"path": target, "mode": "write", "content": builderAPhase})
	args2, _ := json.Marshal(map[string]any{"path": gap, "mode": "write", "content": `{"areas_reviewed":["source reality"],"findings":[]}`})
	chunk := map[string]any{"choices": []any{map[string]any{
		"delta": map[string]any{"tool_calls": []any{
			map[string]any{"index": 0, "id": "call_plan", "type": "function", "function": map[string]any{"name": "write", "arguments": string(args1)}},
			map[string]any{"index": 1, "id": "call_gap", "type": "function", "function": map[string]any{"name": "write", "arguments": string(args2)}},
		}},
		"finish_reason": "tool_calls",
	}}}
	send(w, fl, chunk)
	fmt.Fprint(w, "data: [DONE]\n\n")
	fl.Flush()
}
