# tgate — The 10th Gate Manual

**Version:** 0.0.1 (see CHANGELOG.md)
**Audience:** developers who already know their models, endpoints, and gates.

---

## 1. What the hell is this?

`tgate` is a **gated sprint harness** for AI-assisted software work.

It is not a chat, not an IDE, and not an autonomous agent that edits whatever it
wants. It is a small, opinionated state machine that:

1. turns a specification into sprint plans
2. splits a sprint into phases
3. lets an executor write source
4. runs gates
5. lets a reviewer find defects
6. derives a verdict in code
7. stops when the work is wrong

The harness owns sequencing. The models own content.

```text
spec -> sprint plan -> phase plan -> execution -> gates -> review -> verdict
```

Nothing advances because a model says it is done. A gate passes, or the sprint
stops.

### What it is for

- teams and individuals who want to route different models to different jobs
- local/private inference where source should not leave the machine
- changes that need an auditable trail
- developers who use frontier models for planning and cheaper/local models for
  execution
- projects where a green test run must mean something

### What it is not for

- a 30-second one-line edit
- an autonomous agent that runs for hours
- a general chat interface
- a replacement for code review
- a promise that a model’s output is correct

The target user is someone who knows why they want a particular model in the
architect, executor, or reviewer seat.

---

## 2. Install and build

Releases are distributed as platform archives (darwin/linux/windows,
amd64/arm64). One-line install — downloads the tarball, verifies its sha256
against the release `checksums.txt`, installs to `/usr/local/bin` or
`~/.local/bin`:

```bash
curl -fsSL https://raw.githubusercontent.com/kpkdev/10th-gate/main/scripts/install.sh | sh
tgate version
```

Or download a `tgate_<version>_<os>_<arch>.tar.gz` from the GitHub releases
page yourself and verify it (`sha256sum -c checksums.txt`).

Or build from source (pure Go, no CGO, no runtime needed):

```bash
git clone https://github.com/kpkdev/10th-gate.git && cd 10th-gate
go build -trimpath -ldflags='-s -w' -o /tmp/tgate-bin .
/tmp/tgate-bin version        # tgate 0.0.1 (…)
/tmp/tgate-bin version --json # {"version":…, "commit":…, "go":…}
```

`scripts/release.sh` reproduces the release archives from a checkout.

---

## Quickstart — first sprint in ten minutes

This assumes the binary is built at `/tmp/tgate-bin` and an
OpenAI-compatible endpoint is reachable.

### 1. Create a disposable project

```bash
mkdir -p ~/tgate-quickstart
cd ~/tgate-quickstart
go mod init example.com/quickstart
```

Write a small but real spec:

````bash
cat > SPEC.md <<'SPEC'
# Quickstart calculator

Create a Go package `calc` under `calc/`.

## API

```go
func Add(a, b int) int
func Sub(a, b int) int
```

## Rules

- integer arithmetic only
- no external dependencies
- table-driven tests in `calc/calc_test.go`

## Acceptance

- `go build ./...` passes
- `go test ./...` passes
- tests cover Add, Sub, zero, and negative values
SPEC
````

### 2. Set up models

```bash
/tmp/tgate-bin init
```

Recommended answers:

```text
Default endpoint:  http://<rig-ip>:11434/v1
Architect:         qwen38          (or a frontier model)
Builder:           qwen38
Executor:          qwen36-coder-q5
Reviewer:          qwen36-coder-q5
Providers:         <blank for local-only>
Compile gate:      go build ./...
Test gate:         go test ./...
Detection temp:    0.40
```

To use a frontier architect, at the provider step enter:

```text
Roles with a separate endpoint › architect
Endpoint for architect › https://api.deepseek.com/v1
API key env for architect › DEEPSEEK_API_KEY
architect model › deepseek-v4.1-flash
```

The key must already be exported:

```bash
export DEEPSEEK_API_KEY='sk-...'
```

