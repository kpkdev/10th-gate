
# The 10th Gate — Design Revisions

Working design log for `tgate`. Records decisions that **supersede** the product spec v0.1 and component design v0.1 (Decisions 1–4 live in the component design doc and are unchanged). Each entry states the pushback, the decision, and the doc fallout.

**Decision index**

| # | Decision |
|---|---|
| 5 | No shell: structured `run_command` with a per-project allowlist |
| 6 | Single writer, single judge: only the Executor writes source |
| 7 | Two-pass review (detection vs adjudication) with fully user-tunable detection temperature |
| 8 | Structured output: models report findings, code derives verdicts |
| 9 | Plan drift: dirty graph, layered detection, replan contract |
| 10 | Scope: riskiest-first vertical slice, evidence-gated roadmap |

---

## Platform decision: Go, not Python

Replaces the "Tech stack" and "Why it fits" sections of the product spec and the module layout of the component design. The design principles (code owns sequencing, state on disk, enforcement over instruction, TUI is a consumer) are unchanged; Go serves them better for a CLI-first tool.

**Why Go**

- Single static binary, trivial cross-compile (Linux/macOS/Windows). The audience runs heterogeneous local rigs; no interpreter version anxiety.
- The pipeline is a sequential state machine; Go expresses it without asyncio ceremony.
- The event log is a closed, versioned set of event types: a tagged union. Go encodes this cleanly.
- Static typing across config, roles, tools, and event schema catches harness bugs at compile time. The harness that enforces gates should itself enjoy a gate.

**Library map**

| Concern | Go choice | Note |
|---|---|---|
| CLI | `cobra` | init wizard, subcommands |
| TOML | `pelletier/go-toml/v2` | config load + validation |
| SQLite | `modernc.org/sqlite` | pure Go, no CGO, keeps cross-compile trivial; write volume is tiny |
| TUI | Bubble Tea + Lipgloss | strictly read-side log viewer |
| LLM transport | `net/http` + manual SSE line reader | ~200 lines against the OpenAI-compatible protocol; no client library |
| Verdict validation | `santhosh-tekuri/jsonschema` or equivalent | for Decision 8 |
| Build/test execution | `os/exec`, no shell | see Decision 5 |

**Boundary statement (keep this explicit in the README):** the learning track (Karpathy, Unsloth, embeddings) remains Python and produces artifacts (adapter files, an embedding endpoint) that the Go harness consumes over protocol. "The harness is Go" does not mean "everything is Go."

**Unchanged:** the OpenAI-compatible HTTP protocol against llama.cpp / llama-swap. No native bindings.

---

## Decision 5 — No shell: structured `run_command` and a per-project allowlist

**Pushback.** Any role with a shell can write files (`cat > file <<EOF`, `cd /`, `git -C`, `tee`). Chunk enforcement and path sandboxing are therefore advisory, not physical, for the three roles that had bash. Permission theater, the exact failure the README criticizes.

**Decision.** There is no bash tool and no shell anywhere in the process tree.

The tool is `run_command {program, args}`:

1. **Allowlist match first.** Program and argument pattern must match `tgate.toml`. Unlisted invocation: tool error, logged.
2. **Execution via `exec.Command`** with no shell. No heredocs, no pipes, no redirection, no variable expansion, because nothing parses them. Chunking can only be bypassed by using the write tool, which physically rejects oversized payloads. Law restored.
3. **cwd locked** to project root; **env reduced** to a minimal inherited set; **mandatory timeout**.
4. **Every invocation logged**: argv, exit code, captured output. One audit trail.

**Config shape**

```toml
[gates]
compile = ["./gradlew", ":app:assembleDebug"]
test    = ["./gradlew", ":app:testDebugUnitTest"]

[[tools.allowed_commands]]
program = "git"
args_prefix = ["diff", "status", "log"]
```

**Threat model, stated honestly:** models can run the project's build tools, nothing else. A build tool can and will write files (that is its job); the boundary is arbitrary command execution, and that boundary is now physical.

**Allowlist hygiene:** prefix matching on read-only subcommands only. Never allowlist `git` wholesale (`checkout`, hooks, `core.editor` all write). If a plan genuinely needs an unlisted command, that is a `tgate.toml` change, not a prompt workaround.

