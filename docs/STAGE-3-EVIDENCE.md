# Stage 3 evidence — v0.2

Local checks: **go1.27.4 darwin/arm64**. `go build ./...`, `go vet ./...` and
`go test -count=1 ./...` are green.

## T3.1 — Builder A

- New `BUILD_PLAN_A` stage: in precise mode a sprint file (no hand-written
  phase file) is first sent to Builder A, which writes
  `sprint_N_phase_P.md` and `sprint_N_phase_P.gaps.json`.
- Builder A cross-references the current tree through read/glob/grep and the
  source context; it cannot write source.
- Gap reports are validated as `findings.Review`; every finding is typed
  `plan_gap` (the Finding schema now carries an optional `type`). Gaps are
  logged as `findings(kind=plan_gap)` and mark downstream sprints dirty.
- Both outputs are regenerated once on validation failure, then a clean
  `OUTPUT_MALFORMED` intervention.
- Builder B had the same failure in the full acceptance run: it explored for
  14 turns and exceeded the 131k context. The loop now removes read/glob/grep
  after turn 3 for Builder B too (write-only, max 8); a resumed run wrote the
  fix plan by turn 7.
- On a large real module Builder A explored without writing. The loop now
  physically removes read/glob/grep after turn 3 and leaves only `write`
  (max 12 turns); `TestLoopToolsForTurnRemovesExploration` covers the
  enforcement. Rig rerun on the same module: Builder A wrote a 9.1 KB phase
  plan and a gap report by turn 3, preflight passed, and the run reached
  `EXECUTING`. After adding the prose/gap consistency rule, a second run
  emitted a matching `plan_gap` (severity `major`)
  and preflight still passed.

Tests: `TestBuilderAGeneratesPhasePlan`,
`TestBuilderAPlanGapMarksDownstreamDirty`.

## T3.2 — Dirty graph and status

- `planning.LoadGraph` reads `depends_on` from sprint files.
- `MarkDirty` appends `mark_dirty` to every transitive dependent's log;
  `Dirty` replays those logs and clears a sprint on a `plan_rendered` with
  `trigger=replan`.
- `tgate status` renders the graph and derived state; `--json` for machines.
- L1 interventions (`WRONG_DIRECTION`, `PLAN_CONTRADICTION`, `SCOPE_CREEP`)
  mark downstream sprints dirty; plan gaps do the same.

## T3.3 — Replan

`tgate replan -s N` calls the Planner with the Decision 9 precedence: repo
facts, spec intent, original sprint file as prior art, event slice, gotchas.
It writes to `sprint_N.replan.md` first.

- Advisory delta (paths/create/modify/prose): applied, `plan_rendered`
  `trigger=replan` logged, dirty state clears.
- Binding delta (`exit_criteria`, `depends_on`): the current sprint file is
  untouched; the proposal stays, a `PLAN_CONTRADICTION` intervention is
  logged, and dependents are marked dirty.

Tests: `TestReplanAppliesAdvisoryDeltaAndClearsDirty`,
`TestReplanBindingDeltaIsProposalOnly`.

## T3.5 — Fast mode

Precise mode goes `PLANNING -> BUILD_PLAN_A -> EXECUTING`; fast mode goes
`PLANNING -> EXECUTING` directly, using the sprint file as the phase plan.
The drift exposure is the reason precise stays the default.

Test: `TestFastModeSkipsBuilderA`.

## T3.4 — full intervention taxonomy + decision sidecar

- All eight types are reachable: `GATE_FAIL_EXHAUSTED` (budget),
  `LOOP_DETECTED` (repeated identical non-empty gate tail),
  `WRONG_DIRECTION`/`HUMAN_OVERRIDE` (`tgate intervene`), `PLAN_CONTRADICTION`
  (L0 preflight, replan binding delta), `SCOPE_CREEP`, `ENVIRONMENT_FAILURE`,
  `OUTPUT_MALFORMED`.