If a global config already exists, `init` asks whether to configure the project
only. Answer `y` for this quickstart.

`init` writes:

```text
~/tgate-quickstart/10th-gate-project.md
~/.config/10th-gate/tgate.toml
```

No `tgate.toml` in the project directory.

Probe the transports once before spending sprint time:

```bash
/tmp/tgate-bin doctor
```

You want `chat=true` for every role. `tools=false` is acceptable only for the
reviewer; schema support should include `json_schema` or `json_object` (or
`line` as the last resort).

### 3. Talk the plan out

```bash
/tmp/tgate-bin spec
```

Example session:

```text
you › Build a tiny calculator package with Add and Sub, plus table tests.
architect › Should it be a library only, or also a command?
you       › Library only for now. Keep the scope to calc/.
architect › Proposed API: Add(a,b int) int, Sub(a,b int) int.
you       › /spec
```

Writes:

```text
SPEC.md
tgate-output/plan-chat.md
```

### 4. Generate the sprint

```bash
/tmp/tgate-bin plan --spec SPEC.md --sprints 1
```

Read the result before running:

```bash
sed -n '1,60p' tgate-output/plan/sprint_1.md
```

You should see:

- `paths`
- `create`
- `modify`
- `depends_on`
- `exit_criteria`

Builder A will split this sprint into phases during the run.

### 5. Start the harness

Use two terminals.

Terminal A — the monitor:

```bash
cd ~/tgate-quickstart
/tmp/tgate-bin status
```

Terminal B — the run:

```bash
cd ~/tgate-quickstart
/tmp/tgate-bin run -s 1
```

### 6. Watch the progress

In the TUI you should see:

```text
BUILD_PLAN_A  plan   builder writes the phase plan
EXECUTING     exec   executor writes calc/ and tests
GATE_SOFT     gate   compile and test run
REVIEWING     rev    reviewer emits findings
NEXT_PHASE    sys    verdict and phase close
```

What to look at:

- **phases** — current phase and state
- **gates** — compile/test result and duration
- **defects** — reviewer findings; `enter` opens detail
- **verifications** — confirmation passes per finding ID (resolved / unresolved / regressed + new findings)
- **intervention** — only appears when the run stops
- **verdict history** — every derived verdict with its blocking finding IDs
- **event stream** — role handoffs and compact events
- **gate animation** — plays when a live gate passes

Useful keys:

```text
[ ]      previous/next sprint tab
tab      switch focus
d        focus defects
v        focus verifications
G        dirty sprint graph
j / k    move or scroll
enter    plan or finding detail
i        steer the active role
x        request pause
t        review temperature (while a review is pending)
y/n/u    intervention: retry / abort / accept
f        follow stream   h compact/verbose   e elapsed time
p / n    previous/next phase   < / > stream top/tail
?        help   q quit
```

If the executor goes in the wrong direction, press `i` and send a short
instruction. If it loops, use `x`, fix the cause, then `resume`.

### 7. Read the result

```bash
/tmp/tgate-bin report -s 1
/tmp/tgate-bin explain -s 1
```

`report` gives per-role time/tokens, gates, and fix cycles.
`explain` gives the latest failure and next action.

For a non-interactive snapshot:

```bash
/tmp/tgate-bin status --snapshot
```

### 8. What a pass looks like

```text
sprint complete: events=... phases=1
  phase 1: PASSED  attempts=0/2 fix_cycles=0 gate_failures=0
```

If it fails cleanly:

```text
intervention GATE_FAIL_EXHAUSTED: ...
state preserved in tgate-output/sprint_1/events.jsonl
```

Do not delete the event log. Fix the cause and:

```bash
/tmp/tgate-bin decide -s 1 --decision retry --note "what changed"
/tmp/tgate-bin resume -s 1
```

### 9. Optional: make this a profile

Once the setup works, save it:

```bash
/tmp/tgate-bin profile create local \
  --architect qwen38 \
  --builder qwen38 \
  --executor qwen36-coder-q5 \
  --reviewer qwen36-coder-q5

/tmp/tgate-bin profile use local
```

