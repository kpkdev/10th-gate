
# The 10th Gate — Product Spec v0.2

Consolidates the v0.1 product spec plus Decisions 5–10. Full rationale and decision history: see the design revisions log. Changelog at the end.

## Name & Identity

**Name:** The 10th Gate
**CLI command:** `tgate`
**Tagline:** You shall not pass (unless you compile)

## What It Is

A rigid, structured, gated sprint harness for AI-assisted software engineering. Not another coding agent. A disciplined delivery system where the AI works inside your structure, not the other way around.

The model is a commodity. The harness is the advantage.

## Core Philosophy

- **Rigid where it matters** — sprint sequencing, compilation gates, handoff contracts, one writer, one judge are non-negotiable
- **Flexible where it doesn't** — model assignments, detection temperature, phase options are the user's dials, not the harness's
- **Models report, pipelines decide** — no model ever issues a verdict. Defects are enumerated as grounded findings; verdicts are derived in code
- **Enforcement over instruction** — anything a model might violate is physically enforced by the tool layer, never requested in a prompt
- **Accumulating knowledge** — every gotcha learned benefits every future project on the same tech stack
- **Don't force the user** — explain, suggest, respect their hardware (quants, cards, budgets) and their judgment

## Architecture

```
tgate.toml → template rendering (everything the model sees is inspectable)
    ↓
Pipeline: a Go state machine (the orchestrator is tgate itself)
    ↓
phase plan (manifest + prose) → Executor → scope check →
GATE_SOFT (compile + test, deterministic) →
Review (detection → adjudication) → derived verdict → next phase / fix cycle
    ↓
events.jsonl (replayable state, audit trail, TUI source)
gotchas.db (global, stack-scoped)
```

### File Layout

```
~/.tgate/
  gotchas.db                     # global gotchas, stack-scoped, survives --fresh
  history.db                     # global sprint history (internal/history, `tgate history`)
  config.toml                    # global defaults

10th-gate-project.md             # project-scoped stack/gates, version controlled
~/.config/10th-gate/tgate.toml   # machine-wide models/endpoints (Windows: %LOCALAPPDATA%)
./tgate-output/                  # ephemeral, gitignored
  plan/sprint_1..N.md            # manifest + prose per sprint
  sprint_N/events.jsonl          # the state log
  sprint_N/turn_control.json     # live per-turn overrides (detection temp, ...)
  sprint_N/decision.json         # human responses to interventions
```

## Config Schema — `tgate.toml` (v0.2)

```toml
[project]
root = "."
# Tech stack lives in project-scoped 10th-gate-project.md, not here.

[models]
architect = "ornith35b-think"
builder = "qwen38"
executor = "qwen35b-fast"
reviewer = "qwen38"
# No orchestrator model. Sequencing is code.

[roles]
architect_thinking = true
builder_thinking = true
executor_thinking = false
reviewer_thinking = true

[review]
detection_temp_default = 0.8              # the user's dial: net width, not rigor
detection_temp_schedule = [0.8, 0.6, 0.4]  # strictness ramps with attempts
detection_seed = 0                        # 0 = random, logged either way
review_pending_grace = 0                   # seconds to accept a live override
fail_on = ["blocker", "major"]             # verdict is derived, never sampled
max_findings = 20

[pipeline]
mode = "precise"                           # precise | fast
reorder_enabled = true
chunk_size_lines = 300
max_gate_attempts = 2

[gates]
compile = ["./gradlew", ":app:assembleDebug"]
test = ["./gradlew", ":app:testDebugUnitTest"]

[[tools.allowed_commands]]
program = "git"
args_prefix = ["diff", "status", "log"]

[llm]
endpoint = "http://127.0.0.1:8080"         # default transport
api_key_env = "TGATE_API_KEY"               # optional; per-role override below
structured_output = "auto"                  # auto | require | json_schema | json_object | guided_json | line

# Optional per-role transports. Keys may be role names or exact model IDs.
[model_endpoints]
architect = "https://api.deepseek.com/v1"

[model_api_key_env]
architect = "DEEPSEEK_API_KEY"

[output]
dir = "./tgate-output"
clear_on_start = false
diagnostic = false
```

