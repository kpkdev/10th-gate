# Deployment profile — llama.cpp / llama-swap

T0.3 is **optional deployment tuning**, not a v0.0 requirement (dropped by
owner decision on 2026-11-19). It was executed against the rig and currently
fails to keep the Executor resident; the observation and fix direction are
below. Treat this as guidance if residency matters later, not as a blocker.

## Observed on the rig (2026-11-19)

Endpoint `http://<rig-ip>:11434`, Executor `qwen36-coder-q5`, Reviewer
`qwen38`, both `ttl: 0`. After a real phase, `/running` showed only
`qwen38`; `qwen36-coder-q5` was `unloaded`. The llama-swap log states why:

```
matrix: model=qwen38 set=concurrent dsl="(q | v | m) & o" evict=[qwen36-coder-q5] target=[gemma12-orchestrator qwen38] cost=30
```

The matrix/group policy, not the per-model TTL, evicts the Executor when the
Reviewer loads. The deployment must change so the two are allowed to coexist;
the harness code cannot fix this, and a prompt must not try to.

Concretely: change the llama-swap matrix expression / group membership so the
Executor and Reviewer are in concurrent groups, each mapped to its own card
(for example via `--tensor-split` / `--main-gpu` in their `cmd`). The
`ttl: 0` setting is necessary but not sufficient. After editing, repeat the
verification:

1. Call the Executor via `/v1/chat/completions`.
2. Call the Reviewer.
3. Call the Executor again.
4. `GET /running` must still list the Executor; `/v1/models` must show it
   `loaded`, and the llama-swap log must not contain an `evict=[...executor]`
   line.

If the Executor is evicted, that is the T0.3 failure; report the matrix line
and fix the deployment profile.

## Target

- One OpenAI-compatible endpoint (llama-swap) in front of llama.cpp.
- The Executor model stays resident on card 1. It is the most frequently
  called role (every chunk, every fix application); the keystone spike
  measured a ~6 s swap, so removing the most common swap is the cheapest
  wall-time win.
- Thinking models (Planner/Builder A/Reviewer) rotate through card 2. Their
  swaps are the 1–5% noise the spike measured.
- Detection and adjudication use the same Reviewer model, sequentially, so
  they stay resident between the two passes and cost zero swaps.

## Shape (adjust names and paths to your rig)

```yaml
# llama-swap config.yaml — example only. Verify keys against your version.
healthCheckTimeout: 120
models:
  "executor":
    cmd: >
      /opt/llama.cpp/build/bin/llama-server
      --host 127.0.0.1 --port ${PORT}
      -m /models/qwen-coder-fast-Q6_K.gguf
      --n-gpu-layers 99
      --tensor-split 1,0
      --jinja
    ttl: 0                    # never unload: Executor is pinned hot
    checkEndpoint: /health

  "reviewer":
    cmd: >
      /opt/llama.cpp/build/bin/llama-server
      --host 127.0.0.1 --port ${PORT}
      -m /models/qwen-thinking-Q6_K.gguf
      --n-gpu-layers 99
      --tensor-split 0,1
      --jinja
    ttl: 300

  "planner":
    cmd: >
      /opt/llama.cpp/build/bin/llama-server
      --host 127.0.0.1 --port ${PORT}
      -m /models/ornith-thinking-Q6_K.gguf
      --n-gpu-layers 99
      --tensor-split 0,1
      --jinja
    ttl: 300
```

Assign these names in `tgate.toml`:

```toml
[models]
executor = "executor"
reviewer = "reviewer"
builder_b = "reviewer"   # or a third model; same endpoint is fine
planner = "planner"
```

`[llm] endpoint = "http://127.0.0.1:8080"` points at llama-swap, not at an
individual llama-server port. `structured_output = "auto"` tries the findings
JSON schema as `response_format`, then `json_object`, then the line protocol;
llama.cpp starts with GBNF. Explicit modes are `json_schema`, `json_object`,
`guided_json` and `line`, all through the same validator. A hosted provider
that needs a bearer token sets `api_key_env`; it must also support tool calls.
See `docs/PROVIDERS.md`.

## Optional verification

1. Start llama-swap with the profile. Wait for its health check.
2. Call the Executor twice through `curl` (or run one phase) with a gap.
3. Confirm the Executor is resident across calls: the second call must not
   trigger a model load, and the llama-swap log must show no unload between
   them. Some llama-swap versions expose `/running`; check yours.
4. `curl` the Reviewer, then the Executor again: the Reviewer swap may occur,
   but the Executor must not reload.
5. Record the observed swap times next to the 6 s spike number in the sprint
   history.

If the Executor is evicted anyway, the usual causes are a different `group`
with `exclusive: true`, a non-zero `ttl`, or a second model configured with
the same GPU split. Fix the deployment profile; do not work around it in
prompts.

## Local/offline runs

`demo/fakemodel` implements the same wire protocol for tests and demos
(`./scripts/demo.sh`). It is a scripted double, not a model. Never point a
real sprint at it and report model quality results.
