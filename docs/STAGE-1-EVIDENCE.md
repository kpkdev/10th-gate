# Stage 1 evidence — v0.0 slice

Local environment: **go1.27.4 darwin/arm64** (2026-11-19). The plan's T0.1 was
run here; no scaffold compile fixups were needed beyond adding a `go.sum`.

## Commands

```bash
GOCACHE=/tmp/tgate-gocache GOMODCACHE=/tmp/tgate-modcache GOSUMDB=off go mod tidy
GOCACHE=/tmp/tgate-gocache GOMODCACHE=/tmp/tgate-modcache GOSUMDB=off go build ./...
GOCACHE=/tmp/tgate-gocache GOMODCACHE=/tmp/tgate-modcache GOSUMDB=off go vet ./...
GOCACHE=/tmp/tgate-gocache GOMODCACHE=/tmp/tgate-modcache GOSUMDB=off go test ./...
```

All green. The cache/module-cache overrides are sandbox workarounds for this
machine only; on the rig the plain commands are the contract.

## T0.2 — smoke

A hand-written `tgate-output/sprint_1/events.jsonl` and `tgate.toml`
(checked in) were used:

```
$ tgate log --sprint 1
   1  sprint_start      ph=0  role=-          {"mode":"precise","schema_version":"0.2","sprint":1}
   2  phase_start       ph=1  role=-          sprint_1_phase_1.md
   3  stage             ph=1  role=-          PLANNING -> EXECUTING kind=initial attempt=<nil>
   4  gate_result       ph=1  role=-          compile exit=0 passed=true 12ms
   5  verdict           ph=1  role=-          PASSED blocking=[] stage=review
   6  phase_end         ph=1  role=-          passed=true verdict=PASSED attempts=0
--- events=6 phase=1 stage=EXECUTING chunks=0 gate_failures=0 last_verdict=PASSED paused=false

$ tgate review-temp 0.4 --sprint 1
detection_temp=0.40 queued for the next review pass (sprint 1): tgate-output/sprint_1/turn_control.json
$ tgate review-temp 9.0 --sprint 1
Error: temperature must be a number in [0, 2]
```

## Offline end-to-end demo

`./scripts/demo.sh` builds `tgate` plus `demo/fakemodel` (a scripted
OpenAI-compatible SSE endpoint), creates a scratch Go project, and runs one
phase through executor → scope check → gates → detection → verdict. The fake
endpoint proves harness mechanics only; it is not evidence about inference
quality.

Observed 2026-11-19:

- 58 events, `sprint_end` present, `main.go` is **33,510 bytes / 644 lines**.
- Executor wrote it in **4 chunks**; `tgate log` derived `chunks=4`.
- Both configured gates ran and passed (`go build .`, `go test .`).
- Review: detection temp 0.8 resolved from the schedule, seed 7, attestation
  `["lifecycle","error handling"]`, empty confirmed set, verdict derived
  `PASSED`, `degenerate_empty=1` recorded in metrics.
- Wall split recorded: generation 4027 ms, gates 256 ms, reviews 4 ms,
  total 4500 ms (the 1 s delays are the scripted endpoint, not the harness).

## Find → fix → confirm demo

`./scripts/fix-demo.sh` starts the scripted endpoint in fix mode: detection
reports F1 (major) at `main.go:3`, adjudication confirms it, the verdict is
derived FAILED, Builder B writes a fix plan into
`tgate-output/sprint_1/artifacts/fix_plan_phase_1_attempt_1.md`, the Executor
applies the exact `old`/`new` patch, the gates re-run green, the confirmation
pass reports `F1 | resolved`, and the derived verdict becomes PASSED.

Observed 2026-11-19: 84 events, `fix_cycles=1`, `attempts=1`,
`last_verdict=PASSED`, `main.go` contains `println("fixed")`. The stage
sequence in the log is `REVIEWING -> FIX_B -> EXECUTING -> GATE_SOFT ->
CONFIRMING -> NEXT_PHASE`, with the review's FAILED verdict preceding the
fix plan. This is harness wiring evidence, not model-quality evidence.

## Flagship crash demo

`./scripts/demo.sh --crash`:

1. Run starts, executor writes chunk one (14 events on disk, 8,398 bytes of
   `main.go`).
2. `kill -9` while the endpoint is delaying chunk two.
3. Fresh endpoint, `tgate resume -s 1`: the log replays, stage `EXECUTING` is
   re-derived, the executor rewrites the file from chunk one, gates and review
   run, `sprint_end` is appended.
4. Final log: 67 events, no torn tail; `go build .` passes; `main.go` is a
   valid 33,510-byte / 644-line file. `tgate log` reports `chunks=5`: chunk
   one was written before the kill and again after resume, which is the
   replay doing its job, not corruption.

