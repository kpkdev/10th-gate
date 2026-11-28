# Stage 2 evidence — v0.1

Stage 2 turns the loop closed: a Planner writes sprint files from the spec and
the gotchas DB, L0 preflight validates them before execution, and `tgate init`
writes the opinion layer. Local checks run on **go1.27.4 darwin/arm64**.

## T2.1 — Planner role

- `internal/planning/planner.go` runs the Planner role through the same
  tool-enforced loop as every other role: read/glob/grep plus `write` rooted at
  `tgate-output/plan/`.
- Every produced `sprint_N.md` is parsed back through `ParseManifestText` and
  `Manifest.Validate`; `depends_on` must name an earlier sprint whose file
  exists.
- A malformed manifest gets exactly one regeneration with the validation
  error appended, then the command fails.
- `plan_rendered` is appended to that sprint's event log with the path, spec
  hash, manifest and gotcha IDs.
- `roles.Registry` now scopes writes by role: Planner/Builder A → plan dir,
  Builder B → artifacts, Executor → source with `tgate.toml` and the sprint
  record protected.

Tests: `TestGenerateWritesValidatedSprintAndPlanRendered`,
`TestGenerateRetriesInvalidManifestOnce`,
`TestGenerateRejectsFutureDependency`.

## T2.2 — `tgate plan`

`./scripts/plan-demo.sh` (scripted planner, no GPU) does:

1. `tgate plan --spec SPEC.md --sprints 1` → `sprint_1.md`.
2. `tgate run -s 1` with **no hand-written phase file**.
3. Derived `PASSED`; 88 events (Builder A adds the phase-plan stage); `plan_rendered`, `plan_preflight_result` and
   `sprint_end` present; executor wrote source; `go build .` passes.

A sprint file is used as one phase until Builder A (v0.2) splits it; a
hand-written `sprint_N_phase_P.md` always wins.

## T2.3 — Gotchas DB

`internal/gotchas` on `modernc.org/sqlite` (v1.34.5, pure Go):

- Schema is `(tech_stack, normalized, what, why, source, sprint, created_at)`
  with `UNIQUE(tech_stack, normalized)`.
- `Normalize` lowercases and folds whitespace, so `"Always close the response
  body."` and `" always CLOSE the response body. "` dedupe to one row.
- Retrieval v1 is keyword overlap between the sprint/spec text and
  what/why, with a light plural stem, a score threshold against incidental
  why-only hits, and a hard cap of **20** per sprint file.
- `Capture` uses a small non-streaming completion asking for exactly
  `WHAT:`/`WHY:` lines; a malformed summary is an error, never an invented
  lesson.
- The pipeline captures on gate failure and on every intervention (including
  exhaustion). The outcome is logged as `gotcha_captured` with the gotcha ID
  or the capture error; the intervention carries `gotcha_id`/`gotcha_error`.
- Capture is enabled by `[gotchas] enabled = true`; the zero value is off so
  tests and offline demos make no surprise model calls.

Tests: dedup, ranking/cap, capture parsing/error paths,
`TestGotchaCapturedOnIntervention` (SCOPE_CREEP → DB row + event + ID on the
intervention) and `TestGotchaCapturedOnGateFailure` (gate failure and
exhaustion capture the same lesson; dedup keeps one row).

## T2.4 — L0 preflight

- `create` and `modify` are classified in the manifest. Preflight reports a
  create path that already exists and a modify path that does not.
- Dependencies must report `sprint_end` in their event log.
- The current spec hash is compared with the hash recorded by the latest
  `plan_rendered`; a mismatch is a `PLAN_CONTRADICTION` intervention.
- A dirty preflight stops before any model call and logs
  `plan_preflight_result` with the problems.
- Scope enforcement uses the union of `paths`, `create` and `modify`.

Tests: `TestPreflightClassifiesCreateModifyAndSpec`,
`TestPreflightSpecHashMismatchIntervenes`.

## T2.5 — `tgate init`