Now every project can select `local` with one line in
`10th-gate-project.md`:

```markdown
profile: local
```

### 10. The ten-minute checklist

- [ ] project exists
- [ ] `10th-gate-project.md` exists
- [ ] global `tgate.toml` exists
- [ ] `tgate doctor` passes
- [ ] `SPEC.md` exists
- [ ] `sprint_1.md` exists
- [ ] TUI shows the run
- [ ] gates pass or an intervention is legible
- [ ] `report` explains the cost and result

---

## 3. The four roles

```text
architect -> decides what and when
builder   -> decides how, for one phase or fix
executor  -> writes source
reviewer  -> finds defects
```

| Role | Used by | Writes |
|---|---|---|
| architect | `tgate spec`, `tgate plan`, `tgate replan` | spec/plan files only |
| builder | Builder A phase plan, Builder B fix plan | plan files only |
| executor | `tgate run` | source and tests |
| reviewer | `tgate run` | findings only |

The architect is used at the beginning and when the plan is wrong. It is not in
the execution loop.

| Event role | User-facing label |
|---|---|
| `architect` | `arch` |
| `builder_a` | `plan` |
| `builder_b` | `fix` |
| `executor` | `exec` |
| `reviewer` | `rev` |
| gate/system | `gate` / `sys` |

---

## 4. Global config and project metadata

### Global config

Unix / macOS:

```text
$XDG_CONFIG_HOME/10th-gate/tgate.toml
# otherwise
~/.config/10th-gate/tgate.toml
```

Windows:

```text
%LOCALAPPDATA%\10th-gate\tgate.toml
```

It holds machine-wide settings:

- models
- per-role endpoints
- per-role API key env names
- profiles
- review, pipeline, LLM, and output defaults
- allowlist

### Project metadata

Every project has:

```text
<project>/10th-gate-project.md
```

Canonical shape:

````markdown
# 10th Gate project

tech_stack: Rust
spec: SPEC.md
profile: local

```toml
[gates]
compile = ["cargo", "build"]
test = ["cargo", "test"]
```
````

It holds project-scoped settings:

- tech stack
- spec path
- selected profile
- gates

No `tgate.toml` is written into the project root.

### Profiles

Profiles are named role/model assignments in the global config:

```toml
[profiles.local]
architect = "qwen38"
builder = "qwen38"
executor = "qwen36-coder-q5"
reviewer = "qwen36-coder-q5"

[profiles.frontier]
architect = "deepseek-v4.1-flash"
builder = "qwen38"
executor = "qwen36-coder-q5"
reviewer = "qwen36-coder-q5"

[profiles.frontier.model_endpoints]
architect = "https://api.deepseek.com/v1"

[profiles.frontier.model_api_key_env]
architect = "DEEPSEEK_API_KEY"
```

Resolution:

```text
base [models] -> project profile -> command --profile
```

A command override replaces the project profile; it does not stack on it.

---

## 5. First run

```bash
mkdir rust-project-1
cd rust-project-1
cargo init --bin .
/tmp/tgate-bin init
```

The wizard:

1. asks for the default endpoint
2. detects the tech stack (or writes the detected one)
3. assigns architect, builder, executor, reviewer
4. offers per-role provider overrides
5. configures gates
6. chooses the detection temperature

On an existing project, `tgate init` defaults to updating only the tech stack
and gates. It asks first:

```text
Full configuration already exists. Configuring project ONLY.
Press y to continue, n to enter full config [y] ›
```

Then:

```bash
/tmp/tgate-bin spec
# discuss the idea, then /spec
/tmp/tgate-bin plan --spec SPEC.md --sprints 1
/tmp/tgate-bin status       # terminal A
/tmp/tgate-bin run -s 1     # terminal B
```

---

## 6. Command reference

Every command supports `-h, --help`.

