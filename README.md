# The 10th Gate — `tgate`

> You shall not pass (unless it compiles).

`tgate` is a **gated sprint harness** for AI-assisted software engineering. You
give it a spec; it plans sprints, writes code in bounded chunks, compiles and
tests it, has a second model try to break it, and derives the verdict in Go from
the findings — not from the model's opinion.

The harness owns sequencing. The models own content. And because every seat in
the pipeline is a separate, permissioned, measurable job, the harness doubles as
a **workbench for learning which model belongs in which role**.

That second part is not a side effect. It is the point of this repository.

---

## Contents

- [What this is](#what-this-is)
- [Why seat assignment is the real question](#why-seat-assignment-is-the-real-question)
- [What you can measure](#what-you-can-measure)
- [Install](#install)
- [Tutorial: find the best model for each seat](#tutorial-find-the-best-model-for-each-seat)
- [Reading the numbers without fooling yourself](#reading-the-numbers-without-fooling-yourself)
- [Commands](#commands)
- [Manifest contract](#manifest-contract)
- [What is physically enforced](#what-is-physically-enforced)
- [Layout](#layout)
- [Project status](#project-status)
- [Tests](#tests)
- [Known limits](#known-limits)
- [Docs](#docs)

---

## What this is

A small, opinionated state machine:

```text
spec -> sprint plan -> phase plan -> execution -> gates -> review -> verdict
```

Nothing advances because a model says it is done. A gate passes, or the sprint
stops with an intervention and a complete event log.

**What it is for**

- People who want to route different models to different jobs — a frontier
  architect, a cheap executor, a paranoid reviewer — and find out which
  combination actually works.
- Local/private inference where source code should not leave the machine
  (llama.cpp + llama-swap, any OpenAI-compatible endpoint).
- Changes that need an auditable trail: every transition is an appended event.
- Anyone who has been burned by an "agent" that claims success without running
  the tests.

**What it is not for**

- A 30-second one-line edit.
- An autonomous agent that runs unattended for hours.
- A chat interface or an IDE.
- A replacement for human code review.
- A promise that model output is correct. It is a promise that incorrect output
  is *caught or stopped*, not that it never happens.

## What it aims to do

The long-term goal is a harness where **model choice is an empirical
engineering decision rather than a vibe**. Concretely:

1. **Fixed seats, fixed permissions.** Each role has a tool registry that cannot
   be widened at runtime. When you swap a model into a seat, you are measuring
   the model, not a different prompt with a different toolkit.
2. **Code-owned verdicts.** The reviewer emits schema-validated findings with
   locations and severities; `DeriveVerdict` and `fail_on` produce the verdict.
   A model cannot "decide to pass".
3. **Gates are truth.** Compile/test exit codes run *before* review, and the
   reviewer is shown the gate output. A model's prose never outranks an exit
   code.
4. **Every claim is replayable.** `events.jsonl` is append-only. Any run can be
   replayed to the same derived state, so a surprising result is a bug report or
   a finding — not a lost afternoon.
5. **Evaluation is a first-class command.** `tgate eval-review` scores a
   reviewer against a fixture corpus with recall and precision. You can point
   it at any model and compare.
6. **Reproducibility knobs.** Seeds, temperature ladders, `--samples` for
   variance, and per-role profiles make A/B comparison mechanical instead of
   anecdotal.

## Why seat assignment is the real question

"Which model is best?" is not a well-posed question. "Which model is best at
*reviewing* Go for a 300-line diff at detection temperature 0.8, inside a bounded
turn budget, without inventing findings?" is well-posed — and it is the one that
decides whether your pipeline works.

`tgate` splits the work into four seats. They fail differently, they cost
differently, and they want different models:

| Seat | Job | Writes | Judged on | Classic failure |
|---|---|---|---|---|
| **Architect** | Spec → sprint plans | `tgate-output/plan/*.md` only | Plans that survive L0 preflight: correct `create`/`modify` paths, satisfied dependencies, matching spec hash | Plans a file that already exists; invents scope |
| **Builder** | Sprint → phase plan; findings → fix plan | plan artifacts only | Phases small enough to execute and specific enough to review | One giant phase; loses a finding from the fix plan |
| **Executor** | Writes source and tests | source, chunked and line-capped | Gate exit codes, turns used, `SCOPE_CREEP` count | Wanders outside the manifest; loops; writes 2,000 lines at once |
| **Reviewer** | Finds defects, schema-validated | findings only | Recall, precision, false-positive rate against a labeled corpus | Confirms everything; or finds nothing and passes |

The same model can be excellent in one seat and useless in another. A model that
writes good code often rationalizes its own bugs when asked to review them; a
model that is a cautious reviewer may be too slow and too conservative to plan.
The only way to know is to put it in the seat and measure the seat's outputs.

## What you can measure

Each row is a real signal in the event log or the eval runner — not a vibe.

| Signal | Where it comes from | What it tells you |
|---|---|---|
| Capabilities | `tgate doctor` → `capabilities.json` | Does the endpoint do chat, tool calls, `json_schema` / `json_object` / `guided_json` / line fallback? A reviewer that cannot emit schema output is a reviewer that will fight you. |
| Gate pass rate | `tgate report -s N` | Did the executor's code compile and pass tests on the first try? |
| Fix cycles | `tgate report` | How many review→fix loops before a pass. A proxy for precision: noisy reviewers cost cycles. |
| Reviewer recall / precision | `tgate eval-review` | Against labeled fixtures: did it find the known defects, and how much did it invent? |
| `degenerate_empty` | `tgate eval-review` / sprint metrics | The reviewer returned a *confirmed empty* result when defects were expected. The most dangerous outcome in the whole system. |
| Turns per role | `events.jsonl`, `tgate log` | Reasoning loops, tool thrash, or a model that writes correctly on the first try. |
| Tokens & wall time per role | `tgate report` | Which seat dominates cost. Usually the executor; sometimes the reviewer's thinking budget. |
| Intervention type | `tgate explain`, `tgate log` | `GATE_FAIL_EXHAUSTED`, `LOOP_DETECTED`, `WRONG_DIRECTION`, `PLAN_CONTRADICTION`, `SCOPE_CREEP`, `OUTPUT_MALFORMED`, `ENVIRONMENT_FAILURE`, `HUMAN_OVERRIDE`. The *kind* of stop localizes the weak seat. |
| Reproducibility | `events.jsonl` + seed + temperature | Can you re-run the comparison and get the same answer? Note: if an endpoint rejects `seed`, the retry that drops it is logged as `dropped_options` on `llm_end`. |
| Cross-run history | `tgate history [--json]` | Every sprint run lands in `~/.tgate/history.db` (outcome, fix cycles, wall split, seat assignments) when `[history] enabled` — export rows from there instead of hand-copying. |

Because seats are enforced by tool registries rather than asked nicely in a
prompt, a model swap changes *only* the model. That is what makes the comparison
mean something.

## Install

Requires Go 1.22+ (`go.mod` says 1.22; tested on go1.27.4 darwin/arm64) and an
OpenAI-compatible endpoint that supports streaming and tool calls. Pure Go
(no CGO), so it cross-compiles cleanly.

Prebuilt binaries for the current release (`v0.0.1`: darwin/linux/windows,
amd64/arm64) are attached to the GitHub release. One-line install (downloads
the tarball, verifies its sha256 against `checksums.txt`, installs to
`/usr/local/bin` or `~/.local/bin`):

```bash
curl -fsSL https://raw.githubusercontent.com/kpkdev/10th-gate/main/scripts/install.sh | sh
```

Or manually, verifying against `checksums.txt`:

```bash
OS=$(uname -s | tr '[:upper:]' '[:lower:]'); ARCH=$(uname -m)
# darwin/linux/windows, amd64/arm64
curl -LO "https://github.com/kpkdev/10th-gate/releases/download/v0.0.1/tgate_0.0.1_${OS}_${ARCH}.tar.gz"
curl -LO "https://github.com/kpkdev/10th-gate/releases/download/v0.0.1/checksums.txt"
sha256sum -c checksums.txt --ignore-missing
tar -xzf "tgate_0.0.1_${OS}_${ARCH}.tar.gz"
./tgate_*/tgate version   # tgate 0.0.1 (<commit>, go1.x)
```

Or build from source:

```bash
git clone https://github.com/kpkdev/10th-gate.git
cd 10th-gate
go build -o /tmp/tgate .
/tmp/tgate version
```

To build the release matrix yourself: `./scripts/release.sh` (writes `dist/`
plus checksums; `dist/` is gitignored).

Verify the checkout before trusting it:

```bash
go build ./... && go vet ./... && go test ./...
```

Nothing needs a GPU. The offline demos run against a scripted SSE double:

```bash
./scripts/demo.sh          # one phase: executor chunks -> gates -> review
./scripts/demo.sh --crash  # kill -9 mid-chunk, resume to completion
./scripts/fix-demo.sh      # finding -> fix plan -> confirmation review
./scripts/plan-demo.sh     # plan -> run with zero manual steps
```

`demo/fakemodel` proves harness mechanics. It says nothing about model quality,
and neither does any demo above.

---

## Tutorial: find the best model for each seat

This is a workshop, not a quickstart. Budget an afternoon. Each lab ends with a
number you can write down, and the point is the numbers, not the code.

You will need:

- one or more OpenAI-compatible endpoints with a few candidate models;
- a scratch Go project to execute against;
- a text file for your lab notebook (the template is in
  [Lab 8](#lab-8--keep-a-lab-notebook)).

The worked example uses fictional model names (`qwen38`,
`qwen36-coder-q5`, `deepseek-v4.1-flash`) and a placeholder endpoint. Substitute
your own.

### Lab 0 — prove the harness works, with no model at all

```bash
cd 10th-gate
go build -o /tmp/tgate .
./scripts/demo.sh
./scripts/fix-demo.sh
```

Watch what happens: the executor writes in chunks, the gate runs and fails, the
reviewer emits findings, the fix plan comes back, the confirmation pass clears
it. Every step is in `events.jsonl`.

Then break it on purpose and confirm the harness does not lie about it:

```bash
./scripts/demo.sh --crash
```

The process is killed mid-chunk. Resume replays the log and finishes. If you
cannot explain *why* the resume was safe from the log alone, read
[`docs/DESIGN-DECISIONS.md`](docs/DESIGN-DECISIONS.md) before continuing — the
rest of the tutorial assumes you trust the log.

**Deliverable:** a working binary and one paragraph in your notebook describing
the event sequence of a single phase.

### Lab 1 — set up a disposable project and audit capabilities

```bash
mkdir -p ~/gate-lab/calc && cd ~/gate-lab/calc
go mod init example.com/calc

cat > SPEC.md <<'SPEC'
# Calculator

Create a Go package `calc` in `calc/`.

## API

func Add(a, b int) int
func Sub(a, b int) int

## Rules

- integer arithmetic only
- no external dependencies
- table-driven tests in calc/calc_test.go

## Acceptance

- `go build ./...` passes
- `go test ./...` passes
- tests cover Add, Sub, zero, and negative values
SPEC

/tmp/tgate init --yes --endpoint http://your-endpoint:8080/v1
/tmp/tgate doctor
```

`init` writes two files:

- `10th-gate-project.md` — project-scoped: tech stack, spec path, gates.
- `~/.config/10th-gate/tgate.toml` — machine-scoped: models, endpoints, keys,
  profiles, review limits.

Now read the `doctor` output as a **capability matrix**, not a health check:

```text
architect  qwen38             http://your-endpoint:8080/v1
  models=true chat=true tools=true schema=json_schema,json_object
builder_a  qwen38             http://your-endpoint:8080/v1
  models=true chat=true tools=true schema=json_schema,json_object
executor   qwen36-coder-q5    http://your-endpoint:8080/v1
  models=true chat=true tools=true schema=json_schema
reviewer   qwen36-coder-q5    http://your-endpoint:8080/v1
  models=true chat=true tools=false schema=json_object
```

Rules of thumb:

- `chat=false` anywhere is fatal; the pipeline refuses to start on a cached
  broken chat probe.
- `tools=false` is survivable for the reviewer (findings are a schema payload,
  not tool calls) and fatal in practice for the executor and architect.
- Schema support degrades through `json_schema` → `json_object` → line
  protocol. A reviewer stuck on line protocol will emit more
  `OUTPUT_MALFORMED` retries. That is a *model capability* result worth
  recording, not an annoyance to route around.

```bash
cp ~/.config/10th-gate/capabilities.json ~/gate-lab/capabilities-$(date +%F).json
```

**Deliverable:** one capability row per candidate model. Better: run
`tgate doctor` once per candidate by temporarily assigning it to a role, and
keep the JSON.

Leave `~/gate-lab/calc` exactly as it is — spec, `go.mod`, project metadata, and
no source. It is the pristine template every experiment copies from.

### Lab 2 — the baseline sprint (executor seat)

`~/gate-lab/calc` is your **pristine template**: a spec, a `go.mod`, and the
project metadata — no source yet. Never run a sprint in it. Copy it instead, so
every attempt starts from the same tree:

```bash
cd ~/gate-lab
cp -R calc calc-run1
cd calc-run1
/tmp/tgate plan --spec SPEC.md --sprints 1
/tmp/tgate run -s 1
/tmp/tgate report -s 1
```

Read `tgate-output/plan/sprint_1.md` before running. You are checking the
**architect**'s output here, not the executor's:

- does `create` list only files that do not exist?
- does `modify` list only files that do?
- are `exit_criteria` checkable statements, or wishes?
- is the path set narrow enough that you could review it?

Then run it and record from `report`:

- **per-role `calls=` / `tokens=` / `time=`** — the executor's line is your cost
  baseline.
- **gate `runs=` / `passed=` / `failed=`** — more than one run means the fix
  loop engaged. `fix_cycles=` appears on the summary line.

Turn counts per role are in the event log:

```bash
/tmp/tgate log -s 1 --limit 0
```

If the run stops, that is data, not a failure of the tutorial:

```bash
/tmp/tgate explain -s 1
/tmp/tgate decide -s 1 --decision retry --note "what I changed"
/tmp/tgate resume -s 1
```

**Deliverable:** a baseline row — model, calls, tokens, wall time, gate
runs/passed/failed, fix cycles, result.

### Lab 3 — hold the spec constant and swap the executor

Change the executor model only. Keep the spec, the architect, the reviewer, and
the gates identical.

```bash
/tmp/tgate profile create exec-a --executor qwen36-coder-q5 --architect qwen38 \
  --builder qwen38 --reviewer qwen38
/tmp/tgate profile create exec-b --executor some-other-coder --architect qwen38 \
  --builder qwen38 --reviewer qwen38

cp -R ~/gate-lab/calc ~/gate-lab/calc-a
cp -R ~/gate-lab/calc ~/gate-lab/calc-b

cd ~/gate-lab/calc-a && /tmp/tgate plan --spec SPEC.md --sprints 1 \
  && /tmp/tgate run -s 1 --profile exec-a
cd ~/gate-lab/calc-b && /tmp/tgate plan --spec SPEC.md --sprints 1 \
  && /tmp/tgate run -s 1 --profile exec-b
```

Why fresh directories: source is state. Re-running against an already-solved
tree measures nothing, and `create` paths that exist will trip L0 preflight.
Every new attempt needs a clean copy of the pristine template — keep `calc`
untouched and copy from it, rather than deleting results you may want to
inspect.

Two cautions that matter more than the numbers:

- **Same task, same difficulty.** A model that passes a calculator does not
  thereby pass a concurrency-relevant refactor. Scale the spec up as you
  narrow the field.
- **`--fast` changes the experiment.** It skips Builder A and tightens turn
  budgets. Use it only if you are testing the fast path itself.

**Deliverable:** at least two executors on identical specs, recorded side by
side.

### Lab 4 — build a reviewer bench worth trusting

The reviewer is the seat most worth measuring, and the only one with a
first-class scoring tool. `tgate eval-review` runs the real two-pass reviewer
(detection, then adjudication) over labeled fixtures and reports recall and
precision.

A case is a directory:

```text
evals/cases/<name>/
  plan.md          # fenced tgate:plan manifest + prose
  expected.json    # the defects a correct reviewer must confirm
  gate.txt         # optional gate output shown to the reviewer
  <source files>   # the fixture project root, as the reviewer sees it
```

Build one from a bug you actually shipped. A complete case, as one copy-paste:

````bash
mkdir -p ~/gate-lab/bench/cases/nil-map
cd ~/gate-lab/bench/cases/nil-map

cat > plan.md <<'PLAN'
```tgate:plan
paths = ["store.go"]
create = []
modify = ["store.go"]
depends_on = []
exit_criteria = ["go build ./... passes"]
```

Add a `Lookup(key)` method to the store. The store may be empty.
PLAN

cat > store.go <<'GO'
package store

type Store struct{ m map[string]int }

func (s *Store) Lookup(key string) int {
	return s.m[key]
}
GO

cat > expected.json <<'JSON'
{"findings": [{"file": "store.go", "claim_contains": "nil"}]}
JSON
````

The source is the bug the reviewer is supposed to catch: `s` can be nil, and the
map may be nil for an empty store. `expected.json` is the answer key.

Matching is by exact `location` (`path:line`) or by `file` prefix, plus optional
case-insensitive `claim_contains`. Anything the reviewer confirms that the key
does not list is a **false positive** — that is intentional, and it is where
most of the learning happens.

Run your bench:

```bash
cd 10th-gate
go build -o /tmp/tgate .

/tmp/tgate eval-review --cases ~/gate-lab/bench/cases \
  --reviewer qwen38 --samples 3 --out evals/results/qwen38.json
```

`--samples 3` runs three independent reviews per case with a varying seed, so you
see variance instead of a single lucky draw. `--temp` sets detection
temperature; the sprint default escalates (0.8 → 0.6 → 0.4) as attempts fail,
which is itself worth testing rather than assuming.

**Deliverable:** recall, precision, and false-positive count for each candidate
reviewer on your own corpus. The repo's current bench is small (two synthetic
cases); three fixtures drawn from a real private project were removed in the
v0.0.1 privacy scrub. Treat the bench as a template to extend, not a leaderboard.

### Lab 5 — test the reviewer's scariest failure mode

A reviewer that finds nothing and *confirms* it has produced a pass. The scorer
calls this `degenerate_empty`, and it should be treated as worse than a false
positive: a false positive costs you a fix cycle, a false empty can ship a bug
with a green log.

Create a control case: a fixture with correct code and an empty answer key.

````bash
mkdir -p ~/gate-lab/bench/cases/clean-control
cat > ~/gate-lab/bench/cases/clean-control/plan.md <<'PLAN'
```tgate:plan
paths = ["store.go"]
create = []
modify = ["store.go"]
depends_on = []
exit_criteria = ["go build ./... passes"]
```

Add a `Lookup(store, key)` helper. The map may be nil for an empty store.
PLAN
cat > ~/gate-lab/bench/cases/clean-control/store.go <<'GO'
package store

type Store struct{ m map[string]int }

func (s *Store) Lookup(key string) (int, bool) {
	if s == nil {
		return 0, false
	}
	v, ok := s.m[key]
	return v, ok
}
GO
echo '{"findings": []}' > ~/gate-lab/bench/cases/clean-control/expected.json
````

Now run every reviewer candidate across the *mixed* bench:

```bash
/tmp/tgate eval-review --cases ~/gate-lab/bench/cases \
  --reviewer qwen36-coder-q5 --samples 3
```

Interpretation:

- High recall on buggy cases + zero findings on the control = usable.
- High recall + findings on the control = noisy; it will burn fix cycles.
- Low recall with many *empty* results = the dangerous one. Stop trusting it as
  a reviewer and demote it to a seat that cannot pass the sprint alone.

Temperature is a real dial here. Re-run the noisy candidate at `--temp 0.4` and
at `--temp 0.8`; if precision collapses at the higher temperature you have
learned something no leaderboard will tell you.

**Deliverable:** a two-line verdict per candidate: "useful", "noisy", or
"unsafe to trust".

### Lab 6 — cost and latency per seat

`tgate report -s N --json` gives per-role calls, tokens, and time. That turns
"which model should I use" into a trade you can price.

```bash
/tmp/tgate report -s 1 --json | tee ~/gate-lab/report-exec-a.json
```

Questions worth asking:

- Which seat dominates wall time — the executor or the reviewer's thinking
  budget?
- Does a cheaper reviewer buy back its cost in extra fix cycles? (Compare fix
  cycle counts, not just token totals.)
- Does thinking help the architect but hurt the executor? Toggle thinking per
  role in the `[roles]` block of the global config (see
  `tgate.example.toml`) and compare plans, not prose.

Per-role endpoints let you mix, so the expensive model can be the only one
paying for frontier inference:

```toml
# ~/.config/10th-gate/tgate.toml
[models]
architect = "deepseek-v4.1-flash"
builder   = "qwen38"
executor  = "qwen36-coder-q5"
reviewer  = "qwen38"

[model_endpoints]
architect = "https://api.deepseek.com/v1"

[model_api_key_env]
architect = "DEEPSEEK_API_KEY"
```

A hand-written phase file is always accepted at
`tgate-output/plan/sprint_<N>_phase_<P>.md`, so you can also bypass the architect
to isolate an executor question:

````markdown
```tgate:plan
paths = ["calc/", "calc/calc_test.go"]
create = ["calc/calc.go", "calc/calc_test.go"]
modify = []
depends_on = []
exit_criteria = ["go build ./... passes", "go test ./... passes"]
```

Implement `Add` and `Sub` with table-driven tests covering zero and negatives.
````

**Deliverable:** a cost-per-passed-sprint figure, not a cost-per-token figure.

### Lab 7 — negative experiments, deliberately

The harness is built so that failure is legible. Run these on purpose once.

- **Reviewer that confirms everything.** Point the reviewer seat at a model
  known to be eager. Watch fix cycles climb. Confirm that `fail_on`
  (`["blocker", "major"]`) is the thing stopping minors from blocking — not the
  model's good manners.
- **Executor with a narrow path set.** Edit `paths` to exclude a file the task
  needs. The post-execution scope check should raise `SCOPE_CREEP` rather than
  silently allow it. That is an enforcement result, and it is the reason the
  seat comparison is trustworthy.
- **A stale plan.** Change the spec after `plan_rendered` and re-run. L0
  preflight should refuse on the spec hash instead of executing against a plan
  the architect never saw.
- **Kill it mid-write.** `kill -9` during a chunk, then `resume`. The log should
  be intact and the torn-write behavior explicit, never silently repaired.

**Deliverable:** one paragraph per experiment saying what *should* happen and
what did. Disagreements are harness bugs — report them, don't paper over them.

### Lab 8 — keep a lab notebook

Nothing here is credible without a record. Every sprint run is
automatically appended to the global history DB — `tgate history --json` is
your machine-readable run log (outcome, fix cycles, gate failures, wall-time
split, verdicts, seat assignments, per-phase metrics); export rows from there
into your notebook instead of hand-copying. On top of that, one row per
experiment, in a file you keep. The two rows below are **illustrative
placeholders** — fill them with your own numbers, not these:

```markdown
| date | seat | model | temp | seed | spec/commit | result | gates | fix cycles | turns | tokens | wall | notes |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| 2026-11-28 | exec | qwen36-coder-q5 | - | 0 | calc@v1 | PASSED | 1/2 | 0 | 9 | 18k | 4m10s | first try clean |
| 2026-11-28 | rev | qwen38 | 0.8 | 3x | bench@v2 | 4/5 recall | - | - | - | 9k | 1m02s | FP on control |
```

The `spec/commit` column matters: a model comparison against a moving spec is
noise. Keep the spec, the fixture corpus, and the profile in version control
next to the results. `evals/results/` is gitignored by default — decide
deliberately where your evidence lives.

**Deliverable:** a notebook with enough rows to defend a seat assignment.

### The result you are actually looking for

Not "model X is best". Something like:

> Architect: heavy model, thinking on — it only runs a few times and a bad plan
> costs the whole sprint. Executor: mid-size coder, thinking off, chunked writes
> at 300 lines — it passes gates on the first attempt and never needs the fix
> loop. Reviewer: different family from the executor, temperature 0.6, three
> samples — low false positives on the control, and it catches the nil-deref and
> race cases. Builder: same model as the architect; its job is mechanical
> transcription and it is not worth paying for twice.

That paragraph is a seat assignment backed by numbers. It will not transfer
cleanly to another project, another stack, or another model generation. Re-run
the labs when any of those change.

---

## Reading the numbers without fooling yourself

Six traps, in the order people fall into them:

1. **A green run is not a good executor.** Gates are only as strong as your
   gate commands. `go build` does not test behavior; if `compile` and `test`
   are the same command, you have measurement theater. Give it a real test
   suite.
2. **A finding is not a defect.** Precision is a property of the reviewer *and
   the fixture*. Cases you write from your own past bugs are worth ten
   synthetic ones.
3. **`degenerate_empty` is worse than a false positive.** A false positive
   costs a fix cycle. A confirmed empty result can pass a sprint with the bug
   still in it. Track it explicitly; the runner does.
4. **One sample is an anecdote.** Use `--samples 3` before believing a recall
   number, especially at detection temperature 0.8.
5. **Synthetic fixtures measure the harness, not the model.** `nil-deref` and
   `map-race` prove the two-pass mechanics work. Real corpora — code drawn from
   your own history — are the only evidence about model quality.
6. **The spec is the independent variable.** If it drifts between runs you are
   measuring the spec. Pin it to a commit and put the hash in the notebook.

And the honest limit: `tgate` measures **seat fit for a gated workflow**. It is
not a general model benchmark, it does not rank models on open-ended coding, and
its numbers say nothing about performance outside the four seats it defines.

## Commands

| Command | Behaviour |
|---|---|
| `tgate init [--yes --endpoint URL]` | Detect project, write `10th-gate-project.md`, assign four seats, write global config, seed the gotchas DB |
| `tgate doctor [--role R] [--profile P] [--json]` | Probe endpoints/models; cache the capability matrix for preflight |
| `tgate spec [--model M] [--out SPEC.md]` | Plan mode: talk the spec out; `/spec` writes it |
| `tgate plan --spec SPEC.md --sprints N [--force]` | Architect writes validated sprint files with gotchas baked in |
| `tgate profile list/show/use/create` | Named seat assignments; `use` pins one to the project |
| `tgate run -s N [--phase P] [--review-temp X] [--fast] [--json] [--profile P]` | Run the sprint/phase through the gated pipeline |
| `tgate resume -s N` / `tgate pause -s N` | Clear a pause and continue / pause at the next checkpoint |
| `tgate report -s N [--json]` | Per-role time/tokens, gates, fix cycles, interventions |
| `tgate history [--limit N] [--json] [--project]` | Global sprint history from `~/.tgate/history.db`: outcomes, fix cycles, wall split, seat assignments |
| `tgate explain -s N` | Latest gate/verdict/intervention and the next action |
| `tgate log -s N [--limit K]` | Human view of the event log and derived state |
| `tgate status [--plain] [--json] [--snapshot]` | Read-only Bubble Tea view of a running sprint |
| `tgate eval-review --cases DIR [--case NAME] [--reviewer M] [--samples N] [--ensemble N] [--temp X] [--out PATH]` | Score a reviewer against fixtures: recall, precision, degenerate-empty, variance |
| `tgate review-temp X -s N` | Override detection temperature for the next review pass |
| `tgate steer -s N "message"` | Human guidance injected into the active role's next turn (steer.json) |
| `tgate decide -s N --decision retry\|abort\|accept` | Answer an intervention |
| `tgate intervene -s N --type WRONG_DIRECTION --note ...` | Record a human-spotted direction problem |
| `tgate replan -s N [--spec PATH]` | Targeted regeneration; binding deltas become a proposal + `PLAN_CONTRADICTION` |
| `tgate version` | Print the build version |

## Manifest contract

A phase is one file, `tgate-output/plan/sprint_<N>_phase_<P>.md`. An
architect-generated `tgate-output/plan/sprint_<N>.md` is treated as a single
phase until Builder A splits it.

````markdown
```tgate:plan
paths = ["src/main.go", "internal/"]
create = ["src/main.go"]
modify = ["internal/worker.go"]
depends_on = []
exit_criteria = ["go build ./... succeeds", "the worker stops on close"]
```

Prose the Executor and Reviewer read.
````

`paths`, `create` and `modify` are advisory; their union is enforced by the
post-execution scope check, so a source write outside it is `SCOPE_CREEP`.
`exit_criteria` and `depends_on` are binding. L0 preflight checks that `create`
paths do not already exist, `modify` paths do, dependencies report completed in
the event log, and the spec hash still matches `plan_rendered`.

The manifest block is parsed strictly: the fence must be exactly
```` ```tgate:plan ```` on its own line, unknown keys are rejected (a typo'd
`depends_on` is an error, not "no dependencies"), and paths are cleaned before
validation, so `x/../..` is invalid. `plan --force` on an existing sprint file
refuses binding-field changes (they route to `tgate replan` →
`PLAN_CONTRADICTION` instead).

## What is physically enforced

The invariants are in [`AGENTS.md`](AGENTS.md). The ones that make the
measurements above meaningful:

- **No shell.** `run_command` takes `{program, args}`, matched against the gate
  commands plus `[tools.allowed_commands]`, executed with a locked cwd,
  sanitized env and a timeout. Pipes, redirection and substitution are not
  parsed, so they cannot happen. Config validation rejects shell interpreters
  (`sh`, `bash`, …) as gate or allowlisted programs and rejects wholesale
  (prefix-less) allowlist entries, at load *and* run time; a rule with no
  argument constraint matches nothing.
- **Relative paths only.** Absolute paths, `..` escapes and symlink escapes are
  rejected at the sandbox boundary. `tgate.toml`, `10th-gate-project.md`,
  `.git` and the sprint output tree are protected: no role may write them.
- **Chunk size.** The `write` tool rejects payloads over
  `pipeline.chunk_size_lines`, and `edit` applies the same cap to its
  replacement payload (files over 1 MiB are refused, not read into memory);
  the prompt merely explains the rejection.
- **Scope check is a diff.** Changed source paths are the executor's
  *successful* write/edit calls unioned with the work tree's `git status`
  (when the project is a git repo), so a file written by an allowlisted build
  command is still caught. A refused write changes nothing and is not
  reported. Outside the union of manifest paths → `SCOPE_CREEP`.
- **Single writer, single judge.** Only the Executor has source write access.
  Builder B writes fix plans into artifacts. Only the Reviewer produces
  findings, and only Go derives the verdict from `fail_on`. Minors never block.
- **Gates before review.** Compile/test exit codes are truth, run first, and are
  handed to the reviewer.
- **Append-only state.** `events.jsonl` is never mutated or truncated. Every
  transition is appended before it proceeds.

Event schema version: `0.5` (adds `steer`; 0.4 added `message`, `stage`,
`scope_check`, `fix_plan`, `confirmation`, `metrics`, `gotcha_captured`,
`decision`).

## Layout

```text
cmd/                 cobra CLI: init, plan, run, resume, pause, log, eval-review, doctor
internal/config/     tgate.toml decode, defaults, validation, temperature ladder
internal/llm/        net/http SSE client, tool deltas, abort, JSON schema mode
internal/loop/       prompt -> stream -> tools -> repeat; audit events
internal/tools/      sandbox, chunked write, edit, read/glob/grep, run_command
internal/findings/   schemas, line protocol, validation, derived verdicts
internal/render/     inspectable role templates (+ ./tgate/prompts overrides)
internal/roles/      model/thinking/temperature profiles + permission matrix
internal/planning/   manifests, architect, replan, dirty graph, reorder, L0 preflight
internal/gates/      configured subprocess gates; exit code is truth
internal/gotchas/    sqlite stack-scoped memory: dedup, search, capture
internal/history/    sqlite global sprint history (~/.tgate/history.db)
internal/pipeline/   the state machine, review passes, fix cycle, metrics
internal/state/      append-only JSONL, tolerant scan, replay/derive
internal/capabilities/ doctor probes and capability cache
internal/tui/        read-only Bubble Tea status view
evals/               fixture cases, corpora, mock provider, promptfoo adapter
demo/fakemodel/      scripted SSE endpoint for tests and demos
scripts/             demo.sh, fix-demo.sh, plan-demo.sh, rig-smoke.sh,
                     release.sh (cross-compile dist/), install.sh (curl | sh)
```

## Project status

Pre-1.0, released as **v0.0.1** (see [CHANGELOG.md](CHANGELOG.md); install with
`scripts/install.sh` or from the GitHub release archives). Implemented and
tested locally with **go1.27.4 darwin/arm64**:

- **Stage 0 (v0.0)** — build/vet/`go mod tidy` clean; `log` and `review-temp`
  complete. Executor residency tuning was dropped by owner decision.
- **Stage 1 (v0.0)** — SSE streaming with tool deltas and abort, role-scoped
  agent loop, physically chunked writes, allowlisted `run_command`,
  append-only state machine, gates before review, pause/resume and crash
  re-entry, two-pass reviewer with derived verdicts, coverage attestation,
  `OUTPUT_MALFORMED` retry, Builder B fix plans, confirmation re-review,
  convergence metrics, and the violation battery. Real-model runs on the rig
  planned and executed a sprint from a spec.
- **Stage 2 (v0.1)** — Architect role with validated sprint files; gotchas DB on
  `modernc.org/sqlite` with normalized dedup and keyword retrieval; L0
  preflight; `tgate init` project detection; self-hosted sprint that added
  `tgate version`.
- **History** — `~/.tgate/history.db` records every sprint run (outcome, fix
  cycles, gate failures, reviews, degenerate-empty count, wall-time split,
  verdicts, seat assignments, per-phase metrics) when `[history] enabled`;
  read it with `tgate history [--json] [--project]`.
- **Stage 3 (v0.2)** — Builder A phase plans and `plan_gap`, dirty graph and
  `tgate status`, `tgate replan` with binding-change gating, fast mode, the full
  intervention taxonomy with `decision.json`, the read-only TUI, and phase
  reordering.
- **Stage 4 (v1.x, gated)** — the native reviewer eval runner is accepted by the
  owner as *the* suite. The first real corpus point showed a degenerate-empty
  pass and 0/1 reviewer recall; a 3-sample ensemble is an experimental opt-in,
  not a default. Embeddings retrieval v2, the architect adapter, and the
  community registry remain blocked by their evidence gates. No gated feature is
  on by default.
- **T1.17/T1.18** — one real acceptance sprint on a real Android logging module
  (private; identity redacted): 6 findings, one fix cycle, scope enforced on an
  out-of-manifest file, passed after all six resolved (1,069 s, 544 events).

Evidence, including the unflattering parts, lives in
[`docs/STAGE-1-EVIDENCE.md`](docs/STAGE-1-EVIDENCE.md),
[`docs/STAGE-2-EVIDENCE.md`](docs/STAGE-2-EVIDENCE.md),
[`docs/STAGE-3-EVIDENCE.md`](docs/STAGE-3-EVIDENCE.md),
[`docs/STAGE-4-GATES.md`](docs/STAGE-4-GATES.md), and
[`docs/T1.17-T1.18-ACCEPTANCE.md`](docs/T1.17-T1.18-ACCEPTANCE.md).

## Tests

```bash
go build ./... && go vet ./... && go test ./...
```

Model-dependent behavior is demoed with doubles; the violation battery is
model-free by construction. Compile success is necessary and never sufficient —
every task in the plan carries a named demo, and the demo is the definition of
done.

## Known limits

- Reviewer schema output falls back `json_schema` → `json_object` → line
  protocol depending on the endpoint; see [`docs/PROVIDERS.md`](docs/PROVIDERS.md).
- Hosted providers need `[llm] api_key_env` (or a per-role override) **and**
  must support tool calls. A literal `api_key` in the config is refused at
  load and at run time — keys come from the environment only.
- The event log records full tool I/O: file contents the models read and
  command output. Treat `tgate-output/` as sensitive — keep it in
  `.gitignore` and never commit `events.jsonl`.
- The eval corpus is small: two synthetic fixtures (real-project fixtures were
  removed in the v0.0.1 privacy scrub). Enough to find problems; not enough to
  certify a model. Extend it before trusting a seat assignment outside your own
  experiments.
- A multi-sprint real-model run has not been executed end to end yet.
- The scope check's filesystem half uses `git status`, so in a non-git
  project only tool-record writes are seen, and git-ignored paths (e.g.
  `build/`) are invisible to it. Build-tool side effects inside ignored
  directories are the accepted boundary (Decision 5's threat model: build
  tools, nothing else).
- `edit` refuses files over 1 MiB; use chunked `write` for big rewrites.
- `--fresh` is not implemented; the log is append-only by design.
- Gotcha capture is best-effort: a summarizer outage is logged on the
  intervention (`gotcha_error`) but never hides the failure itself.
- A torn final event line is surfaced and refuses append rather than being
  silently repaired. Kill tests rely on single-write + fsync appends.
- The promptfoo adapter in `evals/promptfoo/` exists but has not been executed
  (node native deps failed on the authoring machine). The native runner is the
  supported path.

## Docs

Read in this order before changing code:

1. [`AGENTS.md`](AGENTS.md) — the contract: invariants, working rules, done.
2. [`docs/IMPLEMENTATION-PLAN.md`](docs/IMPLEMENTATION-PLAN.md) — stages, tasks,
   acceptance criteria.
3. [`docs/COMPONENT-DESIGN.md`](docs/COMPONENT-DESIGN.md) — modules, events,
   permission matrix, state machine.
4. [`docs/PRODUCT-SPEC.md`](docs/PRODUCT-SPEC.md) — why any of this exists.
5. [`docs/DESIGN-DECISIONS.md`](docs/DESIGN-DECISIONS.md) — the ten decisions
   and their rationale.

Also useful: [`MANUAL.md`](MANUAL.md) (the full operator manual, with a
ten-minute quickstart), [`docs/RELEASE-v0.0.1.md`](docs/RELEASE-v0.0.1.md)
(the v0.0.1 release notes), [`CHANGELOG.md`](CHANGELOG.md),
[`docs/DEPLOYMENT.md`](docs/DEPLOYMENT.md) (llama-swap
and residency notes), [`docs/PROVIDERS.md`](docs/PROVIDERS.md) (endpoint
compatibility matrix), [`evals/README.md`](evals/README.md) (fixture format).

---

*You shall not pass unless it compiles. Metrics included.*