- Detects the git root (no shell) and the stack from build files.
- Non-interactive `--yes` discovers model IDs from `/v1/models` and picks
  executor/reviewer/planner heuristics; interactive mode prompts with defaults.
- Writes `tgate.toml` with four role assignments (no orchestrator), review
  dial, gates, gotchas, endpoint and output dir; refuses to overwrite without
  `--force`; loads the written file back through `config.Load`.
- Allowlist entries use `program:arg1,arg2`; a wholesale program entry emits
  the "never allowlist a command wholesale" warning.
- Seeds the global gotchas DB at `~/.tgate/gotchas.db` unless configured.

Tests: `TestRunInitNonInteractive`, `TestRunInitRefusesOverwrite`,
`TestRunInitRequiresEndpoint`.

Real run on the rig: `tgate init --yes --endpoint http://<rig-ip>:11434/v1`
detected Go, discovered the model list, chose
`planner=gemma12-orchestrator builder=qwen38 executor=qwen36-coder
reviewer=qwen38`, wrote a config that loads cleanly, and seeded a fresh
gotchas DB.

## T2.6 — self-hosting

The first self-hosted sprint ran on a scratch copy of this repository and its
result was **applied to the working tree** on 2026-11-19. A `SPEC.md` asked
for a `tgate version` subcommand.

1. `tgate plan --spec SPEC.md --sprints 1` with `gemma12-orchestrator-think`
   produced `sprint_1.md` covering `cmd/version.go`, `cmd/root.go` and
   `cmd/version_test.go`.
2. `tgate run -s 1` with Builder A `qwen38`, executor `qwen36-coder-q5` and
   reviewer `qwen38` completed: 210 events, derived `PASSED`, gates green,
   generation 27,713 ms, review 10,700 ms, gates 532 ms, total 70,052 ms.
3. The copy builds, `tgate version` prints `tgate dev`, and `go test ./...`
   passes. The `cmd/version.go`, `cmd/version_test.go` and root wiring are now
   in the working tree.

No intervention fired, so the Go/CLI gotchas DB remained empty: there was no
scar to capture. That is the correct outcome, not a missing capture path.

## Real-model Stage 2 run (rig)

Endpoint `http://<rig-ip>:11434/v1`, planner/reviewer `qwen38`, executor
`qwen36-coder-q5`, no gotchas. A scratch Go module with a one-sprint spec was
used.

1. `tgate plan --spec SPEC.md --sprints 1` produced
   `tgate-output/plan/sprint_1.md` in three planner turns. The manifest listed
   `go.mod`, `hello.go`, `hello_test.go`, `main.go` as **create** paths.
2. `tgate run -s 1` stopped at `PLAN_CONTRADICTION`: L0 preflight saw that
   `go.mod` already existed. This is the intended human gate — the planner's
   assumption was wrong, and no source was touched.
3. The plan was corrected (`go.mod` moved from `create` to `modify`);
   `tgate resume -s 1` completed.
4. Final: 122 events, derived `PASSED`, `hello.go`/`hello_test.go`/`main.go`
   written by the executor, `go build .` and `go test .` green, reviewer
   `qwen38` returned schema-valid JSON with an attestation and zero findings.
5. Real wall split: generation 17,952 ms, review 8,719 ms, gates 122 ms,
   total 32,705 ms; `degenerate_empty=1`.

This is a real planning/execution loop, not the T1.17 corpus acceptance run.

## Not yet verified

- Gotcha capture against the real summarizer model has not been run; tests
  use a scripted completer. The capture path itself is exercised on the rig
  only if an intervention fires with `[gotchas] enabled = true`.
- T1.17/T1.18 corpus acceptance remains pending as recorded in
  [STAGE-1-EVIDENCE.md](STAGE-1-EVIDENCE.md).


## Second self-hosted sprint: `version --json` (2026-11-19)

Recorded in `docs/T1.20-SELFHOST.md`. Builder A's first manifest was rejected
by L0 (`create` on an existing test file); after correcting it, the sprint
passed in 137 s with 2 confirmed findings and 0 blocking. The change is in
`cmd/version.go` and `cmd/version_test.go`.
