# Reviewer evaluation fixtures

`tgate eval-review` runs the real two-pass reviewer (detection then
adjudication) over a fixture case and scores it. It is the measurement seam
for the Stage 4 gates; it does not execute a sprint.

```bash
go run . eval-review --cases evals/cases --endpoint http://127.0.0.1:8080/v1 \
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

Three fixtures drawn from a real private project (`logwriter-selfheal`,
`upload-permanent-4xx`, `storage-budget`) were removed in the v0.0.1 privacy
scrub. Build your own from real bugs as described in the README tutorial
(Lab 4), and keep them out of version control if the source is not public.

The `promptfoo/` adapter wraps the same runner for the reviewer promptfoo
suite. The owner accepted the native runner as the suite; the promptfoo
adapter remains optional and has not been executed (promptfoo install failed
on native dependencies here).

**Scope:** the synthetic fixtures are harness checks, not corpus evidence.
Corpus evidence comes from fixtures you build yourself; the shipped suite is
still too small to enable k-sample ensembles by default.
