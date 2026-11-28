# Reviewer evaluation fixtures

`tgate eval-review` runs the real two-pass reviewer (detection then
adjudication) over a fixture case and scores it. It is the measurement seam
for the Stage 4 gates; it does not execute a sprint.

```bash
go run . eval-review --cases evals/cases --endpoint http://rig:8080/v1 \
  --reviewer qwen38 --out evals/results/review.json
```

Useful flags:

- `--samples N` — run N independent reviews per case (seed varies); reports
  variance and an aggregate.
- `--ensemble N` — inside one review, run N detection samples, union the
  candidates, then adjudicate once (`detection_samples`).
- `--max-tokens N` — cap a single model call; useful on large fixtures where a
  reviewer can otherwise generate for minutes.
- `--thinking=false` — disable reviewer thinking for latency tests.

Case layout:

```
evals/cases/<name>/
  plan.md          # fenced tgate:plan manifest + prose
  expected.json    # {"findings":[{"file":"src/x.go","claim_contains":"nil"}]}
  gate.txt         # optional gate text shown to the reviewer
  <source files>   # the fixture project root
```

An expected finding matches by exact `location` (`path:line`) or by `file`
prefix, plus optional case-insensitive `claim_contains`; unmatched confirmed
findings are false positives. `degenerate_empty` is a confirmed-empty result
when the fixture expects at least one defect.

Current cases:

- `nil-deref`, `map-race` — synthetic two-pass mechanics checks.
- `logwriter-selfheal` — real `<work-app>/LoggingModule` Phase 1 output,
  one known missed self-heal/test gap.
- `upload-permanent-4xx` — real Phase 3 before-state: 4xx retry
  classification and dead-lettering are absent.
- `storage-budget` — real Phase 4 before-state: the storage budget is absent.
  It was a 0-finding miss before plan-requirement traceability; after
  traceability it returns 5 confirmed findings.

The `promptfoo/` adapter wraps the same runner for the reviewer promptfoo
suite. The owner accepted the native runner as the suite; the promptfoo
adapter remains optional and has not been executed (promptfoo install failed
on native dependencies here).

**Scope:** the two synthetic fixtures are harness checks, not corpus
evidence. The two corpus fixtures are the current evidence; they are still
too few to enable k-sample ensembles by default.