| Command | What it does |
|---|---|
| `tgate init` | Full wizard, or update only project stack + gates |
| `tgate profile` | List, show, create, or select model profiles |
| `tgate spec` | Plan-mode chat; writes `SPEC.md` |
| `tgate plan` | Architect writes sprint files |
| `tgate replan` | Regenerate one dirty sprint |
| `tgate run` | Execute a sprint through gates and review |
| `tgate resume` | Continue a paused/interrupted sprint |
| `tgate pause` | Request a cooperative pause |
| `tgate status` | Read-only TUI / graph / JSON |
| `tgate doctor` | Probe endpoints/models/tools/schema |
| `tgate report` | Per-role tokens, time, gates, fix cycles |
| `tgate explain` | Latest failure and next action |
| `tgate log` | Human-readable event log |
| `tgate review-temp` | Override the next review temperature |
| `tgate steer` | Guidance injected into the active role's next turn |
| `tgate decide` | Answer an intervention |
| `tgate intervene` | Record a wrong-direction/override |
| `tgate eval-review` | Score the reviewer against fixtures |
| `tgate history` | Global sprint history from `~/.tgate/history.db` |
| `tgate version` | Print version |
| `tgate completion` | Shell completion |
| `tgate help` | Help for any command |

### `tgate init`

Set up machine or project configuration.

```bash
tgate init
tgate init --yes --endpoint http://host:8080
tgate init --project-only
tgate init --force --full
```

Behavior:

- no global config: full wizard
- global config exists: project-only by default, with a prompt
- `--project-only`: only tech stack + gates
- `--force --full`: reconfigure endpoint/models/providers/review/gates

Useful flags:

```text
--endpoint URL
--architect MODEL
--builder MODEL
--executor MODEL
--reviewer MODEL
--tech-stack STACK
--spec PATH
--compile "go build ./..."
--test "go test ./..."
--model-endpoint role=URL
--model-key-env role=ENV
--review-temp FLOAT
--allow "program:arg1,arg2"
--yes
--project-only
--force
--full
```

`--planner` and `--plan-model` remain deprecated aliases for `--architect`.

---

### `tgate profile`

Manage named model assignments.

```bash
tgate profile list
tgate profile show
tgate profile show --profile frontier
tgate profile use frontier
tgate profile create frontier --architect ... --builder ... --executor ... --reviewer ...
```

#### `profile list`

Lists profiles. `*` marks the project’s active profile.

#### `profile show`

Shows effective values:

```text
active profile: frontier (project)

architect  model=deepseek-v4.1-flash  endpoint=https://api.deepseek.com/v1 key_env=DEEPSEEK_API_KEY
builder    model=qwen38               endpoint=http://.../v1 key_env=-
...
```

Secrets are never printed; only the env var name.

#### `profile use`

Writes `profile: <name>` into `10th-gate-project.md`, preserving stack, spec,
and gates.

#### `profile create`

Appends a profile to the global config without rewriting comments.

```bash
tgate profile create frontier \
  --architect deepseek-v4.1-flash \
  --builder qwen38 \
  --executor qwen36-coder-q5 \
  --reviewer qwen36-coder-q5 \
  --model-endpoint architect=https://api.deepseek.com/v1 \
  --model-key-env architect=DEEPSEEK_API_KEY
```

`--default` sets `default_profile`.

---

### `tgate spec` (plan mode)

A conversation with the architect. Aliases: `plan-mode`, `brainstorm`.

```bash
tgate spec
tgate spec --profile frontier
tgate spec --out SPEC.md --force
```

Commands inside the chat:

```text
/spec      generate the complete SPEC.md and write it
/show      show the last generated document
/clear     start a new conversation
/help      list commands
/quit      leave (transcript is written)
```

Writes:

```text
SPEC.md
tgate-output/plan-chat.md
```

Flags:

```text
--model MODEL
--profile PROFILE
--out PATH
--temperature FLOAT
--transcript PATH
--force
```

---

