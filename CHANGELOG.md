# Changelog

All notable changes to `tgate` are recorded here, newest first.
Versions follow the product spec's roadmap (v0.0 slice → v0.1 loop closes →
v0.2 product); the release number is independent of the spec version.

## Unreleased

- Config: a literal `llm.api_key` is now refused at load, at run time
  (`ValidateForRun`) and at key resolution; use `api_key_env` so keys never
  land in version control.
- Docs: README/MANUAL now state that `events.jsonl` records full tool I/O —
  treat `tgate-output/` as sensitive, keep it gitignored, never commit it.

## 0.0.1

First distributable build. Release notes: [`docs/RELEASE-v0.0.1.md`](docs/RELEASE-v0.0.1.md).
Everything below is in this release.

### Harness core
- Gated sprint pipeline: `spec → plan → phase → executor → gates → two-pass review → derived verdict → fix cycle`, driven by a Go state machine; every transition appended to the per-sprint `events.jsonl` (fsync, torn-tail refusal) and state derived by replay — `kill -9` mid-chunk resumes cleanly (`tgate resume`).
- Enforcement layer: relative-path sandbox (symlink-escape proof), write-root and protected-path checks, physically chunk-capped `write` *and* `edit`, shell-free `run_command` (`{program, args}` allowlist, `exec.Command`, locked cwd, sanitized env, timeout; config validation rejects shell interpreters and wholesale allowlists), scope check = tool records ∪ `git status`.
- Verdicts are derived in code (`DeriveVerdict` + `fail_on`) from schema-validated findings with a non-empty `areas_reviewed` attestation; two-pass review (detection at a user-tunable, logged temperature with live `turn_control.json` override → greedy adjudication); confirmation re-review per finding ID; `OUTPUT_MALFORMED` after one regeneration.
- Gates run before review; exit code is truth. Attempt budget spans whole fix cycles; repeated identical gate failures trigger `LOOP_DETECTED`; exhaustion triggers `GATE_FAIL_EXHAUSTED`.
- Interventions (8 types) with `decision.json` sidecar (`tgate decide`), human `tgate intervene`, and `tgate steer` for per-turn guidance.

### Planning & knowledge
- Architect-planned sprint files with fenced `tgate:plan` manifests (strict TOML, cleaned paths), L0 preflight, dirty graph with transitive propagation, `tgate replan` with binding-field changes routed to `PLAN_CONTRADICTION`.
- Global stack-scoped gotchas DB (`~/.tgate/gotchas.db`, modernc.org/sqlite, dedup on normalized text) with capture on gate failures/interventions.
- Global sprint history (`~/.tgate/history.db`) recorded on sprint end and terminal interventions; read with `tgate history [--json] [--project]`.

### Surfaces
- CLI: `init` (wizard), `spec`, `plan`, `replan`, `run`/`resume`/`pause`, `status` (Bubble Tea TUI + `--snapshot`/`--plain`/`--json`), `log`, `report`, `explain`, `history`, `doctor`, `eval-review`, `review-temp`, `steer`, `decide`, `intervene`, `profile`, `version`.
- TUI panels: phases, gates, defects (finding IDs), verifications (confirmation passes per ID), intervention, verdict history, event stream, dirty sprint graph; sidecar writers only.
- Offline demos against `demo/fakemodel` (incl. crash-resume and fix-cycle demos) and the reviewer eval fixtures under `evals/`.

### Verification
- `go build ./... && go vet ./... && go test ./...` green (15 packages, ~170 tests) on go1.27.4; `gofmt` clean; cross-compiles to darwin/linux/windows (amd64+arm64) via `scripts/release.sh`.
- Distribution: `scripts/install.sh` (curl | sh) downloads the release tarball, verifies its sha256 against `checksums.txt`, and installs the binary.