## Violation battery (no models)

`go test ./...` covers, with doubles:

- sandbox escape: absolute, `..`, nested `..`, symlink escape (tools tests)
- write-root escape for non-writer roles
- oversized write rejected physically; rejected write leaves no file
- chunk append accounting
- unlisted `run_command` refused; exact gate argv required; shell syntax is
  literal text, never interpreted
- out-of-scope source write caught by the manifest scope check → `SCOPE_CREEP`
- malformed findings rejected, one regeneration, then `OUTPUT_MALFORMED`
- missing confirmation decisions rejected
- gates before review ordering asserted from the event sequence
- pause between turns/tools, resume after a simulated mid-executor crash
- budget exhaustion → `GATE_FAIL_EXHAUSTED`
- live `turn_control.json` override logged and consumed
- line-protocol fallback with no schema attached

## Real-model smoke (rig, llama-swap)

Endpoint: `http://<rig-ip>:11434/v1` (llama-swap). Executor
`qwen36-coder-q5` (thinking disabled by `[roles] executor_thinking = false`),
reviewer `qwen38` (thinking enabled), builder B `qwen38`.

`./scripts/rig-smoke.sh http://<rig-ip>:11434/v1 qwen36-coder-q5 qwen38 qwen38`
on 2026-11-19 produced a real phase:

- 88 events; derived `PASSED`; `sprint_end` present.
- Executor wrote `main.go` and `main_test.go`, then used the allowlisted
  `run_command` with `{program: "go", args: ["build", "."]}` and
  `["test", "."]`. A first build failed (missing `main`), the executor read
  the error and fixed it, then both gates passed.
- Scope check passed with exactly `["main.go", "main_test.go"]`.
- Reviewer `qwen38` returned schema-valid JSON with a four-area attestation
  (`correctness`, `tests`, `lifecycle`, `integration`) and zero findings;
  verdict derived `PASSED`.
- Real wall split: generation 9,709 ms, review 8,271 ms, gates 128 ms,
  total 19,468 ms; 1 role switch; `degenerate_empty=1`.

This is a real-inference mechanics check, not T1.17's corpus acceptance run.

### What the rig run exposed (fixed)

The first real run hit `SCOPE_CREEP`: the Executor created `main_test.go`
(the smoke's manifest only declared `main.go`) and edited `tgate.toml` to try
to widen the command allowlist. Two harness fixes followed:

- `tgate.toml` and the `tgate-output/` tree are now physically protected from
  tool writes. The Executor may read the config; it cannot rewrite it. The
  allowlist refusal also tells the model that a human must change config,
  rather than inviting a self-service edit.
- `tgate log` now falls back to `./tgate-output` (or `--output`) with a
  warning when `tgate.toml` is malformed, because the event log is the
  read-side source of truth and must survive a model-corrupted config.
- The smoke manifest was corrected to declare `main_test.go`; a test should
  not be an out-of-scope surprise. The second run passed.

### T0.3 residency: optional observation (dropped by owner decision)

T0.3 is **not a v0.0 requirement** (owner decision, 2026-11-19). The check was
run anyway, and it currently fails: both models are configured with
`ttl: 0`, but after the reviewer ran, `/running` showed only `qwen38`;
`qwen36-coder-q5` was `unloaded`. The llama-swap log names the cause:

```
matrix: model=qwen38 set=concurrent dsl="(q | v | m) & o" evict=[qwen36-coder-q5] target=[gemma12-orchestrator qwen38] cost=30
```

The matrix/group policy evicts the Executor when the Reviewer loads. This
remains documented as optional deployment tuning in
[DEPLOYMENT.md](DEPLOYMENT.md); it does not block v0.0.

## Pending (rig-dependent, not faked)

- **T1.17** the full acceptance run against the pre-rewrite logging corpus.
  The real-model smoke above is a mechanics check on a scratch module, not
  the corpus run.
- **T1.18** corpus metrics: real fix cycles per phase, generation/gate/review
  wall split, degenerate-empty rate, and false-positive rate against corpus
  ground truth. The instrumentation is live and the smoke numbers are
  recorded above; the corpus numbers need the acceptance run.

## Known v0.0 limits

- Intervention resolution is manual: the pipeline stops cleanly and `resume`
  re-enters the stage. `decision.json` handling is v0.2.
- `tgate run --fresh` is not implemented; output is append-only.
- `chat_template_kwargs.enable_thinking` is llama.cpp's convention. A backend
  that ignores it still works; the warning is that thinking is best-effort,
  not that it is silently emulated.
- The output directory must live inside the project root (enforced), because
  Builder B's artifact paths are project-relative.