## Agent Roles

### Architect
Largest thinking model, thinking ON. Reads spec and committed source. Writes sprint plans: a machine-readable manifest (paths, depends_on, exit criteria) plus prose. Precise mode plans one phase at a time using actual committed source as ground truth. Never creates source files.

### Builder
**Role A:** detailed build plan for a single phase; cross-references source; spec gaps surface as `plan_gap` findings that mark downstream sprints dirty. Never creates source files.
**Role B:** fix plans only, constructed from adjudicated findings by ID. May embed exact before/after snippets so the Executor's application is mechanical. No source edits. No verdict. An author of plans, nothing else.

### Executor
The only role that writes source. Implements exactly what the plan specifies. Chunk limits are enforced physically by the write tool. `run_command` limited to gates plus the allowlist. Two attempts per failure, then stops and reports the raw error with no self-diagnosis.

### Reviewer
Two passes, and never a verdict.
- **Detection pass:** temperature is the user's dial (default 0.8; schedule ramps down across attempts; live override via `turn_control.json` consumed at the `review_pending` checkpoint). Varied, logged seed. Output: candidate findings plus a coverage attestation (`areas_reviewed`), schema-constrained.
- **Adjudication pass:** greedy, temp 0. Verifies each candidate against the code. Grounding rule: a finding that cannot point at code is rejected. Output: ranked, confirmed findings.
- **Verdict:** derived by the pipeline. FAILED iff any confirmed finding has severity in `fail_on`. Minors are logged, shown in the TUI, and never block. The word PASSED does not exist in model vocabulary.

### Orchestrator
Deleted as a model role. The orchestrator is tgate itself: a deterministic Go state machine owning dispatch, gates, attempt budgets, loop detection, and interventions.

## Permission Matrix

