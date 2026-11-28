# The 10th Gate — `tgate`

> You shall not pass (unless you compile).

A rigid, gated sprint harness for AI-assisted software engineering on a local
inference rig (llama.cpp + llama-swap, OpenAI-compatible endpoints). The
harness, not any model, owns sequencing. The model is a commodity; the
harness is the advantage.

Read the contract before changing code: [`AGENTS.md`](AGENTS.md). Design docs:
[`docs/IMPLEMENTATION-PLAN.md`](docs/IMPLEMENTATION-PLAN.md),
[`docs/COMPONENT-DESIGN.md`](docs/COMPONENT-DESIGN.md),
[`docs/PRODUCT-SPEC.md`](docs/PRODUCT-SPEC.md),
[`docs/DESIGN-DECISIONS.md`](docs/DESIGN-DECISIONS.md).

## Status

Implemented and tested locally with **go1.27.4 darwin/arm64**:

- **Stage 0** — T0.1 (`go mod tidy`, build, vet) and T0.2 (`log`,
  `review-temp`) complete. T0.3 (Executor residency tuning) was **dropped by
  owner decision**; it is not a v0.0 requirement. The observed llama-swap
  matrix behaviour remains documented as optional guidance in
  [DEPLOYMENT.md](docs/DEPLOYMENT.md).
- **Stage 1 (v0.0)** — T1.1–T1.16 implemented: SSE streaming with tool
  deltas and abort, role-scoped agent loop, physically chunked writes,
  allowlisted `run_command`, append-only state machine, gates before review,
  pause/resume and crash re-entry, two-pass reviewer with derived verdicts,
  coverage attestation, `OUTPUT_MALFORMED` retry, Builder B fix plans,
  confirmation re-review, convergence metrics, and the violation battery.
- **Real-model runs** — on the rig, `qwen38` planned a sprint from a spec and
  `qwen36-coder-q5` executed it; L0 correctly stopped the first plan because
  it classified an existing `go.mod` as `create`, and a corrected plan
  resumed to `PASSED` with gates green (122 events). A separate one-phase
  smoke also passed. These are mechanics checks, not the T1.17 corpus run.
- **Stage 2 (v0.1)** — T2.1–T2.5 implemented: Architect role with validated
  sprint files and `plan_rendered`; `tgate plan` reads the spec plus
  stack-scoped gotchas and produces sprint files; the gotchas DB is
  `modernc.org/sqlite` with normalized dedup, keyword retrieval capped at 20,
  and failure capture through a small summarizer call; L0 preflight checks
  create/modify paths, dependency completion and the spec hash; `tgate init`
  detects the project and writes the global config with allowlist warnings. T2.6
  self-hosting started: a self-hosted sprint added a `tgate version` command and
  passed; the change is applied to the tree (see
  [STAGE-2-EVIDENCE.md](docs/STAGE-2-EVIDENCE.md)).
- **Stage 3 (v0.2)** — Builder A phase plans + plan_gap, dirty graph and `tgate status`, `tgate replan` with binding-change gating, fast mode, full intervention taxonomy with `decision.json`, the read-only Bubble Tea TUI, and phase reordering are implemented and tested. See [STAGE-3-EVIDENCE.md](docs/STAGE-3-EVIDENCE.md).
- **Stage 4 (v1.x, gated)** — the native reviewer eval runner is in place and accepted by the owner as the suite; the first real corpus point showed a degenerate-empty pass and 0/1 reviewer recall; a 3-sample ensemble is an experimental opt-in, not the default; embeddings retrieval v2, the architect adapter and the community registry remain blocked by their evidence gates. No gated feature is enabled by default. See [STAGE-4-GATES.md](docs/STAGE-4-GATES.md).
- **T1.17/T1.18** — the real acceptance sprint ran on the logging corpus at
  `<work-commit>` (Phase 1 engine reliability). The current-harness rerun caught 6
  findings, forced one fix cycle, enforced scope on an out-of-manifest file,
  and passed after all 6 were resolved (1,069 s, 544 events). See
  [T1.17-T1.18-ACCEPTANCE.md](docs/T1.17-T1.18-ACCEPTANCE.md).

## Quick start (rig)

