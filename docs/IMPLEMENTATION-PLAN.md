
# The 10th Gate — Go Implementation Plan

The build plan for the Go version: stages, tasks, acceptance criteria, and evidence gates. Companion docs: Product Spec v0.2, Component Design v0.2, the design revisions log (Decisions 1–10), and the v0.0 scaffold (22 Go files, enforcement layer implemented, spine stubbed honestly).

**Planning rules**

- Riskiest-first, not foundation-first (Decision 10). The two unproven bets, grammar-validated local output and fix-cycle convergence, are exercised first.
- Every task ends demoable. A stage that cannot be shown does not count as done.
- Enforcement over instruction at all times: if a task adds a prompt rule that should be a tool constraint, the task is wrong, not the model.
- Nothing pretends to work. Stubs say so explicitly.

**Current state (start of plan)**

| Asset | State |
|---|---|
| Product Spec v0.2, Component Design v0.2, Decisions 1–10 | Written |
| Keystone spike | Done. Swap latency 6 s (Q8, two cards); structured output structural under grammar |
| v0.0 scaffold | Written, structurally verified, not yet compiled on the rig |
| Corpus (8-sprint logging rewrite) | Available as eval ground truth; before-state reconstructable from git |

**Status (2026-11-19, local go1.27.4 + rig smoke):** T0.1/T0.2 and
T1.1–T1.16 are done and covered by `go test ./...`; T1.3/T1.4 and the crash
test are demoed offline with `demo/fakemodel`. The current-harness full
acceptance rerun passed through a real fix cycle (6 findings → FIX_B → scope
intervention → manifest expansion → all 6 resolved) — see
`docs/T1.17-T1.18-ACCEPTANCE.md` and `docs/STAGE-1-EVIDENCE.md`. T0.3 was dropped by owner decision and is not a
v0.0 requirement. T1.17/T1.18 are complete: a real Phase 1 sprint on the
logging corpus at `<work-commit>` passed its gates within budget; metrics and the
reviewer miss are in `docs/T1.17-T1.18-ACCEPTANCE.md`.

**Stage 2 status (2026-11-19):** T2.1–T2.5 are implemented and tested offline
(planner, `tgate plan`, sqlite gotchas with retrieval/capture, L0 preflight,
`tgate init`); see `docs/STAGE-2-EVIDENCE.md`. T2.6 self-hosting started: a
self-hosted sprint added `tgate version` and passed; the change is in the
tree.

**Stage 3 status (2026-11-19):** T3.1–T3.7 are implemented and tested offline;
real Builder A and replan runs succeeded in `docs/STAGE-3-EVIDENCE.md`. Builder
A over-explores on a large module (documented in the T1.17 acceptance report).

---

## Stage 0 — Baseline

**Goal: the scaffold compiles and its two real commands work on the rig.**

- [x] T0.1 — On the rig: `go mod tidy && go build ./... && go vet ./...`. Fix trivial fixups (scaffold was authored without a local compiler; expect at most small ones). Record the Go version used.
- [x] T0.2 — Smoke: create a `tgate.toml` from `tgate.example.toml`, hand-write a tiny `events.jsonl` in `tgate-output/sprint_1/`, run `tgate log` and `tgate review-temp 0.4`. Both must behave.
- ~~T0.3 — Deployment profile: in llama-swap config, pin the Executor model hot on card 1; rotate thinking models through card 2. Verify the Executor path stays resident across calls (6 s tax removed for the most frequent role).~~ **Dropped by owner decision (2026-11-19): deployment tuning is not a v0.0 requirement.** The observed matrix behaviour and optional guidance remain in `docs/DEPLOYMENT.md`.

**Demo:** `tgate` binary builds; `log` and `review-temp` behave. (Executor
residency was T0.3; dropped by owner decision.)

---

## Stage 1 — v0.0: the slice

**Goal: one real phase of one real sprint through three roles (Executor, two-pass Reviewer, Builder B), driven by code, surviving kill -9, with every guarantee enforced physically.**

### 1A — Streaming and the agent loop (build step 2)