- `decision.json` schema: `intervention`, `decision` (`retry|abort|accept`),
  `note`, `signed_by`. `tgate resume` consumes it, logs a `decision` event, and:
  - `retry` resets the attempt budget only after exhaustion and re-enters
    planning (other stages resume where they stopped);
  - `abort` returns cleanly (`ErrDecisionAbort`) with state preserved;
  - `accept` promotes a replan proposal, logs `plan_rendered(trigger=replan,
    decision=accept)`, and clears dirt.
- `tgate decide` writes the sidecar; the TUI writes the same file.

Tests: `TestLoopDetectionOnRepeatedGateFailure`,
`TestDecisionAbortStopsBeforeModelCall`,
`TestDecisionAcceptAppliesReplanProposal`,
`TestDeriveDecisionRetryResetsBudget`.

## T3.6 — read-only Bubble Tea TUI

`tgate status` opens `internal/tui`: a Bubble Tea + Lipgloss view that polls
the event log every second and renders the sprint graph, dirty reasons,
selected sprint stage/verdict/attempts, current findings, recent events, and
the review temperature. Keys: `t` cycles detection temp and writes
`turn_control.json`; `y`/`n`/`u` write `decision.json` retry/abort/accept;
`s` selects a sprint; `r` refreshes; `q` quits. It never calls pipeline
methods. `tgate status --plain` and `--json` are the non-TUI forms.

Test: `TestViewModelAndSidecars` (view renders, temp and decision sidecars are
written).

## T3.7 — reorder phase

`manifest.after = [phase numbers]` declares optional phase-level dependencies.
`planning.OrderPhases` topologically sorts when `reorder_enabled` (default ON,
explicit `false` opts out), numeric tie-break, and rejects cycles, missing
phases and self-dependencies as dependency contradictions.

Tests: `TestOrderPhasesRespectsAfter`,
`TestOrderPhasesRejectsContradictions`.

## Real-model Stage 3 run (rig)

Endpoint `http://<rig-ip>:11434/v1`. A scratch Go module had only
`go.mod`, an empty `main.go`, a sprint file, and `mode = "precise"`. Builder A
`qwen38` read the tree, wrote `sprint_1_phase_1.md` (1.6 KB) and an empty gap
report; scope/preflight accepted the plan.

Executor `qwen36-coder-q5` added `Greet` and `main_test.go`; both gates
passed. Reviewer `qwen38` found one minor issue (empty `t.Run` name hides the
empty-name test case), adjudication confirmed it, and the derived verdict was
`PASSED` because minors never block.

Observed: 138 events, `BUILD_PLAN_A -> EXECUTING -> GATE_SOFT -> REVIEWING`,
generation 15,825 ms, review 19,958 ms, gates 115 ms, total 57,721 ms.

## Real replan on the rig

After the real Stage 3 phase, `tgate replan -s 1 --spec SPEC.md` ran `qwen38`
against the same project. The proposal correctly moved `main_test.go` from
`create` to `modify` (the file existed) and added it to `paths`. That is an
advisory delta, so it was applied: `sprint_1.replan.md` replaced
`sprint_1.md`, `plan_rendered(trigger=replan)` was logged, and no human gate
was raised. The binding fields (`exit_criteria`, `depends_on`) were unchanged.

## Still open

- T1.17/T1.18 corpus acceptance remains pending as in Stage 1.


## Multi-sprint dirty-graph demo (2026-11-19)

Recorded in `docs/T1.19-MULTISPRINT.md`: a real Builder A `plan_gap` marked
Sprint 2 dirty, `tgate status --plain` showed the edge, `tgate replan -s 2`
applied an advisory delta and cleared it, and a dependency preflight blocked
Sprint 2 until Sprint 1 completed. Sprint 1 passed; Sprint 2 ended in a clean
`GATE_FAIL_EXHAUSTED` after its fix cycle. Raw evidence logs were removed in
the v0.0.1 privacy scrub; see `docs/T1.19-MULTISPRINT.md`.