```bash
go build -o tgate .
./tgate init                      # interactive: detects/writes 10th-gate-project.md,
                                  # assigns models, dials, gates
./tgate spec                      # plan mode: talk it out, /spec writes SPEC.md
./tgate plan --spec SPEC.md --sprints 1
./tgate run -s 1
./tgate log -s 1
```

Re-running `tgate init` on a configured project prompts first: `y` updates
only the tech stack and gates, `n` enters the full wizard. Use
`--project-only` to skip the prompt, or `--force --full` to reconfigure
everything.

`tgate init --yes --endpoint http://host:8080` is the full non-interactive
path; the endpoint is the default (discovery plus any role without an
override), it discovers model IDs from `/v1/models`, and it detects the stack. Per-role
transports are available with repeatable flags:

```bash
--model-endpoint architect=https://api.deepseek.com/v1 --model-key-env architect=DEEPSEEK_API_KEY
```

This lets the architect use a hosted model while the executor stays local. A hand-written
phase file still works: `tgate-output/plan/sprint_N_phase_P.md`.

`tgate run` stops at an intervention or a pause with the log intact; fix the
cause and `./tgate resume -s 1`. The pipeline is disposable: every state is
derived by replaying `tgate-output/sprint_N/events.jsonl`.

## Offline demo

No GPU or model needed:

```bash
./scripts/demo.sh          # one phase: executor chunks -> gates -> review
./scripts/demo.sh --crash  # kill -9 mid-chunk, resume to completion
./scripts/fix-demo.sh      # find -> fix -> confirmation, scripted reviewer
./scripts/plan-demo.sh     # tgate plan -> tgate run with zero manual steps
```

`demo/fakemodel` is a scripted OpenAI-compatible SSE endpoint. It proves
harness mechanics; it is not evidence of model quality.

## Commands

| Command | Behaviour |
|---|---|
| `tgate init [--yes --endpoint URL]` | Detect project, write `10th-gate-project.md`, assign five roles, write the global config, seed gotchas DB |
| `tgate spec [--model M] [--out SPEC.md]` | Plan mode: chat with the architect; `/spec` writes the overarching document |
| `tgate plan --spec SPEC.md --sprints N [--force]` | Architect writes validated sprint files with gotchas baked in |
| `tgate doctor [--role R] [--profile P]` | Probe endpoints/models; cache capabilities for preflight |
| `tgate profile list/show/use/create` | Named role/model assignments; `use` pins one to the project; `show` prints effective values |
| `tgate run -s N [--phase P] [--review-temp X] [--fast] [--json] [--profile P]` | Run the sprint/phase through the gated pipeline |
| `tgate report -s N [--json]` | Per-role time/tokens, gates, fix cycles, interventions |
| `tgate explain -s N` | Latest gate/verdict/intervention and the next action |
| `tgate resume -s N` | Clear a pause, replay the log, continue |
| `tgate pause -s N` | Cooperative pause at the next checkpoint |
| `tgate log -s N [--limit K] [--output DIR]` | Human view of the event log + derived state |
| `tgate review-temp X -s N` | Write `turn_control.json` for the next detection pass |
| `tgate replan -s N [--spec PATH]` | Targeted regeneration; binding deltas become a proposal + PLAN_CONTRADICTION |
| `tgate status [--plain] [--json] [--snapshot]` | Read-only TUI; plain text, JSON graph, or a one-shot TUI render |
| `tgate decide -s N --decision <retry/abort/accept>` | Write the human decision sidecar |
| `tgate intervene -s N --type WRONG_DIRECTION --note ...` | Record a human-spotted intervention |
| `tgate eval-review --cases DIR [--reviewer M]` | Two-pass reviewer eval over fixtures, scored recall/precision |
| `tgate version` | Print `tgate dev` |

## Manifest contract

A phase is one file, `tgate-output/plan/sprint_<N>_phase_<P>.md`. A
architect-generated `tgate-output/plan/sprint_<N>.md` is treated as a single
phase until Builder A (v0.2) splits it.

````markdown
```tgate:plan
paths = ["src/main.go", "internal/"]
create = ["src/main.go"]
modify = ["internal/worker.go"]
depends_on = []
exit_criteria = ["go build ./... succeeds", "the worker stops on close"]
```

Prose the Executor and Reviewer read.
````