The remaining llm contract: SSE streaming over `/v1/chat/completions` with tool-call delta parsing and mid-stream abort (keep partial content). Then `internal/loop`: rendered prompt → stream → tool calls through the role's registry → append results → repeat until stop without a tool call. Turn events logged (`turn_start`, `tool_call`, `tool_result`, `turn_end`); `turn_control.json` consumed between turns.

- [x] T1.1 — SSE client: line-oriented reader, abortable, emitting `llm_start(model, temp, seed)` and `llm_end(usage)` events. No client library.
- [x] T1.2 — Tool-call dispatch: the loop executes only tools in `tools.Registry.For(role)`; unrecognized tool names are tool errors, not Go errors, and are logged.
- [x] T1.3 — Executor role end to end: hand-written phase plan (manifest + prose) in, chunked writes out. Real-chunk accounting: the model tracks its chunks by calling write with `mode=append`; the write tool rejects anything over `chunk_size_lines` physically.
- [x] T1.4 — `run_command` integration: executor compiles between chunks via the allowlisted gate command only.

**Demo:** executor writes a ~33KB file in 4 chunks against the PoC-size data; an oversized payload is rejected by the tool, not by the prompt; logs show chunk sequence.

### 1B — The spine: state machine and resumability (build step 3)

- [x] T1.5 — Wire `internal/pipeline`: transitions per the design (Executing → GateSoft → Reviewing → NextPhase / FixB), attempt budget spanning whole fix cycles, every transition appended to `events.jsonl` before proceeding.
- [x] T1.6 — Cooperative pause: check between turns, chunks, and gates (never inside a tool call). `tgate pause` writes the request; `tgate resume` replays and continues.
- [x] T1.7 — Derive-review order: gates run before the reviewer (nothing reviews non-compiling code; reviewer gets gate test results as input).
- [x] T1.8 — Gate execution from `[gates]` config through `internal/gates`: exit code is truth, output patterns as labels; results as structured `gate_result` events.

**Demo:** `kill -9` mid-executor-chunk; `tgate resume` completes the phase with zero corrupt state. This is the flagship v0.0 demo.

### 1C — The two-pass reviewer (the first unproven bet)

- [x] T1.9 — Detection pass: reviewer model, detection temperature resolved per the Decision 7 ladder (live `turn_control.json` → CLI → schedule → default), `review_pending` event with the resolved temp, varied logged seed. Output: schema-constrained findings via `response_format` (grammar).
- [x] T1.10 — Adjudication pass: greedy, verifies each candidate against code, grounding rule enforced by `findings.Validate`. Verdict derived by `DeriveVerdict` with `fail_on`; minors never block.
- [x] T1.11 — `OUTPUT_MALFORMED` path: one regeneration with validation errors appended, then a clean intervention. Test with a forced line-protocol run and with a test double that emits garbage.
- [x] T1.12 — Coverage attestation live: `areas_reviewed` non-empty required; log it; this is the degenerate-empty-hatch measurement point.

**Demo:** a seeded bug (a planted race or lifecycle defect in a scratch module) is found by detection, confirmed by adjudication, verdict FAILED derived in code; a lazy empty-findings output is rejected.

### 1D — The fix cycle (the second unproven bet)

- [x] T1.13 — Builder B: fix-plan prompts consuming findings by ID, before/after snippets, written to output only (no source edits, no verdict).
- [x] T1.14 — Executor applies fix plans; GATE_SOFT re-runs; confirmation re-review (resolved / unresolved / regressed per ID) with `new_findings` only from patches.
- [x] T1.15 — Convergence instrumentation: unresolved-count per pass, budget consumption per cycle, and verdict history end up in the event log uniformly enough to plot.

**Demo:** a full find → fix → confirm cycle on the seeded bug; cycles converge instead of orbiting; budget exhaustion fires `GATE_FAIL_EXHAUSTED` cleanly.

### 1E — The violation battery and acceptance

