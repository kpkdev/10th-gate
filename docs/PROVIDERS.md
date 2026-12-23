# Providers and OpenAI-compatible endpoints

tgate speaks one protocol: OpenAI-compatible `POST /v1/chat/completions` with
SSE. It does not use a provider SDK. Any endpoint that implements that
protocol **and tool calls** can run a sprint.

## Minimal config

```toml
[llm]
endpoint = "https://api.deepseek.com/v1"
structured_output = "auto"
api_key_env = "DEEPSEEK_API_KEY"
max_tokens = 8192
```

`api_key_env` is read at process start and sent as
`Authorization: Bearer <key>`. A literal `api_key` in the config is refused
at load and at run time, so keys never land in a versioned file. For a local
no-auth server, omit both.

## Structured output modes

`structured_output = "auto"` tries:

1. `json_schema` — standard OpenAI `response_format.json_schema` with
   `strict: true` (also llama.cpp, vLLM, LM Studio).
2. `json_object` — `response_format.type = "json_object"` with the schema
   described in the prompt (DeepSeek, Mistral, many others).
3. `line` — strict text line protocol, no structured-output field. Works on
   almost anything that can follow instructions.

Explicit modes: `json_schema`, `json_object`, `guided_json` (vLLM/SGLang
`guided_json` field), `line`, and `require` (alias for `json_schema`).

A format-level rejection falls through to the next mode and logs
`schema_fallback`; a validation failure gets one regeneration in the same
mode, then stops. Schema grammar errors from llama.cpp (`peg-native`) go
straight to `line`.

## Compatibility matrix

| Backend | Structured output | Tools | Notes |
|---|---|---|---|
| OpenAI | `json_schema` | yes | auth via `api_key_env`; `reasoning_effort` not sent |
| DeepSeek | `json_object` | yes | reasoner has no enable-thinking flag |
| Mistral | `json_object` | yes | `seed` may be rejected; dropped on retry |
| Z.ai / GLM | `json_object` or `json_schema` | yes | use `auto` |
| Qwen / DashScope | `json_schema` or `json_object` | yes | `auto` |
| OpenRouter | `json_schema` / `json_object` | depends on model | DeepSeek Pro passed; auth via `OPENROUTER_API_KEY` |
| vLLM / SGLang | `json_schema` or `guided_json` | yes | set `guided_json` explicitly if needed |
| llama.cpp / llama-swap | `json_schema` then `line` | yes | `peg-native` fallback |
| Ollama | `line` (safe) | varies | OpenAI compatibility layer |

## Optional fields

Some endpoints reject optional OpenAI fields. tgate retries without them when
the error names the field:

- `chat_template_kwargs` / `enable_thinking` — llama.cpp-specific thinking flag
- `stream_options` — usage-in-stream extension
- `seed` — not universally supported

`max_tokens` is only sent when configured non-zero.

## Tool calls are required

The Executor, Builder A/B and Reviewer use tools (`read`, `write`, `edit`,
`glob`, `grep`, `run_command`). A chat endpoint without OpenAI tool calling
cannot run a sprint; it will fail clearly at the first tool turn. It is not a
schema-mode problem.

## Verify an endpoint before a sprint

```bash
tgate eval-review --cases evals/cases --endpoint https://api.example/v1 \
  --reviewer model-name --max-tokens 4096
```

Set `DEEPSEEK_API_KEY` (or the matching `api_key_env`) in the environment.
The eval exercises detection, adjudication, and the configured fallback path
without running a full sprint.


## Smoke-test status

See `docs/PROVIDERS-SMOKE.md`. The scripted compatibility matrix and local
llama.cpp/qwen passed. Hosted providers were not called because no API keys
were present; the auth and fallback paths are unit-tested but not yet proven
against each vendor.
