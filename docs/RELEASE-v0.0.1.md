# tgate v0.0.1 — "You shall not pass (unless it compiles)"

First distributable release of **tgate**, a gated sprint harness for
AI-assisted software engineering on a local inference rig. You give it a
spec; it plans sprints, writes code in bounded chunks, compiles and tests it,
has a second model try to break it, and **derives the verdict in Go from
schema-validated findings** — no model ever says PASSED. Every transition is
an appended event in `events.jsonl`, so a `kill -9` mid-sprint resumes with
zero corruption.

Pure Go, single static binary, no CGO, no runtime dependencies, no cloud
requirement. Speaks the OpenAI-compatible protocol to llama.cpp / llama-swap
(or any endpoint with streaming + tool calls).

## Install

```bash
curl -fsSL https://raw.githubusercontent.com/kpkdev/10th-gate/main/scripts/install.sh | sh
```

The script downloads the release tarball for your platform, verifies its
sha256 against the release `checksums.txt`, and installs to `/usr/local/bin`
or `~/.local/bin`. Manual download and checksum verification:

```bash
OS=$(uname -s | tr '[:upper:]' '[:lower:]'); ARCH=$(uname -m)   # amd64 or arm64
curl -LO "https://github.com/kpkdev/10th-gate/releases/download/v0.0.1/tgate_0.0.1_${OS}_${ARCH}.tar.gz"
curl -LO "https://github.com/kpkdev/10th-gate/releases/download/v0.0.1/checksums.txt"
sha256sum -c checksums.txt --ignore-missing
tar -xzf "tgate_0.0.1_${OS}_${ARCH}.tar.gz" && ./tgate_*/tgate version
```

Or build from source (Go 1.22+): `git clone … && go build -o tgate .` —
`scripts/release.sh` reproduces the release archives.

Platforms: **darwin, linux, windows × amd64, arm64**.

## Quickstart

```bash
tgate version                 # tgate 0.0.1 (<commit>, go1.x)
cd your-project && tgate init # wizard: endpoint, four seats, gates, allowlist
tgate spec                    # plan mode: talk the spec out, /spec writes SPEC.md
tgate plan --sprints 1        # architect writes sprint files (manifest + prose)
tgate run -s 1                # execute through gates + two-pass review
tgate status                  # read-only TUI over the event log
```

No model at all? Prove the mechanics offline with a scripted SSE double:
`./scripts/demo.sh`, `./scripts/demo.sh --crash` (kill -9 + resume),
`./scripts/fix-demo.sh`, `./scripts/plan-demo.sh`.

## What you get

**The harness owns sequencing; models own content.**

- Pipeline: `spec → plan → sprint → phase → executor → gates → review → derived verdict → fix cycle`, driven by a Go state machine. Gates (exit codes) run *before* review; the reviewer receives gate results.
- Verdicts are derived in code (`DeriveVerdict` + `fail_on`) from schema-validated findings with a mandatory coverage attestation (`areas_reviewed`); two-pass review (detection at your tunable, logged temperature → greedy adjudication); confirmation re-review per finding ID after each fix.
- Physically enforced, not prompt-asked: no shell anywhere (`run_command` = `{program, args}` allowlist via `exec.Command`, locked cwd, sanitized env, timeout; config rejects shell interpreters and wholesale allowlists), relative-path sandbox with symlink-escape rejection, chunk-capped `write` *and* `edit`, protected paths (`tgate.toml`, project file, `.git`, sprint output), single writer (executor) / single judge (reviewer), scope check = tool writes ∪ `git status` diff → `SCOPE_CREEP`.
- Append-only event log with fsync and torn-tail refusal; state derived by replay. Cooperative `pause`/`resume`, human `steer`, `decide` (retry/abort/accept), `intervene`, live `review-temp` override — all through audited disk sidecars; the TUI only writes those sidecars.
- Planning: fenced `tgate:plan` manifests (strict parsing), L0 preflight, dirty graph with transitive propagation, `tgate replan` where binding-field changes require a human (`PLAN_CONTRADICTION`).
- Institutional memory: stack-scoped gotchas DB (`~/.tgate/gotchas.db`) captured from gate failures and interventions; global sprint history (`~/.tgate/history.db`) recorded on every run — query it with `tgate history [--json]`.
- Seat experiments are the point: five roles with per-role endpoints/keys, named `profiles`, `tgate doctor` capability probes, `tgate eval-review` fixture scoring (recall/precision/degenerate-empty), and `tgate report` per-sprint cost/latency. Swap a model in a seat and only the model changes.
- 21 CLI commands plus a Bubble Tea TUI (phases, gates, defects with finding IDs, verifications, interventions, verdict history, event stream, dirty graph).

## Verify this release

```bash
sha256sum -c checksums.txt --ignore-missing   # release archives
go build ./... && go vet ./... && go test ./...   # 15 packages, ~170 tests
go test ./... -run . >/dev/null && echo tests-green
./scripts/demo.sh && ./scripts/demo.sh --crash    # offline end-to-end + resume
```

## Known limits (honest ones)

- The reviewer eval corpus is small (two synthetic fixtures; fixtures drawn from a real private project were removed in the v0.0.1 privacy scrub): enough to find problems, not to certify a model.
- No multi-sprint real-model run has been executed end to end yet.
- The scope check's filesystem half uses `git status`; in non-git projects only tool writes are seen, and git-ignored paths (e.g. `build/`) are invisible.
- `--fresh` is not implemented — the log is append-only by design.
- The promptfoo adapter in `evals/promptfoo/` is unexecuted; the native `tgate eval-review` runner is the supported path.

## License

MIT (see `LICENSE` in the archives). Local-first: your source stays on your machine unless you point a role at a hosted endpoint.

## What's next

v0.1 closes the loop further (self-hosted sprints, more corpus evidence); v1.x features (embeddings retrieval, planner adapter, k-sample ensembles) stay evidence-gated — see `docs/IMPLEMENTATION-PLAN.md` Stage 4 and `docs/STAGE-4-GATES.md`. Full detail: `CHANGELOG.md`, `README.md`, `MANUAL.md`.