### `tgate plan`

Turns the spec into sprint files using the architect.

```bash
tgate plan --spec SPEC.md --sprints 1
tgate plan --spec SPEC.md --sprints 3
tgate plan --spec SPEC.md --sprints 1 --force
```

Writes:

```text
tgate-output/plan/sprint_1.md
...
```

Each file contains a `tgate:plan` manifest and prose.

It does **not** run code, gates, review, or create phase files.

Flags:

```text
--spec PATH
--sprints N
--force
--profile PROFILE
```

Existing sprint files block the command unless `--force` is used.

---

### `tgate replan`

Regenerates one dirty sprint file.

```bash
tgate replan -s 2 --spec SPEC.md
```

Flags:

```text
-s, --sprint N
--spec PATH
--profile PROFILE
```

---

### `tgate run`

Runs the gated pipeline.

```bash
tgate run -s 1
tgate run -s 1 --fast
tgate run -s 1 --json
tgate run -s 1 --profile frontier
tgate run -s 1 --phase 2
```

Flags:

```text
-s, --sprint N
--phase P
--review-temp FLOAT
--fast
--json
--profile PROFILE
```

`--fast` skips Builder A and uses tighter turn budgets.
`--json` emits the sprint report as JSON.

Exit behavior:

- passed sprint: exit 0
- clean intervention: exit 0, state preserved
- pause: exit 0, state preserved
- configuration/transport error: non-zero
- internal failure: non-zero

---

### `tgate resume`

Replays the event log and continues.

```bash
tgate resume -s 1
tgate resume -s 1 --fast
tgate resume -s 1 --json
```

Clears a pause marker, then resumes from the log. Same flags as `run`, except
it repeats the remaining phases by default.

---

### `tgate pause`

Requests a cooperative pause.

```bash
tgate pause -s 1
```

The pipeline stops at the next checkpoint. Resume with `tgate resume -s 1`.

The TUI’s `x` key writes the same marker.

---

### `tgate status`

Read-only TUI over the event log.

```bash
tgate status
tgate status -s 1
tgate status --snapshot
tgate status --plain
tgate status --json
```

- default: interactive TUI
- `--snapshot`: one frame to stdout
- `--plain`: dependency/clean text
- `--json`: machine-readable graph

TUI keys:

```text
[ ]        previous/next sprint tab
tab        cycle focus
j / k      move or scroll
enter      plan or defect detail
d          focus defects
v          focus verifications (confirmation passes, per finding ID)
G          graph
?          help
i          steer the active role
x          request pause
t          review temperature (pending review only)
f          follow stream
h          compact/verbose stream
e          elapsed time
p / n      previous/next phase boundary
< / >      stream top/tail
y / n / u  intervention: retry / abort / accept
esc        close overlay or clear follow
q          quit
```

The TUI only writes sidecars, never source or pipeline state.

---

### `tgate doctor`

Probes each role’s endpoint and model and caches the result.

```bash
tgate doctor
tgate doctor --role architect
tgate doctor --profile frontier
tgate doctor --json
tgate doctor --timeout 2m
```

Checks:

- `/models`
- chat completion
- tool calling
- `json_schema`
- `json_object`
- `guided_json`
- `line` fallback

Cache:

```text
<global-config-dir>/capabilities.json
```

The pipeline refuses to start if a cached chat probe for a role is known
broken. Re-run `doctor` after changing endpoint/model.

---

### `tgate report`

Summarizes a sprint from the event log.

```bash
tgate report -s 1
tgate report -s 1 --json
tgate report -s 1 --output /path/to/tgate-output
```

Reports:

- result and wall time
- phases and fix cycles
- per-role calls, tokens, time
- gates: runs, pass/fail, time
- interventions

---

### `tgate explain`

One-screen answer for the latest failure.

```bash
tgate explain -s 1
tgate explain -s 1 --output /path/to/tgate-output
```

Shows the latest intervention or verdict and the next action.

---

