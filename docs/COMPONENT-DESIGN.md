
# The 10th Gate — Component Design v0.2

Companion to Product Spec v0.2. Integrates Decisions 1–10 into the architecture; the design revisions log records the full pushback that produced them.

## Design principles

1. **Code owns sequencing, models own content.** The orchestrator is a Go state machine. No model utters PASSED; verdicts are derived from schema-validated findings.
2. **State is on disk, not in memory.** Append-only JSONL per sprint; current state is always derived by replay. The process is disposable: crash, pause, resume, replay.
3. **Enforcement over instruction.** Chunk size, path rules, write roots, command allowlists, output schemas: all enforced by tools and validators, requested nowhere.
4. **The TUI is a consumer, never a driver.** The pipeline executes independently; the TUI renders the event log and writes decisions through disk.

## Module layout

```
tgate/
  main.go
  cmd/                    # cobra: init, plan, replan, run, status, log, pause, resume, review-temp
  internal/config/        # Config types, tgate.toml decode (go-toml), global→project merge, validation
  internal/render/        # skill templates + config injection (architect, builder_a/b, executor, detection, adjudication)
  internal/llm/           # net/http client, SSE streaming, abort support, structured mode + line-protocol fallback
  internal/loop/          # send → stream → tools → repeat; aborts; event emission; turn_control steering
  internal/tools/
    tools.go              # Tool interface, per-role registries
    sandbox.go            # relative-paths law, .. rejection, write-root prefix checks
    fs.go                 # read, glob, grep — read-only, output-capped
    write.go              # chunk-size enforcement (the physical law)
    edit.go               # executor-only
    runcommand.go         # allowlist match, exec.Command, cwd/env lock, timeout, argv logging
  internal/findings/      # findings + confirmation schemas, coverage attestation, validators, verdict derivation
  internal/pipeline/      # the state machine
  internal/state/         # events.jsonl append, replay, derived current state
  internal/roles/         # RoleConfig: model, thinking, temp, toolset per the permission matrix
  internal/gotchas/       # sqlite CRUD, dedup, keyword-overlap retrieval (v0.1)
  internal/planning/      # manifest parse, tgate plan, L0 preflight, dirty graph, replan
  internal/gates/         # configured subprocess gates; exit code is truth
  internal/tui/           # bubbletea; read-only log consumer (v0.2)
```

Dependency direction (no upward imports):

```
cmd → pipeline → state, planning, gotchas, findings, roles, gates, config
           → loop → llm, tools
tui → state (read-only), gotchas (read-only)
```

## Component responsibilities

### config
Decode `~/.tgate/config.toml`, merge `./tgate.toml` over it (project wins), validate at load, fail fast with readable errors. Resolved project root cached at init. Exposes helpers: `DetectionTemp(attempt)` resolves the schedule-with-fallback for a review invocation.

### render
Markdown templates with placeholders filled from config: `architect.md`, `builder_a.md`, `builder_b.md`, `executor.md`, `detection.md`, `adjudication.md`. Everything the model sees is renderable and inspectable; projects override via `./tgate/prompts/`.

### llm
`net/http` against the OpenAI-compatible endpoint, SSE streaming with abort support (cancel mid-stream, keep partial content). `structured()` request mode attaches a JSON schema via `response_format`; capability detection decides between grammar and the strict line-protocol fallback — both paths deliver into the same validator. Per-call model, temperature, thinking, seed. Emits `llm_start(model, temp, seed)` and `llm_end(usage)`. No retries with mutation; failures surface to the pipeline.

### loop
Minimal agent loop: rendered prompt → stream → execute tool calls through the role's registry → append results → repeat until stop. Aborts propagate to tools and streams. Consumes `turn_control.json` between turns (steering). Logs `turn_start`, `message`, `tool_call`, `tool_result`, `turn_end`.

### tools
`Tool` interface: name, description, JSON parameters, `Invoke`. The registry hands each role only its allowlisted set, per the matrix:

