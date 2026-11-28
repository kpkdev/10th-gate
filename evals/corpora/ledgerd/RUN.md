# ledgerd — sprint run record

New Go corpus for the sprint harness. Three sprints, one phase each, all passed.

## Project

Deterministic double-entry ledger library + CLI, no external dependencies.

## Plan

Generated with `tgate plan --sprints 3`:

- `sprint_1` — core model, validation, Post, Balance, Transactions, immutability
- `sprint_2` — idempotency/ErrConflict, Reverse, Statement windows
- `sprint_3` — WriteJSON/ReadJSON persistence and `cmd/ledgerd` CLI

## Results

| Sprint | Events | Fix cycles | Candidates | Confirmed | Verdict |
|---|---:|---:|---:|---:|---|
| 1 | 89 | 0 | 10 | 1 | PASSED |
| 2 | 269 | 1 | 4 | 4 then 0 | FAILED → PASSED |
| 3 | 259 | 1 | 6 | 6 then 0 | FAILED → PASSED |

Wall time: 131.9 s + 720.6 s + 416.1 s = 1,268.6 s.

## Harness defects found by the corpus

1. **Write tool could not create parent directories.** A greenfield project's
   first write (`ledger/ledger.go`) failed because `ledger/` did not exist.
   Fixed in `internal/tools/write.go` with `os.MkdirAll`; added coverage.
2. **JSON findings with line ranges were rejected before normalization.**
   Reviewer output `ledger/ledger.go:194-207` failed validation even though
   `Normalize` collapses ranges. `ParseReview` only normalized the line
   protocol. Fixed for JSON; added regression test.
3. **Steering was needed live.** The first executor attempt looped; a
   `steer.json` message was consumed by the loop and logged a `steer` event.
   The run was restarted with qwen38 for the executor, which completed.

## Residual notes

- The generated sprint 3 CLI originally created a fresh ledger per process;
  it was given an optional ledger-file argument and a post→balance persistence
  test after the sprint.
- `WriteJSON`/`ReadJSON` were named `WriteTo`/`ReadFrom` during the sprint;
  `go vet` flagged the non-standard signatures, so they were renamed.