### `tgate log`

Human-readable event log.

```bash
tgate log -s 1
tgate log -s 1 --limit 100
tgate log -s 1 --limit 0
```

Raw JSON stays in `events.jsonl`; this is a projection.

---

### `tgate review-temp`

Live override for the next review.

```bash
tgate review-temp 0.6 -s 1
```

Writes `turn_control.json`. The pipeline consumes it at the `review_pending`
checkpoint during the grace window.

---

### `tgate decide`

Answer an intervention.

```bash
tgate decide -s 1 --decision retry --note "fixed the toolchain"
tgate decide -s 1 --decision abort
tgate decide -s 1 --decision accept --note "accept the replan"
```

Flags:

```text
--decision retry|abort|accept
--intervention TYPE     optional guard
--note TEXT
--signed-by NAME
```

---

### `tgate intervene`

Record a human-spotted direction problem.

```bash
tgate intervene -s 1 --type WRONG_DIRECTION --note "this should change the adapter"
tgate intervene -s 1 --type HUMAN_OVERRIDE --note "I am taking over"
```

This is not the same as `steer`. `intervene` records a hard intervention;
`steer` sends guidance to the active role.

---

### `tgate eval-review`

Runs the reviewer over fixture cases and scores recall/precision.

```bash
tgate eval-review --cases evals/cases
tgate eval-review --case map-race --json
tgate eval-review --reviewer qwen38 --samples 3
```

Flags:

```text
--cases DIR
--case NAME
--reviewer MODEL
--endpoint URL
--samples N
--ensemble N
--temp FLOAT
--max-tokens N
--thinking
--json
--out PATH
```

This is a benchmark tool, not the sprint pipeline.

---

### `tgate version`

```bash
tgate version
tgate version --json
```

---

### `tgate completion`

Generated shell completion:

```bash
tgate completion bash
tgate completion zsh
tgate completion fish
```

---

## 7. How a sprint runs

```text
PLANNING
  -> BUILD_PLAN_A
  -> EXECUTING
  -> GATE_SOFT
  -> REVIEWING
  -> CONFIRMING (if fixed)
  -> NEXT_PHASE / FIX_B / intervention
```

1. Architect has already written `sprint_N.md`.
2. Builder A reads the sprint and source; writes a phase plan.
3. Executor writes source and tests within the manifest.
4. Gates run. Exit code is truth.
5. Reviewer detects findings; verdict is derived in Go from `fail_on`.
6. On blocking findings, Builder B writes a fix plan; Executor applies it.
7. Confirmation re-checks findings by ID.
8. The phase passes, or an intervention stops the pipeline.

The event log is append-only:

```text
tgate-output/sprint_N/events.jsonl
```

Every transition is logged before it proceeds. The log records full tool I/O
(file contents the models read, command output), so treat `tgate-output/` as
sensitive: keep it in `.gitignore` and never commit `events.jsonl`.

---

## 8. Sidecars

The TUI and CLI write small request files; the pipeline consumes them.

| File | Writer | Meaning |
|---|---|---|
| `turn_control.json` | TUI/`review-temp` | next review temperature |
| `decision.json` | TUI/`decide` | retry / abort / accept |
| `steer.json` | TUI `i` / `tgate steer` | guidance before next model turn |
| `pause` | TUI `x` / `pause` | cooperative pause marker |

Steering is consumed by the active role before its next turn. If the sprint is
paused, it stays queued.

---

## 9. Failure and recovery

### Pause

```bash
tgate pause -s 1
tgate resume -s 1
```

### Intervention

```bash
tgate explain -s 1
tgate log -s 1 --limit 80
tgate decide -s 1 --decision retry --note "what changed"
tgate resume -s 1
```

Common types:

- `GATE_FAIL_EXHAUSTED`
- `SCOPE_CREEP`
- `OUTPUT_MALFORMED`
- `PLAN_CONTRADICTION`
- `LOOP_DETECTED`
- `ENVIRONMENT_FAILURE`