| Tool | Architect | Builder A | Builder B | Executor | Reviewer |
|---|---|---|---|---|---|
| read / glob / grep | ✅ | ✅ | ✅ | ✅ | ✅ |
| write (chunked) | output/** only | output/** only | output/** only | ✅ full | ❌ |
| edit | ❌ | ❌ | ❌ | ✅ full | ❌ |
| run_command | ❌ | ❌ | ❌ | gates + allowlist | ❌ |

`sandbox.go` resolves paths: relative only (absolute paths and `..` escapes rejected as parameter validation), write roots prefix-checked before any filesystem call. `write.go` rejects payloads over `chunk_size_lines` with an instructive tool error; model compliance stops mattering. `fs.go` implements read-only inspection with output caps, replacing shell culture. `runcommand.go` matches `{program, args}` against the config allowlist (exact program, prefix-matched read-only subcommands), then executes via `exec.Command` with locked cwd, sanitized env, mandatory timeout; every argv and exit code is logged.

### findings
The only probabilistic input to the state machine. Schemas for findings and confirmations, the non-empty `areas_reviewed` attestation, semantic validation (location parses as `path:line`, evidence non-empty, ID format, `max_findings` cap), and `DeriveVerdict(findings, fail_on)`: FAILED iff any confirmed finding's severity is in `fail_on`; minors never block. Non-conforming output → one regeneration with validation errors appended → `OUTPUT_MALFORMED` intervention.

### state
Append-only JSONL, one object per line, monotonically sequenced. Event types (closed set, versioned):

```
sprint_start / phase_start / phase_end
plan_rendered (delta, trigger) / plan_preflight_result / mark_dirty
stage (from, to, kind, attempt)          # v0.0: appended before every transition
turn_start / turn_end / tool_call / tool_result / message
llm_start (model, temp, seed) / llm_end (usage, duration)
gate_start / gate_result (exit code, label, duration)
scope_check (changed paths, violations)
review_pending (resolved temp, grace) / findings (candidate | confirmed + areas) / verdict (derived)
fix_plan (path, attempt, findings) / confirmation (per-ID status)
metrics (fix cycles, verdicts, wall split) / intervention (type + context snapshot) / sprint_end
gotcha_captured (id, what, source, error)   # v0.1 stack-scoped memory
decision (intervention, decision, note, signed_by)  # v0.2 human sidecar
```

Schema version 0.2 added `stage`, `scope_check`, `fix_plan`, `confirmation`,
`metrics` and `message`; 0.3 added `gotcha_captured`; 0.4 added `decision`.
No existing type changed meaning.

Current state is derived, never stored: replay yields `(phase, chunk, gate_attempts, last_verdict)`. Pause is "stop appending"; resume is "replay and continue."

### pipeline
The state machine (see diagram). Owns dispatch via loop.py-equivalent, gates, attempt budgets (spanning the whole fix cycle), loop detection (same gate error string across N attempts — deterministic work belongs to code), and interventions. Precise vs Fast is a transition-table difference. Every transition is logged and resumable mid-state.

```mermaid
stateDiagram-v2
  [*] --> PLANNING
  PLANNING --> BUILD_PLAN_A : phase planned
  BUILD_PLAN_A --> EXECUTING : plan accepted
  EXECUTING --> GATE_SOFT : executor done
  GATE_SOFT --> REVIEWING : compile + tests green
  GATE_SOFT --> FIX_B : gate failed
  REVIEWING --> NEXT_PHASE : derived PASSED
  REVIEWING --> FIX_B : derived FAILED, ranked findings
  FIX_B --> EXECUTING : fix plan applied by executor
  NEXT_PHASE --> GATE_EXHAUSTED : attempts greater than max
  GATE_EXHAUSTED --> HUMAN_INTERVENTION
```

### planning
Manifest parsing (fenced `tgate:plan` TOML block: `paths`, `depends_on`, `exit_criteria`). `tgate plan`: spec + gotchas → sprint files, schema-validated, `plan_rendered` events. L0 preflight: promised paths exist in the tree, dependencies report `phase_end`, spec hash matches. L1 divergence flags (signed deviations, interventions, Builder A `plan_gap` findings) mark dependents dirty; dirt propagates transitively through the graph. `tgate replan -s N` executes the contract (repo facts, spec intent, original file as prior art, event-log slice, gotchas); the revised manifest's delta and trigger are logged. Binding-field deltas (`exit_criteria`, `depends_on`) route to a `PLAN_CONTRADICTION` intervention; advisory deltas self-heal.

### gates
Configured subprocesses: compile and test commands from `tgate.toml`. Exit code is the truth; output patterns (BUILD SUCCESSFUL, JUnit summaries) are labels only. Gates emit events; they never talk to the TUI directly.

### gotchas (v0.1)
Pure-Go sqlite. Write path: dedup on `(tech_stack, normalized what)`. Read path: keyword overlap between the sprint text and gotcha text, top-K capped at 20 per sprint file. New gotchas captured from interventions and gate failures via a small model call (generative summarization is a legitimate LLM job). Which gotchas flowed into a plan is logged in `plan_rendered`.

### tui (v0.2)
Bubble Tea app, strictly read-side: polls the event log tail, renders phase list, gates, derived verdicts with finding IDs, intervention log, verifications, and the dirty sprint graph. Live override controls write `turn_control.json`, consumed at the `review_pending` checkpoint during a configurable grace window. Human decisions to interventions write `decision.json`; the pipeline watches it.

## Key decisions

1. **Orchestrator is code, not a 9B model.** Sequencing must not drift; loop counters and pattern detection are deterministic work. Deleting the role also freed full-time VRAM.
2. **Chunking enforced in write.go, not requested in prompts.** A tool that says no is the only durable fix.
3. **Event log before TUI.** The log is resume mechanism, audit trail, and dashboard source; the TUI renders it, so it is built last and cheaply.
4. **`plan_rendered` reads gotchas before planning.** Loop closure is observable: which institutional knowledge flowed through is logged.
5. **No shell.** Structured `run_command` with per-project allowlist; heredocs and redirection are unrepresentable because there is no parser for them. Threat model: build tools, nothing else.
6. **Single writer, single judge.** Only the Executor writes source; Builder B authors fix plans with verbatim snippets; the Reviewer is the only verdict source (its findings, derived by code); scope checks are diffs, not judgments.
7. **Two-pass review.** Detection at a user-tunable temperature with logged seed; adjudication greedy. Diversity in generation, determinism in verdicts. Swap latency measured at 6 s makes the fix cycle — not the swap — the unit of cost.
8. **Structured output.** Grammar server-side, semantic validation client-side, coverage attestation closes the degenerate empty-findings hatch, verdicts derived with `fail_on`. The pipeline never sees unvalidated text.
9. **A sprint file is a proposal, never a contract.** Binding: exit criteria, dependencies. Advisory: paths, prose, gotcha snapshots. Assumption drift self-heals; intent drift goes to the human.
10. **Riskiest-first scope.** v0.0 exercises the unproven bets (grammar-validated local output, fix-cycle convergence) on a real corpus sprint with three roles; every shinier feature waits for evidence.

## Build order (superseded by the roadmap)

The v0.1 seven-step build order maps onto the v0.2 roadmap: steps 1–3 restricted to Executor/Reviewer/Builder B constitute v0.0; step 4 (planning + gotchas) is v0.1; steps 5–7 (remaining roles, modes, TUI) are v0.2. Each stage is demoable: v0.0 survives `kill -9` and runs a real phase; v0.1 produces real sprint files; v0.2 renders all of it.

## File layout recap

```
~/.tgate/
  config.toml       # global defaults
  gotchas.db        # global, append-only, survives --fresh

./tgate.toml        # version-controlled
./tgate-output/     # gitignored
  plan/sprint_1..N.md
  sprint_N/events.jsonl
  sprint_N/turn_control.json
  sprint_N/decision.json
  sprint_N/artifacts/
```

*You shall not pass unless it compiles. State logs included.*