**Shell-free inspection:** incidental shell use (`ls`, `rg`, `find`) is replaced by purpose-built read-only tools (glob, grep, read) implemented in the harness, with enforceable output limits and logging.

**Doc fallout.** The tool matrix drops the `bash` column for `run_command` (gates + allowlist). Planner and Reviewer become genuinely read-only roles. Considered and rejected: containerized/sandboxed bash per role (heavy dependency, cross-platform misery, discipline that depends on the user's container setup).

---

## Decision 6 — Single writer, single judge

**Pushback.** Builder Role B authored fixes (the spec even allowed direct source edits), then issued the verdict on its own fix. Same model grading its own homework. Worse, three things issued pass/fail signals (B's verdict, Reviewer's verdict, the gate) and no doc said which unblocks a phase.

**Decision.** Two rules:

1. **Single writer. Only the Executor ever writes source code.** Builder B loses source write/edit permissions and becomes a fix-plan author writing into `tgate-output/`. Fix plans may carry exact before/after snippets, so trivial fixes stay mechanical: the Executor applies near-verbatim patches. Every source change traces to a plan step authored by a role with no hand on the keyboard. If the Executor botches a verbatim patch, that is a signal to surface, not something to hide by hand-editing over it.
2. **Single judge.** B's PASSED/FAILED verdict is deleted. One source of correctness verdicts: the Reviewer. One arbiter of compilation: the gate. Builder is an author of plans, nothing else.

**Where B's old jobs went**

- *"Reviews implemented code against plan"* decomposes. The deterministic part is a **scope check in code**: changed source paths must be a subset of the paths declared in the phase plan, enforced pre-gate by the pipeline (Decision 1 pattern: a probabilistic seat replaced by code; this is the SCOPE_CREEP intervention, now enforced instead of post-hoc). The semantic part is a criterion on the Reviewer's checklist: the Reviewer receives the phase plan alongside the diff.
- *"Issues PASSED/FAILED"* is deleted outright.

**Re-review is confirmation-scoped, not fresh.** The re-review is a different, smaller prompt: previous ranked findings, patches applied since, and for each finding, resolved / not resolved. New findings only if a patch introduced them. Cheap, bounded, convergent: the fix cycle converges instead of orbiting.

**Gate ordering: determinism first.** The compile/test gate runs **before** the Reviewer, not after. No model spends context reviewing code that does not compile, and the Reviewer receives gate test results as input.

**State machine**

```mermaid
stateDiagram-v2
  [*] --> PLANNING
  PLANNING --> BUILD_PLAN_A : phase planned
  BUILD_PLAN_A --> EXECUTING
  EXECUTING --> GATE_SOFT : executor done
  GATE_SOFT --> REVIEWING : compile + tests green
  GATE_SOFT --> FIX_B : gate failed
  REVIEWING --> NEXT_PHASE : verdict PASSED
  REVIEWING --> FIX_B : verdict FAILED, ranked findings
  FIX_B --> EXECUTING : fix plan applied by executor
  NEXT_PHASE --> GATE_EXHAUSTED : attempts > max
  GATE_EXHAUSTED --> HUMAN_INTERVENTION
```

**Permission matrix (after Decisions 5 and 6)**

| Tool | Planner | Builder A | Builder B | Executor | Reviewer |
|---|---|---|---|---|---|
| read / glob / grep | ✅ | ✅ | ✅ | ✅ | ✅ |
| write (chunked) | output/** only | output/** only | output/** only | ✅ full | ❌ |
| edit | ❌ | ❌ | ❌ | ✅ full | ❌ |
| run_command | ❌ | ❌ | ❌ | gates + allowlist | ❌ |
| **Source writes** | **0 roles** | **0 roles** | **0 roles** | **1 role** | **0 roles** |

**Notes**

- Executor keeps `run_command` for chunk compilation during writes, narrowed to the build-tool allowlist only.
- Builder A's external verification (Context7 cross-referencing) survives as read-only fetching, never as commands.
- Attempt budget spans the whole fix cycle (gate fail or verdict fail both consume an attempt; exhaustion → `GATE_FAIL_EXHAUSTED` → human).

---

## Decision 7 — Two-pass review, user-tunable detection temperature

**Pushback.** Temperature is a generation-time property. A single reviewer at temp 1.0 couples diversity of detection with instability of verdicts. False findings cost whole fix cycles on a local rig: at a measured 6 s per role swap, swapping is the cheap part; the generation and build/test gate time around each cycle is what burns tens of minutes. Finding churn defeats the confirmation-scoped re-review of Decision 6.

**Decision.** Review runs in two passes:

1. **Detection pass** (diversity wanted). Reads diff + phase plan + gate test results at a user-chosen temperature with a logged seed. Its only output: candidate findings, each with severity, affected location, and confidence. Nothing passes or fails here.
2. **Adjudication pass** (determinism wanted). Greedy, temp 0. Verifies each candidate finding against the actual code; keeps, rejects, or refines. Its ranked output is final: non-empty list means verdict FAILED, empty list means PASSED. Grounding rule: a finding that cannot point at code is rejected.

**The detection temperature dial is the user's, fully.** Sampling spread is a "flexible where it doesn't matter" setting; it physically cannot corrupt the verdict because adjudication sits between it and the state machine. Resolution order, highest wins:

1. **Live override** (sidecar, read at the `review_pending` checkpoint): `tgate review-temp <x>` or a TUI control writes `turn_control.json`; the next detection pass consumes it, logs it, clears it. Grace window configurable (`review_pending_grace`, default 0, so unattended runs never pause).
2. **CLI** run-scoped: `tgate run --review-temp <x>`.
3. **Attempt-indexed schedule**: temps per review invocation within a phase. Expresses "strictness ramps with attempts" declaratively: early reviews cast wide, late ones get surgical.
4. **Project default** in `tgate.toml`.

```toml
[review]
detection_temp_default = 0.8
detection_temp_schedule = [0.8, 0.6, 0.4]   # optional, falls back to default
detection_seed = 0                          # 0 = random, logged either way
review_pending_grace = 0                    # wait window for a live override
```

**Pinned, not configurable in v1:** the adjudication pass stays greedy at temp 0. Verdict stability is the invariant that makes fix cycles converge; it is the same invariant as "arbiters are deterministic" (Decision 1). Revisit only with corpus evidence.

**Mechanics.** Before each detection pass the pipeline emits a `review_pending` event with the resolved temp, then honors `turn_control.json` during the grace window. Temperature and seed are recorded in every `llm_start` event, so every review in the log is reproducible. The sidecar is a general seam: `turn_control.json` can later carry per-turn seed, thinking toggles, or model overrides. One mechanism, many future knobs.

**Caveat to document so the dial is not cargo-culted:** temperature changes the width of the hypothesis net, not the rigor of judgment. Low temp samples the modal, conventional reading; high temp casts wider. Strictness lives in adjudication and the grounding rule, not on this dial. And because live overrides are logged, mid-sprint fiddling is at least auditable: correlate manual overrides with outcomes before trusting them.

**Measurement sets the defaults.** The 8-sprint logging rewrite corpus is a ready-made eval set: run detection at 0.3 / 0.8 / 1.2 across three seeds, count findings that survive adjudication against known defects, ship the best precision/recall point as the default. promptfoo carries it as a regression suite (learning schedule, week 6). Defaults chosen by measurement is a claim almost no agent product can make.

**Deferred:** k-sample detection ensembles (N passes, intersect via adjudication). Multiplies wall time on the rig; revisit only if the experiment shows single-pass recall is the bottleneck.

---

## Decision 8 — Structured output: models report findings, code derives verdicts

**Pushback.** PASSED/FAILED drives the state machine, but was parsed from freeform model text. The most important signal in the system was prompt-dependent, violating "enforcement over instruction."

**Decision headline: the word PASSED stops existing in model vocabulary.** The Reviewer never issues a verdict. It reports grounded defects; the pipeline derives the verdict in code. "The gate is the arbiter, not the model's confidence," completed.

### Enforcement chain (each layer catches what the previous cannot)

1. **Server-side grammar.** llama.cpp's OpenAI-compatible endpoint accepts `response_format` with a JSON schema, compiled to a GBNF constraint. The Go client ships the schema with the request; the model physically cannot emit off-schema output.
2. **Client-side semantic validation.** Code validates enums, parses `location` as `path:line`, rejects empty evidence, caps list length (`max_findings`, context budget protection).
3. **Verdict derived, never sampled.** `FAILED iff any finding with severity in fail_on` (default: blocker, major). Minors are logged and shown in the TUI but never block. This kills the nit-death-spiral where a reviewer that always finds something burns the attempt budget forever.
4. **Bounded retry, then intervention.** Non-conforming output gets one regeneration with validation errors appended; a second failure fires a new `OUTPUT_MALFORMED` intervention. Human decides, state preserved.

### Schemas

**Findings** (detection and adjudication passes; IDs stable across passes):

```json
{
  "findings": [
    {
      "id": "F1",
      "severity": "blocker",
      "confidence": "high",
      "location": "app/src/main/.../LogPipeline.kt:88",
      "claim": "Channel is closed in onStop while the worker still consumes",
      "evidence": "close() at L72 races with receive() at L88 in the worker loop"
    }
  ]
}
```

**Degenerate-output hatch (closed).** `{findings: []}` is schema-valid, costs the model zero effort, and derives PASSED: a lazy reviewer escaping through a door the grammar holds open. The findings schema therefore requires a non-empty coverage attestation (`areas_reviewed`, e.g. concurrency, lifecycle, integration, error handling) before the findings list. Skipping work now requires explicitly lying, which is logged and auditable. Degenerate-rate and attestation honesty are measured by the corpus experiment (promptfoo, v0.0), not a standalone spike.

**Confirmation** (re-review per Decision 6):

```json
{
  "confirmations": [{ "finding_id": "F1", "status": "unresolved" }],
  "new_findings": []
}
```

`status` is the enum `resolved | unresolved | regressed`, foreclosing hedged verdicts. Finding IDs are the handoff contract between Reviewer, Builder B's fix-plan prompt, and the state machine.

**Portability:** `llm.py` exposes a `structured()` mode with feature detection. Backends without schema support fall back to a strict line protocol graded by the same validator. Both paths end in layer 2; the pipeline never sees unvalidated text regardless of backend.

### Plan manifests: the same disease, one more organ

Planner and Builder A also produce machine-consumed text. Sprint files and phase plans carry a **machine-readable manifest block** (fenced `tgate:plan` section) with at minimum `paths`, `depends_on`, `exit_criteria`. Prose stays for humans; the manifest is what code consumes. The Decision 6 scope check reads the manifest, not prose-parsed paths. Same validator, same `OUTPUT_MALFORMED` intervention, grammar constraints where the backend supports them.

### Inputs to the state machine after Decisions 5-8

| Input | Consumed by | Enforcement |
|---|---|---|
| Compile/test result | gate | subprocess exit code |
| Scope compliance | pipeline | filesystem diff vs plan manifest |
| Chunk compliance | write tool | physical rejection |
| Review verdict | pipeline | derived from schema-validated findings |
| Confirmation status | pipeline | enum-constrained, ID-stable |

Every path in is a deterministic check or a schema-validated model output. Freeform prose survives exactly where generation is the point: plans and code.

**Doc fallout.** Reviewer role section: "issues PASSED/FAILED verdict" is deleted. The `verdict` event becomes structured (findings list, derived boolean, rule shown). Builder B fix-plan prompts consume findings by ID. New intervention type `OUTPUT_MALFORMED`. Config additions: `[review] fail_on`, `max_findings`; `[llm] structured_output = "auto"`. Planning doc's shape-validation (required sections, one regen, then intervention) is superseded by manifest validation plus prose guidance.

---

## Decision 9 — Plan drift: a proposal, never a contract

**Pushback.** `tgate plan` pre-bakes sprint files before code exists; the spec's answer to divergence is one sentence ("regenerate the affected sprint file"). The hard problems are unanswered: how staleness is detected, what propagates, and what a replan reads as ground truth.

**Decision headline: pre-baked sprint files hold intention, not implementation.** Precise mode already re-derives implementation detail per phase against committed source, so drift only matters at the sprint level. A sprint file is a proposal; the contract is the spec, the arbiter is the repo.

### Binding vs advisory

| Content of sprint_N.md | Status | Rationale |
|---|---|---|
| Exit criteria | **Binding** | The goal, spec-made-operational. A change means the spec changed or was misunderstood |
| `depends_on` IDs | **Binding** | Integrity-checked: IDs must exist and report completed in the event log |
| Path lists | Advisory hints | Facts about the repo; phase planning re-derives them |
| Approach prose | Advisory | Prior art, not a promise |
| Gotchas snapshot | Advisory | The DB is the source of truth; the snapshot is a cache |

Consequence: drift normally invalidates *assumptions* (mechanically detectable, self-healing), not *intent* (human territory).

### Detection, cheapest first

- **L0 preflight** (deterministic, before every sprint, always): promised paths exist in the tree; declared dependencies report `phase_end` in the log; spec hash matches the one recorded at `plan_rendered`. Pure code. The classic stale file ("modify src/Foo.kt" after Foo was renamed) is a filesystem check, not a judgment call.
- **L1 divergence flags** (deterministic, during execution, always): signed-off scope deviations, WRONG_DIRECTION and PLAN_CONTRADICTION interventions, and Builder A's spec-gap findings (the spec already tasks Builder A with catching gaps; its report uses the Decision 8 findings schema extended with a `plan_gap` type). Each flag marks downstream dependents dirty.
- **L2 semantic audit** (model pass, off by default): compares a dirty sprint's assumptions against diff history. Dirty sprints only. Emits a `REPLAN_PROPOSAL`, never an action. Enable when L0+L1 demonstrably miss things.

### Propagation: drift is a graph

`depends_on` gives make semantics: one dirty node dirties its transitive closure and nothing else. Regeneration is targeted; `tgate status` renders the dirty graph so the human sees what drifted and why. Planner guidance: declare `depends_on` only where exit criteria genuinely rely on the artifact; hallucinated edges are caught by the binding check, over-declaration turns every hiccup into a global replan.

### The replan contract

`tgate replan -s N` (interventions, plus auto on L0/L1 dirt) feeds the planner:

1. Current committed tree (source of truth for facts),
2. the original sprint file, explicitly demoted to "prior art, possibly wrong",
3. the event-log slice covering its dependencies since `plan_rendered`,
4. the spec (source of truth for intent, never demoted),
5. the gotchas DB for the stack.

Precedence: repo wins on facts, spec wins on intent, the plan file wins on nothing. Output is a revised sprint file + manifest, schema-enforced, with `plan_rendered(delta, trigger)`: paths changed, criteria changed, dependencies added. The diff is logged; drift is auditable.

### The human gate: one rule

**A replan may rewrite advisory content freely; it may not change exit criteria or dependencies without a human.** Delta touches advisory fields only: auto-apply, log, continue. Delta touches binding fields: PLAN_CONTRADICTION intervention. Self-healing with a tripwire around the only thing that matters.

### Doc fallout and honest edges

- "Regenerate the affected file" is superseded by: layered detection + dirty graph + replan contract + binding/advisory rule.
- New events: `plan_preflight_result`, `mark_dirty`; `plan_rendered` gains `delta` and `trigger` fields.
- Builder A spec-gap reports use the findings schema (Decision 8) with a `plan_gap` type; their consequence is mark-dirty, not workaround.
- Drift reasons stay in sprint history, not the global gotchas DB: spec gaps are project-scoped, gotchas are tech-stack scoped. Keeping them separate keeps the DB reusable.
- Spec-to-sprint mapping is hash-only in v1 (spec edited mid-run → preflight flags → human decides). Per-section diffing is the natural v2.
- Fast mode is more drift-exposed than Precise; the dirty graph is the mitigation. Precise stays the default.

---

## Decision 10 — Scope: the riskiest-first vertical slice

**Pushback.** v1 as specced is huge (five roles, TUI, planning system, gotchas DB, six-week curriculum in parallel) and the build order lists components foundation-first. Missing: the smallest thesis-proving run, retiring risk in riskiest-first order.

The real risks are not chunked executor writes (PoC-backed). They are: (a) schema/grammar-constrained output from actual local models at actual quants, and (b) fix-cycle convergence with a confirmation-scoped reviewer. The slice must exercise both.

### Day 0: the keystone spike — results in

1. **Structured output:** retired as a risk. With Q6+ quants, grammar-constrained decoding makes conformance structural: once the schema compiles to GBNF, off-schema output is unrepresentable, so the conformance test could not fail and is not run. The residual risks are semantic and moved downstream: degenerate outputs (closed by the Decision 8 coverage attestation) and schema-conformant-but-shallow findings (measured by the corpus experiment and promptfoo in v0.0).
2. **llama-swap switch latency: measured at 6 s for a Q8 model spanning both cards.** Verdict: swap overhead is noise. A happy-path phase carries ~4-5 role transitions (about 30 s); a fix cycle ~3; the generation and gate time around them runs tens of minutes per phase, so swapping sits in the 1-5% range of wall time. Same-model sequential passes (detection then adjudication, re-reviews, and any future k detection samples) stay resident and cost zero swaps.

**Deployment lever (2-card rig):** pin the Executor model hot on one card; rotate the thinking models (Planner, Builder, Reviewer) through the other. The Executor is the most frequently called role (every chunk write, every fix application), so keeping it resident deletes the most common swap entirely. Side note: the retired 9B orchestrator role would have been resident full-time; Decision 1 already freed that VRAM.

### v0.0: one real phase, three roles, hand-written input

Executor (single writer, chunked writes, run_command allowlist), Reviewer (two-pass), Builder B (fix plans only). Hand-written phase plan (manifest + prose) stands in for `tgate plan` and defines its input contract.

**In:** event log + replay + pause/resume; enforced tool layer; minimal state machine (Precise only, one phase at a time, attempt budget, interventions as clean pauses); configured subprocess gates; Decision 6 scope check; minimal L0 preflight (path checks, validates the manifest concept); `tgate log` (event-log pretty-printer) instead of a TUI.

**Out:** Planner, Builder A, gotchas DB, `tgate plan`/replan/dirty graph (manifest contract keeps the wiring open), TUI, Fast mode, per-role thinking configs, adapter, embeddings, registry.

A few thousand lines of deliberately unshippable Go. A machine for validating mechanics, not a product.

### Acceptance: sprint 9 of the corpus

- **The run:** reconstruct a before-state from git (pre-rewrite revision) or take a sibling module as a fresh task; execute through the harness. Pass = gates green within budget, or clean, legible intervention exhaustion. Both are passes: failing cleanly and explaining itself is the promise.
- **The crash test:** `kill -9` mid-executor-chunk, resume, complete. Zero corrupt state.
- **The violation battery** (deterministic doubles, no models): oversized write rejected; out-of-scope edit caught; malformed findings rejected → one retry → `OUTPUT_MALFORMED`; unlisted command refused.

### Roadmap

- **v0.1:** Planner + `tgate plan` + gotchas DB. The loop closes. Self-hosting starts: tgate sprints build tgate itself; the Go/CLI gotchas DB fills from tgate's own scars.
- **v0.2:** Builder A, full intervention taxonomy, replan/dirty graph, Fast mode, Bubble Tea TUI (renders an existing log; Decision 3 again).
- **v1.x, evidence-gated:** planner adapter (needs baseline measurements), retrieval v2 embeddings (needs DB volume), k-sample detection (needs Decision 7 experiment results).
- **Learning schedule re-anchored:** weeks 1-3 unchanged; week 6 (promptfoo, eval methodology) attaches to v0.0, since the reviewer temperature experiment needs the two-pass reviewer; weeks 4-5 artifacts become v1.x deliverables. Learning funds measured upgrades; it does not compete with the baseline.

**Supersedes the spec's five-step priority order.** Mapping: v0.0 = build-order steps 1-3 restricted to three roles plus reviewer; v0.1 = step 4; v0.2 = steps 5-7.

---

## Immediate next actions

1. Keystone spike: done. Swap latency measured (6 s, Q8, two cards); structured-output conformance retired (see Decision 10). Remaining checks (degenerate-rate, evidence quality) ride the corpus eval in v0.0.
2. Pick the acceptance task: pre-rewrite revision of the logging module, or a sibling module.
3. Commit the Decision 5-10 amendments back into the spec and component design docs (or fork them as v0.2).
4. Scaffold the Go module tree per the component design layout, executor role first.