- [x] T1.16 — Go test suite with doubles (no models involved): sandbox escape (`..`, absolute, write-root escape) rejected; chunk bypass rejected; unlisted `run_command` refused; out-of-scope edit caught by the manifest scope check; malformed findings rejected → retried → `OUTPUT_MALFORMED`.
- [x] T1.17 — Acceptance run: reconstruct the pre-rewrite before-state of the logging module from git (or a sibling module as a fresh task). Execute one real sprint through the harness. Pass = gates green within budget, or clean, legible intervention exhaustion. Both are passes. **Done:** real Phase 1 sprint on corpus <work-commit>; current-harness run forced one fix cycle, survived a scope intervention, and passed with all 6 findings resolved; see `docs/T1.17-T1.18-ACCEPTANCE.md`.
- [x] T1.18 — Record: fix cycles per phase, wall time split (generation / gates / swaps / reviews), degenerate-empty rate, findings false-positive rate against corpus ground truth. These numbers set v0.1 defaults and gate the v1.x features. **Done:** final-run metrics recorded (1 fix cycle, 544 events, 1,069 s); reviewer recall 2/2 on the Phase 1 ground truth after fixes, with three corpus phases measured; see the acceptance report.

**Definition of done (v0.0):** 1A–1E complete; the acceptance run recorded; the crash test demonstrated; metrics written into sprint history. Deliberately unshippable is fine; pretending is not.

---

## Stage 2 — v0.1: the loop closes

**Goal: plans and institutional knowledge flow through the same enforced channels.**

- [x] T2.1 — Planner role: sprint files with manifest (`paths`, `depends_on`, `exit_criteria`) + prose, written chunked to `tgate-output/plan/`, schema-validated on render. `plan_rendered` events.
- [x] T2.2 — `tgate plan`: spec + gotchas → sprint files. Gotchas queried before planning (Decision 4) and baked into relevant phases.
- [x] T2.3 — Gotchas DB on `modernc.org/sqlite`: dedup on (tech_stack, normalized what), retrieval v1 keyword overlap capped at 20 per sprint file, capture path on interventions and gate failures via a small model call (summarization is a legitimate LLM job).
- [x] T2.4 — L0 preflight live before every sprint: path checks (create vs modify distinguished in the manifest), dependency completion from the event log, spec hash compare.
- [x] T2.5 — `tgate init` wizard per spec v0.2: detection, four role assignments (no orchestrator), review dial, gate commands, allowlist hygiene warnings.
- [x] T2.6 — Self-hosting starts: the next tgate feature work runs as tgate sprints. The Go/CLI gotchas DB fills from tgate’s own scars. First self-hosted sprint (a `tgate version` subcommand) is recorded in `docs/STAGE-2-EVIDENCE.md` and applied to the tree.

**Demo:** `tgate plan` produces sprint files with live gotchas embedded; a sprint runs via `tgate run` with zero manual steps.

---

## Stage 3 — v0.2: the product

- [x] T3.1 — Builder A: phase-level plans, source cross-referencing, `plan_gap` finding type that marks downstream sprints dirty.
- [x] T3.2 — Dirty graph: `depends_on` propagation, `plan_preflight_result` / `mark_dirty` events, `tgate status` graph surface.
- [x] T3.3 — Replan contract: `tgate replan -s N` with the input precedence (repo facts > spec intent > original file as prior art > event slice + gotchas); delta logged; binding-field deltas route to `PLAN_CONTRADICTION` (the human gate).
- [x] T3.4 — Full intervention taxonomy wired (all 8 types) with decision sidecar + TUI responses. LOOP_DETECTED is automatic; WRONG_DIRECTION and HUMAN_OVERRIDE have the `tgate intervene` path; decision.json is consumed by resume; the TUI writes the same sidecar.
- [x] T3.5 — Fast mode as a transition-table difference; drift exposure documented.
- [x] T3.6 — Bubble Tea TUI: strictly read-side, log tail polling, findings with derived-verdict badges, dirty graph, live review-temp control writing `turn_control.json`. The TUI renders; it never drives.
- [x] T3.7 — Reorder phase (default ON) with its dependency-contradiction check.

