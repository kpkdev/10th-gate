# Provider compatibility smoke test

Date: 2026-11-19.

A temporary OpenRouter key was supplied for this smoke test. It was used
only through the environment (`OPENROUTER_API_KEY`), never written to the
repository or config. The local rig and a scripted OpenAI-compatible server
were also used.

## Scripted provider matrix

`evals/mock_provider.py` emulates an OpenAI-compatible SSE endpoint with
configurable rejections and bearer auth. Command:

```bash
cd /tmp/tgate-provider-smoke
MOCK_KEY=test-key /tmp/tgate-bin eval-review \
  --case nil-deref \
  --cases /path/to/tgate/evals/cases \
  --reviewer mock --max-tokens 4096
```

| Mode | Server behaviour | Result |
|---|---|---|
| A | `json_schema` + bearer auth | recall 1/1, no fallback |
| B | rejects `response_format json_schema` | fell back to `json_object`; recall 1/1 |
| C | rejects `json_schema` and `json_object` | fell back to `line`; recall 1/1 |
| D | rejects `chat_template_kwargs` and `stream_options` | retried without both; recall 1/1 |

Fallback evidence is in the eval event logs (`schema_fallback` events); the
archived results under `docs/evidence/providers-smoke/` were removed in the
v0.0.1 privacy scrub. Re-run against `nil-deref` to reproduce the mechanics.

## Local llama.cpp/qwen

`qwen38` on the local rig, after the strict-schema change:

```
<private-fixture>  verdict=FAILED detected=6 confirmed=4
expected=1 matched=1 fp=3 recall=1.00 precision=0.25
```

The fixture was removed from the public repo in the v0.0.1 privacy scrub;
re-run against `nil-deref` to reproduce. This confirms the schema change did
not break llama.cpp.

## Hosted smoke via OpenRouter

Endpoint `https://openrouter.ai/api/v1`, bearer auth, `structured_output =
"auto"`, temp 0.4 where set.

| Model | Result |
|---|---|
| `deepseek/deepseek-v4-pro-0813` | **works**: 5 detected, 4 confirmed, recall 1/1, precision 0.25 |
| `deepseek/deepseek-v4.1-flash` | transport/auth worked; 0 findings (degenerate-empty) |
| `z-ai/glm-5.3-flash` | transport/auth worked; 0 findings |
| `z-ai/glm-5.3-prime` | transport/auth worked; returned `"I"` and was rejected as malformed |
| `mistralai/mistral-large-4-0` | not completed within the smoke time budget |
| `qwen/qwen3.8-flash` | not completed within the smoke time budget |

So OpenRouter transport, bearer auth and schema mode are proven with a real
hosted provider. Model quality varies sharply; that is a model choice issue,
not a protocol issue.

## Bugs found and fixed during the hosted smoke

- The adjudication pass was temporarily sending the **confirmation** schema;
  it now always sends the review schema.
- Models commonly cite ranges (`path:57-63`); these are now normalized to the
  start line before semantic validation instead of failing.

## Remaining not tested

Mistral, Qwen, and the other hosted providers were not completed. Their auth
and fallback paths are unit-tested, but a real run per provider is still
needed before claiming support. To do that:

```bash
export DEEPSEEK_API_KEY=...
tgate eval-review --cases evals/cases \
  --endpoint https://api.deepseek.com/v1 \
  --reviewer deepseek-chat
```

Expected sequence on a provider without JSON Schema: one `schema_fallback`
from `json_schema` to `json_object`, then normal scoring. If it rejects both,
the next event is `json_object` → `line`.
