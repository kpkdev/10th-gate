# AGENTS.md — The 10th Gate (`tgate`)

You are implementing this repo. This file is your contract. It exists so the
project's guarantees survive handoff between agents and humans.

## What this project is

`tgate` is a rigid, gated sprint harness for AI-assisted software engineering
running on a local inference rig (llama.cpp + llama-swap, AMD cards, Q6+
quants, OpenAI-compatible endpoints only). The harness, not any model,
owns sequencing. Read, in this order, before writing any code:

1. `docs/IMPLEMENTATION-PLAN.md` — stages, tasks, acceptance criteria. **Your
   work queue. Do tasks in the listed order.**
2. `docs/COMPONENT-DESIGN.md` — module layout, event types, permission
   matrix, state machine, the ten decisions condensed.
3. `docs/PRODUCT-SPEC.md` — product intent. Consult when a plan task is
   ambiguous about *why* a feature exists.
4. `docs/DESIGN-DECISIONS.md` — full rationale for Decisions 1–10. Read the
   relevant entry before changing anything listed under Invariants.

## Invariants (non-negotiable)

If a task seems to require violating any of these, stop and report the
conflict instead of working around it. Each has a rationale in the decisions
doc.

1. **Code owns sequencing, models own content.** No model ever utters a
   verdict; verdicts are derived in Go from schema-validated findings via
   `DeriveVerdict` and `fail_on`. Never add "output PASS/FAIL" to a prompt.
2. **No shell. Anywhere.** `run_command` takes `{program, args}`, matched
   against a per-project allowlist, executed via `exec.Command` with locked
   cwd, sanitized env, mandatory timeout. Never add pipes, redirection,
   shell invocation, or a string-splitting escape hatch.
3. **Enforcement over instruction.** If you catch yourself adding a prompt
   rule where a tool constraint, validator, or type could enforce it, the
   task is wrong, not the model. Chunk size, path rules, write roots, output
   schemas: enforced, never requested.
4. **Single writer, single judge.** Only the Executor writes source (chunked
   writes, physically capped). Only the Reviewer produces findings, and only
   code derives the verdict. Builder B writes fix plans to output only.
   Never widen a role's tool registry.
5. **Gates before review.** Derive-review order is fixed: the reviewer never
   sees non-compiling code and always receives gate results as input. Gate
   exit codes are truth; output patterns are labels only.
6. **State is the append-only JSONL event log.** Never mutate or truncate
   `events.jsonl`. Current state is derived by replay. Every transition is
   logged before it proceeds; the closed event-type set in
   `internal/state/event.go` changes only with a version bump and a note.
7. **Nothing pretends to work.** No stub that returns nil to satisfy a
   caller, no swallowed errors, no fake success paths, no invented
   model/API capabilities. Unwired subsystems return explicit not-wired
   errors (the scaffold sets the pattern).
8. **Dependency discipline.** Stdlib plus cobra, go-toml/v2, and (when their
   tasks arrive) modernc.org/sqlite and bubbletea/lipgloss. No LLM SDKs:
   the endpoint is spoken to over `net/http`, SSE included, hand-rolled.
   No new dependencies without a stated reason in the commit.

## Working rules

- **Riskiest-first, in plan order.** Do not "clean up" Stage 2/3 code, add
  TUI stubs, or front-run later stages unless a Stage 1 task literally
  requires it.
- **Every task is demoable.** A task counts as done when its named demo in
  the implementation plan runs. Compile success is necessary, never
  sufficient.
- **Tests with doubles.** The violation battery (`T1.16`) and everything
  testable without a model are tested without a model. Model-dependent
  behavior is demoed on the rig, not mocked into pretend success.
- **Small, honest commits.** One plan task ≈ one reviewable change. Say what
  is not done in the commit body.
- **When a plan task conflicts with scaffold reality** (the scaffold was
  authored without a local Go toolchain; expect minor compile fixups in
  T0.1), fix the scaffold in the direction of the design docs, not the
  other way around.

## Definition of done, per task

1. `go build ./... && go vet ./...` clean.
2. `go test ./...` green, with new tests for new enforcement.
3. The task's named demo executed and its observable result summarized
   in the PR/commit (event-log excerpt for pipeline work).
4. No invariant touched. If one was, it is called out explicitly and
   justified against the decisions doc — never silently.

## Start here

Task T0.1, on the rig: `go mod tidy && go build ./... && go vet ./...`,
fix trivial fixups, record the Go version. Then follow the Immediate
Sequence at the bottom of `docs/IMPLEMENTATION-PLAN.md`.

*You shall not pass unless it compiles.*