### Malformed reviewer output

Check the intervention payload in `tgate explain`/`report`. Fix the provider
schema mode with `doctor`, or steer the model to the exact shape. Then resume.

### Dirty plan

```bash
tgate replan -s 2 --spec SPEC.md
```

### Wrong direction

```bash
tgate intervene -s 1 --type WRONG_DIRECTION --note "..."
tgate decide -s 1 --decision retry --note "..."
```

---

## 10. Config reference

### Global config example

```toml
[project]
root = "."
spec = "SPEC.md"

[models]
architect = "qwen38"
builder = "qwen38"
executor = "qwen36-coder-q5"
reviewer = "qwen36-coder-q5"

[model_endpoints]
architect = "http://<rig-ip>:11434/v1"

[model_api_key_env]
architect = ""

[roles]
architect_thinking = true
builder_thinking = true
executor_thinking = false
reviewer_thinking = true

[review]
detection_temp_default = 0.4
detection_temp_schedule = [0.4, 0.3, 0.2]
detection_seed = 42
detection_samples = 1
review_pending_grace = 0
fail_on = ["blocker", "major"]
max_findings = 10

[pipeline]
mode = "precise"
reorder_enabled = true
chunk_size_lines = 300
max_gate_attempts = 2
max_executor_turns = 80
max_builder_turns = 12
max_reviewer_turns = 8
max_fix_turns = 8

[gates]
compile = ["go", "build", "./..."]
test = ["go", "test", "./..."]

[llm]
endpoint = "http://<rig-ip>:11434/v1"
structured_output = "auto"
api_key_env = ""                             # literal api_key is refused; use an env var name
max_tokens = 8192

[output]
dir = "./tgate-output"
clear_on_start = false
diagnostic = false
```

### Key rules

- `go.mod`/`Cargo.toml`/etc. do not define the stack; `10th-gate-project.md` does.
- `tgate.toml` is global, not project-local.
- gates run with no shell; each is one argv.
- `structured_output = "auto"` tries strict schema first and falls back.
- API keys are env vars; literal keys are discouraged.

---

## 11. Security and limits

- The executor is the only source writer.
- Commands run with an allowlist and no shell.
- Write paths are enforced by the manifest.
- The TUI is read-only except sidecars.
- API keys are read from environment variables; a literal `api_key` in the
  config is refused at load and at run time.
- The event log can contain source snippets/evidence; treat it as sensitive
  and never commit it (keep `tgate-output/` gitignored).
- There is no retention/redaction policy yet.
- There is no team identity or signed approval yet.
- The event log is append-only; do not truncate it.
- One writer per event log is assumed.
- Windows support exists on paper and is not yet battle-tested.

---

## 12. Known limitations

- model quality varies; a weak reviewer causes false greens
- local models can loop; `LOOP_DETECTED` catches repeated tool calls
- provider schema/tool support varies; run `doctor`
- `--fast` is a speed/quality tradeoff
- no team policy, CI identity, cost enforcement, or redaction yet
- release version is still pre-1.0
- `tgate profile create` appends a block; it does not edit existing profiles

---

## 13. Cheat sheet

```bash
# once per machine
tgate init

# once per project
cd project
tgate init
tgate spec          # talk, /spec
tgate plan --sprints 1

# every sprint
tgate status        # terminal A
tgate run -s 1      # terminal B
tgate report -s 1
tgate explain -s 1

# pause / steer / decide
tgate pause -s 1
tgate resume -s 1
# TUI: i steer, x pause
tgate decide -s 1 --decision retry --note "fixed"

# profiles
tgate profile list
tgate profile show
tgate profile use frontier
tgate run -s 1 --profile local

# diagnostics
tgate doctor
tgate log -s 1 --limit 100
```

---

## 14. One-sentence summary

**tgate is a small, opinionated harness that lets the right model do each job, puts a gate between every handoff, and leaves an event log that explains what happened.**
