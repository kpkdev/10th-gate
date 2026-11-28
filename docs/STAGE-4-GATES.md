# Stage 4 — evidence-gated status (2026-11-19)

Stage 4 is deliberately different from Stages 0–3: **nothing ships without
the named evidence.** This document records what exists, what was measured,
and what remain blocked.

| Feature | Gate | Status |
|---|---|---|
| Reviewer promptfoo eval suite | Attaches after v0.0 (two-pass reviewer) | Native `tgate eval-review` runner and fixtures in place. On 2026-11-19 the owner accepted the native runner as the suite; the promptfoo adapter remains optional and unexecuted. Real synthetic run: 2/2 fixtures, recall/precision 1.00. |
| k-sample detection ensembles | Single-pass recall is the bottleneck | **Experimental opt-in implemented, not default.** Three corpus phases now. Phase 1: 3 independent single-pass reviews hit 1/3; prompt fix + merge reached 2/2 at precision 0.33. Phase 3 (upload 4xx): final 5 findings, recall 1/1, precision 0.20, all three requirements identified. Phase 4 (storage budget): initially **0 findings** despite four absent requirements, then **5 confirmed, recall 1/1, precision 0.20** after deterministic plan-requirement traceability was added to the detection prompt (named plan symbols checked against the declared paths; `NOT FOUND` shown as evidence, not as a code-generated finding). A 3-sample ensemble reached 2/2 at precision 0.15 on Phase 1: cost and noise, not recall. Default remains `detection_samples = 1`. The current-harness full acceptance run then caught 6 findings, forced a fix cycle, and passed only after all 6 were resolved. Reviewer transport now falls back from schema grammar to the line protocol on a llama.cpp `peg-native` error, and planning prompts require test files to be declared explicitly. **Decision:** keep `detection_samples = 1`; do not enable ensembles by default. Retrieval v2 and the planner adapter remain blocked (no DB volume / no failure-mode baseline). |
| Gotchas retrieval v2 (embed + cosine + rerank) | DB has real volume | **Blocked.** The DB has test rows only; no retrieval evidence. Not implemented. |
| Fine-tuned planner adapter | Baseline planner failure modes measured | **Blocked.** We have two real planning runs, not a measured failure-mode baseline. Not implemented. |
| Community gotchas registry | Product usage justifies it | **Blocked.** No usage. Not implemented. |

## What was actually measured

`tgate eval-review --cases evals/cases --reviewer qwen38` against
`http://<rig-ip>:11434/v1` produced:

- `nil-deref`: 1 detected, 1 confirmed, matched, **recall 1.00 / precision
  1.00**.
- `map-race`: 1 detected, 1 confirmed, matched, **recall 1.00 / precision
  1.00**.

This is a two-fixture harness check. It is **not** corpus evidence.

### First real corpus point (T1.17/T1.18)

The Phase 1 acceptance sprint on `<work-app>/LoggingModule` at
`<work-commit>` passed its gates, but the reviewer returned zero findings while the
executor had left the self-heal requirement only partially implemented and
the new test did not inject any exception. That is **0/1 recall** against the
known ground truth, with a **100% degenerate-empty** pass. See
`docs/T1.17-T1.18-ACCEPTANCE.md`. The result file is
written under `evals/results/` by default; the run above wrote to `/tmp`.

## Promptfoo

The owner accepted the native `tgate eval-review` runner as the suite on
2026-11-19. The promptfoo files remain an optional adapter.

Reviewer changes after the first corpus point: the detection prompt now
checks exit-criterion evidence and test adequacy, passing-gate output is
slimmed out of the prompt, and `detection_samples = 1..5` unions detection
samples before one adjudication. The ensemble is opt-in; independent samples
on the corpus fixture hit 1/3, which is why the default remains 1. A single
post-change prompt sample recovered both expected findings (recall 2/2) at
precision 0.20; the adjudication merge rule then reached 2/2 at precision
0.33. The 3-sample ensemble reached 2/2 at precision 0.15, so it did not
improve recall and stays opt-in.

- `evals/promptfoo/promptfooconfig.yaml` wraps `tgate eval-review --case ... --json`
  via an exec provider.
- `evals/promptfoo/provider.sh` reads the case name from stdin and emits the
  JSON report.
- Run it with `npx promptfoo eval -c evals/promptfoo/promptfooconfig.yaml`.
  An install attempt here failed while building promptfoo.s native
  `better-sqlite3` dependency under Node 26; the adapter itself is untested.
  Do not claim a promptfoo pass until it runs.

## What would unblock the rest

T1.17/T1.18 ran one real phase. Broader corpus coverage is still needed to
derive:
- whether single-pass detection recall is the bottleneck (k-sample gate),
- the false-positive and degenerate-empty rates that set retrieval and model
  defaults,
- the baseline planner failure modes (adapter gate),
- enough gotcha volume for retrieval v2 (DB-volume gate).

Until those numbers exist, implementing the four blocked features would be
scope theater. The measurement runner is ready to produce them.