| Tool | Architect | Builder A | Builder B | Executor | Reviewer |
|---|---|---|---|---|---|
| read / glob / grep | ✅ | ✅ | ✅ | ✅ | ✅ |
| write (chunked) | output/** only | output/** only | output/** only | ✅ full | ❌ |
| edit | ❌ | ❌ | ❌ | ✅ full | ❌ |
| run_command | ❌ | ❌ | ❌ | gates + allowlist | ❌ |

Source writes: exactly one role. Every input to the state machine: deterministic or schema-validated.

## Commands & the Threat Model

There is no shell anywhere in the process tree. The tool is `run_command {program, args}`: allowlist match first, then `exec.Command` with locked cwd, sanitized env, mandatory timeout, full argv and exit code logged. No heredocs, no pipes, no redirection, because nothing parses them. Threat model, stated honestly: models can run the project's build tools, nothing else. Read-only glob/grep/read tools replace shell inspection. Never allowlist a program wholesale (`git checkout`, hooks, and `core.editor` all write files).

## Pipeline Flow

```
Architect → Builder A → Executor → scope check → GATE_SOFT (compile + test) →
detection → adjudication → derived verdict → PASSED → next phase

Derived FAILED → Builder B fix plan → Executor → GATE_SOFT →
confirmation re-review (resolved / unresolved / regressed per finding ID)

Budget spans the whole cycle; exhaustion → GATE_FAIL_EXHAUSTED → human
```

Deterministic checks run before probabilistic ones: nothing reviews code that does not compile, and the reviewer receives gate test results as input.

## Phase Execution Modes

**Precise (default):** plan one phase, execute, gate, re-plan next phase against actual committed source. More model passes, no plan-reality drift.
**Fast:** plan all phases, execute, gate. Quicker, more exposed to drift; the dirty graph (below) is the mitigation.

## Chunking

Enforced physically: the write tool rejects payloads above `chunk_size_lines` with an instructive tool error. Model compliance stops mattering. Real production data from the PoC: 33KB phase file, 4 chunks (7/5/5/15KB). Dashboard metric: chunks per phase; dense phases become candidates for splitting.

## Paths

All paths relative to project root, enforced by the sandbox as parameter validation, not requested in prompts. Absolute paths and `..` escapes are rejected at the API boundary.

## Reviews & Findings

Schemas: findings `{id, severity, confidence, location, claim, evidence}`; coverage attestation `areas_reviewed` (non-empty; closes the degenerate `{findings: []}` lazy-pass hatch); confirmation `{finding_id, status: resolved | unresolved | regressed}` plus optional `new_findings`. Finding IDs are stable across passes and are the handoff contract into fix plans.

Enforcement chain: server-side grammar (`response_format` JSON schema → GBNF), client-side semantic validation, derived verdict, one regeneration attempt with validation errors appended, then an `OUTPUT_MALFORMED` intervention. Backends without schema support use a strict line protocol graded by the same validator. Both paths end in the validator; the pipeline never sees unvalidated text.

## Planning, Manifests & Drift

Every sprint file carries a machine-readable manifest (fenced `tgate:plan` block: paths, depends_on, exit criteria) beside prose for humans.

| Manifest content | Status |
|---|---|
| Exit criteria | **Binding** |
| depends_on IDs | **Binding** (must exist and report completed) |
| Path lists, prose, gotcha snapshots | Advisory |

Detection: **L0** deterministic preflight before every sprint (paths exist, dependencies completed, spec hash unchanged); **L1** divergence flags during execution (signed scope deviations, interventions, Builder A `plan_gap` findings); **L2** semantic audit, off by default. Dirt propagates transitively through `depends_on` (make semantics); `tgate status` renders the dirty graph.

Replan contract: current committed tree (facts) + event-log slice + spec (intent) + original sprint file (prior art, wins on nothing) + gotchas. The revised manifest is logged with its delta. Human gate: advisory content self-heals; binding content changing requires the human (`PLAN_CONTRADICTION`). Failure cleanly and legibly is the promise.

## Gotchas Database

`~/.tgate/gotchas.db`, stack-scoped, append-only, deduplicated at write time on (tech_stack, normalized what). Every Android project benefits from every other Android project's scars. Project-specific drift reasons stay in sprint history, not here, so the DB stays reusable across projects. Community registry remains a future v2.

## Intervention Types

```
GATE_FAIL_EXHAUSTED   — budget spent, builder replanned, still failing
LOOP_DETECTED         — same error string across attempts, detected in code
WRONG_DIRECTION       — executor diverged from plan intent (human-spotted)
PLAN_CONTRADICTION    — binding manifest content would change
SCOPE_CREEP           — writes outside the phase manifest
ENVIRONMENT_FAILURE   — tooling/infrastructure broken
HUMAN_OVERRIDE         — user stopped the pipeline
OUTPUT_MALFORMED      — structured output failed validation twice
```

All interventions pause cleanly, state preserved, resumable.

## TUI

Bubble Tea, strictly read-only: renders the event log (phases, gates, findings with derived-verdict badges, interventions, builder verifications, dirty sprint graph) and gotchas. Live controls write `turn_control.json`; the pipeline consumes it at the `review_pending` checkpoint during a configurable grace window. Decisions travel through disk; the TUI never calls pipeline methods.

## Plan Mode — `tgate spec`

Plan mode is the conversation before the plan. It uses the model assigned to
`[models] architect` during `tgate init` (falling back to the Builder model when
unset). The user talks the idea out; `/spec` asks for one complete fenced
Markdown document, which tgate writes to `SPEC.md`. `/show`, `/clear`,
`/help`, and `/quit` round out the REPL. A transcript is written to
`tgate-output/plan-chat.md`.

Plan mode never writes source and never starts a sprint. The handoff is:

```
tgate spec -> SPEC.md -> tgate plan -> sprint_N.md -> tgate run
```

## Setup Wizard — `tgate init`

```
1. Detect git root → project root; read `10th-gate-project.md`; if absent,
   detect tech stack from build files, ask if ambiguous, and write the file
   (`tech_stack: Go`)
2. Ask for endpoints (no scanning, no assumptions); assign models to
   Architect, Builder, Executor, Reviewer with plain-English explanations
   (architect covers plan mode and sprint decomposition; no orchestrator:
   sequencing is tgate itself)
3. Thinking mode per role, defaults shown, override allowed
4. Review settings: detection_temp_default + schedule (the dial explained:
   net width, not rigor), fail_on, max_findings, review_pending_grace
5. Gate commands (compile/test), allowlist entries
   (warn: prefix-match read-only subcommands, never wholesale)
6. Precise vs Fast (tradeoff explained); chunk size; output dir
7. Write the machine-wide tgate.toml and project 10th-gate-project.md; seed gotchas.db for the stack; open TUI
```

## CLI

```
tgate init                 # setup wizard
tgate spec                 # plan mode: chat with the architect; /spec writes SPEC.md
tgate plan                # spec + gotchas → sprint_N.md (manifest + prose)
tgate replan --sprint N    # targeted regeneration of a dirty sprint
tgate run --sprint N [--fresh]
tgate status              # TUI
tgate log                 # pretty-print events.jsonl (the v0.0 dashboard)
tgate pause | resume
tgate review-temp <x>      # live override for the next detection pass
```

## Roadmap (supersedes the v0.1 priority order)

**Keystone spike (done).** Swap latency measured: 6 s for a Q8 model spanning both cards → swap overhead is noise (1–5% of phase wall time); the unit of cost is the fix cycle. Structured-output conformance is structural under grammar constraints; the spike is retired. Deployment lever: pin the Executor model hot on one card; rotate thinking models through the other.

**v0.0 — the slice.** One real phase, three roles (Executor, two-pass Reviewer, Builder B), hand-written phase plan as input contract. Event log + replay + pause/resume, enforced tool layer, minimal state machine (Precise only), configured gates, scope check, L0 preflight, `tgate log` instead of a TUI. Deliberately unshippable; a machine for validating mechanics. Acceptance: a corpus sprint green within budget or cleanly, legibly exhausted; `kill -9` mid-chunk resumes with zero corruption; the violation battery (oversized write rejected, out-of-scope edit caught, malformed findings retried then `OUTPUT_MALFORMED`, unlisted command refused).

**v0.1.** Architect + `tgate plan` + gotchas DB. The loop closes. Self-hosting starts: tgate sprints build tgate itself.

**v0.2.** Builder A, full intervention taxonomy, replan/dirty graph, Fast mode, Bubble Tea TUI.

**v1.x — evidence-gated.** Fine-tuned architect adapter (needs baseline architect measurements), gotchas retrieval v2 with embeddings (needs DB volume), k-sample detection ensembles (needs the Decision 7 corpus experiment).

## Tech Stack

Go, with a single static binary and trivial cross-compile: `cobra` (CLI), `pelletier/go-toml/v2` (config), `modernc.org/sqlite` (pure Go, no CGO), Bubble Tea + Lipgloss (TUI), `net/http` with a manual SSE line reader (~200 lines, no client library), JSON-schema validation for structured output.

Boundary statement: the ML learning track (fundamentals, fine-tuning, embeddings) stays Python and produces artifacts (adapter files, an embedding endpoint) that the Go harness consumes over protocol. The harness being Go does not mean everything is Go.

## Proof of Concept

The workflow was exercised by hand before a line of harness code: a complete bottom-up rewrite of a Java Android logging module for a war crimes tribunal, eight sprints, 96+ tests. Trust-all TLS, hardcoded auth tokens, deprecated `AsyncTask`, `AlarmManager` Doze ignores, 35,000 dropped messages, fake UTC timestamps, all replaced: WorkManager, coroutines, Dagger DI, `KeystoreTokenVault`, a single-consumer `Channel<LogRequest>`. Built on a Radeon AI Pro R9700 with llama.cpp + llama-swap. No cloud. No Cursor. No vibes.

## Changelog v0.1 → v0.2

- Platform: Python/Textual → Go/Bubble Tea
- Orchestrator model role deleted; the state machine from the component design is now the spec
- bash removed: `run_command` with per-project allowlist (Decision 5)
- Single writer, single judge; Builder B's verdict deleted (Decision 6)
- Two-pass review, fully user-tunable detection temperature (Decision 7)
- Schema-enforced findings, coverage attestation, derived verdicts, `OUTPUT_MALFORMED` (Decision 8)
- Plan manifests, dirty graph, replan contract, binding/advisory human gate (Decision 9)
- Priority order replaced by the riskiest-first roadmap; spike results recorded (Decision 10)
