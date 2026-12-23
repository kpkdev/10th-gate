// Package capabilities records what an endpoint/model can actually do. The
// doctor probes; the pipeline only reads cached evidence.
package capabilities

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tgate/internal/config"
	"tgate/internal/llm"
)

type Entry struct {
	Role        string    `json:"role"`
	Endpoint    string    `json:"endpoint"`
	Model       string    `json:"model"`
	ModelsOK    bool      `json:"models_ok"`
	ChatOK      bool      `json:"chat_ok"`
	ToolsOK     bool      `json:"tools_ok"`
	SchemaModes []string  `json:"schema_modes"`
	Error       string    `json:"error,omitempty"`
	CheckedAt   time.Time `json:"checked_at"`
}

type Cache map[string]Entry

func cachePath() (string, error) {
	dir, err := config.GlobalDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "capabilities.json"), nil
}

func Load() (Cache, error) {
	path, err := cachePath()
	if err != nil {
		return Cache{}, err
	}
	blob, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Cache{}, nil
		}
		return nil, err
	}
	var c Cache
	if err := json.Unmarshal(blob, &c); err != nil {
		return nil, err
	}
	return c, nil
}

func Save(c Cache) error {
	path, err := cachePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	blob, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(blob, '\n'), 0o644)
}

// CheckRole rejects a known-broken cached transport before a sprint starts.
func CheckRole(c Cache, role, endpoint, model string) error {
	e, ok := c[role]
	if !ok || e.Endpoint != endpoint || e.Model != model {
		return nil
	}
	if !e.ChatOK {
		return fmt.Errorf("tgate: doctor recorded a failed chat probe for %s (%s at %s): %s", role, model, endpoint, e.Error)
	}
	return nil
}

func Probe(ctx context.Context, role, endpoint, apiKey, model string) Entry {
	e := Entry{Role: role, Endpoint: endpoint, Model: model, CheckedAt: time.Now().UTC()}
	if model == "" {
		e.Error = "no model configured"
		return e
	}
	models, err := fetchModels(ctx, endpoint, apiKey)
	if err == nil {
		e.ModelsOK = modelIn(models, model)
		if !e.ModelsOK {
			e.Error = "model not listed by /models"
		}
	} else {
		e.Error = "models: " + err.Error()
	}
	client := llm.NewWithKey(endpoint, apiKey)
	resp, err := client.Stream(ctx, llm.Request{
		Model: model, Temperature: 0, MaxTokens: 256,
		Messages: []llm.Message{{Role: "user", Content: "Reply with exactly: ok"}},
	})
	if err != nil {
		e.Error = "chat: " + err.Error()
		return e
	}
	e.ChatOK = strings.TrimSpace(resp.Text) != ""
	if !e.ChatOK {
		e.Error = "chat returned empty text"
	}
	// Tool probe: a model is allowed to decline, so this is evidence, not a gate.
	toolResp, toolErr := client.Stream(ctx, llm.Request{
		Model: model, Temperature: 0, MaxTokens: 256,
		Messages: []llm.Message{{Role: "user", Content: "Call the ping tool with value=1. Do not answer in prose."}},
		Tools: []llm.ToolDef{{Type: "function", Function: llm.FunctionDef{
			Name: "ping", Description: "ping",
			Parameters: json.RawMessage(`{"type":"object","properties":{"value":{"type":"integer"}},"required":["value"]}`),
		}}},
	})
	e.ToolsOK = toolErr == nil && toolResp != nil && len(toolResp.ToolCalls) > 0
	for _, mode := range []string{"json_schema", "json_object", "guided_json", "line"} {
		if mode == "line" {
			e.SchemaModes = append(e.SchemaModes, mode) // transport always exists
			continue
		}
		resp, err := client.Stream(ctx, llm.Request{
			Model: model, Temperature: 0, MaxTokens: 256,
			Schema:     []byte(`{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"],"additionalProperties":false}`),
			SchemaName: "doctor", SchemaMode: mode,
			Messages: []llm.Message{{Role: "user", Content: `Return JSON {"ok":true}.`}},
		})
		// A backend that accepts but ignores response_format returns prose
		// with err == nil; only record the mode when the answer actually
		// conforms to the schema, otherwise the cache holds false evidence.
		if err == nil && schemaProbeOK(resp) {
			e.SchemaModes = append(e.SchemaModes, mode)
		}
	}
	return e
}

func schemaProbeOK(resp *llm.Response) bool {
	if resp == nil {
		return false
	}
	var parsed struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(resp.Text)), &parsed); err != nil {
		return false
	}
	return parsed.OK
}

func fetchModels(ctx context.Context, endpoint, apiKey string) ([]string, error) {
	url := strings.TrimRight(endpoint, "/")
	if !strings.HasSuffix(url, "/v1") {
		url += "/v1"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/models", nil)
	if err != nil {
		return nil, err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %s", resp.Status)
	}
	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		out = append(out, m.ID)
	}
	return out, nil
}

func modelIn(models []string, model string) bool {
	for _, m := range models {
		if m == model {
			return true
		}
	}
	return false
}