`paths`, `create` and `modify` are advisory; their union is enforced by the
post-execution scope check, so a source write outside it is `SCOPE_CREEP`.
`exit_criteria` and `depends_on` are binding. L0 preflight checks that
`create` paths do not already exist, `modify` paths do, dependencies report
completed in the event log, and the spec hash still matches `plan_rendered`.

## What is physically enforced

- **No shell.** `run_command` takes `{program, args}`; it is matched against
  the gate commands plus `[tools.allowed_commands]` and executed with
  `exec.CommandContext`, locked cwd, sanitized env and a timeout. Pipes,
  redirection and substitution are not parsed, so they cannot happen.
- **Relative paths only.** Absolute paths, `..` escapes and symlink escapes
  are rejected at the sandbox boundary.
- **Chunk size.** The write tool rejects payloads over
  `pipeline.chunk_size_lines`; the prompt merely explains the rejection.
- **Single writer.** Only the Executor's registry contains write/edit source
  access; Builder B writes fix plans into `tgate-output/.../artifacts`.
- **Single judge.** The Reviewer reports findings through a schema; the
  verdict is derived in Go from `fail_on`. Minors never block.
- **Gates first.** Compile/test exit codes are the truth and run before any
  review; the reviewer receives the gate output.
- **Append-only state.** `events.jsonl` is never mutated or truncated. Every
  stage transition is appended before it proceeds.

Event schema version: `0.5` (adds `steer`; 0.4 added `message`, `stage`, `scope_check`,
`fix_plan`, `confirmation`, `metrics`, `gotcha_captured`, `decision`).

## Layout

```
cmd/                 cobra CLI: init, plan, run, resume, pause, log, review-temp
internal/config/     tgate.toml decode, defaults, validation, temp ladder
internal/llm/        net/http SSE client, tool deltas, abort, JSON schema mode
internal/loop/       prompt -> stream -> tools -> repeat; audit events
internal/tools/      sandbox, chunked write, edit, read/glob/grep, run_command
internal/findings/   schemas, line protocol, validation, derived verdicts
internal/render/     inspectable role templates (+ ./tgate/prompts overrides)
internal/roles/      model/thinking/temp profiles + permission matrix
internal/planning/   manifests, architect, replan, dirty graph, reorder, L0 preflight
internal/gates/      configured subprocess gates; exit code is truth
internal/gotchas/    sqlite stack-scoped memory: dedup, search, capture
internal/pipeline/   the state machine, review passes, fix cycle, metrics
internal/state/      append-only JSONL, tolerant scan, replay/derive
internal/tui/        read-only Bubble Tea status view
demo/fakemodel/      scripted SSE endpoint for tests and demos
scripts/             demo.sh, fix-demo.sh, plan-demo.sh, rig-smoke.sh
```

## Tests

```bash
go build ./... && go vet ./... && go test ./...
```

Model-dependent behaviour is demoed with doubles; the violation battery is
model-free by construction. Observations are recorded in
[docs/STAGE-1-EVIDENCE.md](docs/STAGE-1-EVIDENCE.md) and
[docs/STAGE-2-EVIDENCE.md](docs/STAGE-2-EVIDENCE.md) and
[docs/STAGE-3-EVIDENCE.md](docs/STAGE-3-EVIDENCE.md) and
[docs/STAGE-4-GATES.md](docs/STAGE-4-GATES.md).

## Known limits (v0.2)

- `--fresh` is not implemented; the log is append-only.
- Reviewer schema output falls back through `json_schema` → `json_object` →
  line protocol for endpoints with different structured-output support; see
  [docs/PROVIDERS.md](docs/PROVIDERS.md).
- OpenAI-compatible providers that require a bearer token use
  `[llm] api_key_env`; they must also support tool calls.
- Real Builder A/replan runs and one full acceptance sprint exist; a
  multi-sprint real-model run has not been executed yet.
- T1.17/T1.18 cover one real corpus phase end to end; the gated Stage 4
  features still need broader corpus evidence.
- Gotcha capture is best-effort: a summarizer outage is logged on the
  intervention (`gotcha_error`) but never hides the failure itself.
- A torn final event line is surfaced and refuses append rather than being
  silently repaired. Kill tests rely on single-write + fsync appends.

*You shall not pass unless it compiles. Metrics included.*