**Demo:** a multi-sprint run with an injected mid-flight plan gap, visually diagnosed in the TUI, healed by targeted replan without touching clean sprints.

---

## Stage 4 — v1.x: evidence-gated upgrades

Nothing here ships without the named evidence:

| Feature | Gate | Source of evidence |
|---|---|---|
| Reviewer promptfoo eval suite | Attaches right after v0.0 (needs the two-pass reviewer only) | Learning schedule week 6 |
| k-sample detection ensembles | Show single-pass recall is the bottleneck | Corpus eval above |
| Gotchas retrieval v2 (embed + cosine + rerank) | DB has real volume | Learning schedule week 5 |
| Fine-tuned planner adapter | Baseline planner failure modes measured | Learning schedule week 4 |
| Community gotchas registry | Product usage justifies it | v2+ |

**Status (2026-11-19):** the native reviewer eval runner and fixtures are in
place and accepted by the owner as the suite; it scored 2/2 on synthetic
fixtures. The first real corpus point (T1.17) showed 0/1 reviewer recall and
a 100% degenerate-empty pass. After the reviewer prompt fix, one sample
recovered 2/2 at precision 0.20; the adjudication merge rule reached 2/2 at
precision 0.33. A second phase (upload 4xx) reached recall 1/1 at precision
0.20 with five final findings; a third (storage budget) initially missed at 0
findings, then reached recall 1/1 after plan-requirement traceability was
added. A 3-sample ensemble reached 2/2 at precision 0.15, so
it stays an experimental opt-in and the other features remain blocked. The promptfoo adapter remains optional. See
`docs/STAGE-4-GATES.md`. No gated feature is enabled by default.

**Curriculum interleave:** weeks 1–3 (fundamentals) run parallel to Stage 1 and change nothing. Week 6 (promptfoo, judge-bias methodology) lands between v0.0 and v0.1. Weeks 4–5 artifacts are Stage 4 deliverables: learning funds measured upgrades, it does not compete with the baseline.

---

## Risk register (with pre-agreed fallbacks)

| Risk | Signal | Fallback (pre-agreed, not improvised) |
|---|---|---|
| Schema-constrained output degrades finding quality on Q6+ quants | Corpus eval shows shallow findings vs unconstrained baseline | Line-protocol fallback primary for reviewer output; schema kept for findings only |
| Fast executor model botches verbatim patch application | Fix cycles re-fixing executor mistakes | Raise `builder_thinking`; if persistent, snippets become full-file rewrites |
| Fix cycles churn instead of converging | Unresolved count flat/rising across passes | Confirmation pass forces closure; temp schedule ramps to greedy; budget trips GATE_FAIL_EXHAUSTED |
| Wall time balloons | v0.0 metrics show reviews dominating | Adjudication input slimmed (finding-only, no full file re-read); detection capped by max_findings |
| Plan manifests hallucinate dependencies | L0 preflight complaints spike | Builder A verifies manifests before acceptance; planner prompt trimmed to dependency-where-criteria-need-it |

---

## Non-goals (explicit)

- No cloud connectivity requirement, no OAuth, no marketplace.
- No multi-project orchestration in v0.0–v0.2: one repo, one rig.
- No sandboxing beyond the tool layer (no containers/namespaces in v0.0–v0.2). The threat model is stated and honest: build tools, nothing else.
- No new LLM providers. One protocol, one ecosystem (llama.cpp / llama-swap), OpenAI-compatible.
- No premature fine-tuning, embeddings, or ensembles before their evidence gates.

## Immediate sequence

1. T0.1 on the rig (build the scaffold).
2. T0.3 — dropped by owner decision; skip.
3. T1.1–T1.4 (streaming, loop, executor chunks).
4. T1.5–T1.8 (spine + kill -9 demo).
5. T1.9–T1.15 (reviewer passes, fix cycle).
6. T1.16–T1.18 (battery, acceptance run, metrics).
7. Stage 2.

*You shall not pass unless it compiles. Metrics included.*
