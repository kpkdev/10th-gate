#!/usr/bin/env bash
# Offline Stage 2 demo: tgate plan -> tgate run with zero manual steps.
#
# The planner and model endpoint are scripted doubles. This proves the
# planner/manifest/plan_rendered/L0 wiring, not model planning quality.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/tgate-plan-demo.XXXXXX")"
PORT="${PORT:-18084}"

export GOCACHE="${GOCACHE:-/tmp/tgate-gocache}"
export GOMODCACHE="${GOMODCACHE:-/tmp/tgate-modcache}"
export GOSUMDB=off

cleanup() {
  [[ -n "${FAKE_PID:-}" ]] && kill "$FAKE_PID" 2>/dev/null || true
}
trap cleanup EXIT

say() { printf '\n\033[1m== %s\033[0m\n' "$*"; }

say "build tgate and the scripted endpoint"
(cd "$ROOT" && go build -o "$WORK/tgate" . && go build -o "$WORK/fakemodel" ./demo/fakemodel)

PROJ="$WORK/proj"
mkdir -p "$PROJ"
cat >"$PROJ/go.mod" <<'EOF'
module plandemo

go 1.22
EOF
cat >"$PROJ/SPEC.md" <<'EOF'
# Plan demo spec

Build a tiny Go program with one exported function and a table-driven test.
It must compile and pass its tests. Keep the surface minimal.
EOF
cat >"$PROJ/10th-gate-project.md" <<'EOF'
tech_stack: Go
spec: SPEC.md
EOF

cat >"$PROJ/tgate.toml" <<EOF
[project]
root = "."
tech_stack = "Go"
spec = "SPEC.md"

[models]
planner = "fake-planner"
executor = "fake-exec"
reviewer = "fake-review"
builder_a = "fake-builder-a"
builder_b = "fake-builder"

[review]
detection_temp_default = 0.4
detection_seed = 42
fail_on = ["blocker", "major"]
max_findings = 10

[pipeline]
mode = "precise"
chunk_size_lines = 300
max_gate_attempts = 1

[gates]
compile = ["go", "build", "."]
test = ["go", "test", "."]

[gotchas]
enabled = true
db = "$PROJ/gotchas.db"
max_per_plan = 20

[llm]
endpoint = "http://127.0.0.1:$PORT"
structured_output = "auto"

[output]
dir = "./tgate-output"
EOF

say "start scripted endpoint"
"$WORK/fakemodel" -addr "127.0.0.1:$PORT" -delay 0 >"$WORK/fake.log" 2>&1 &
FAKE_PID=$!
for _ in $(seq 1 50); do
  curl -fsS "http://127.0.0.1:$PORT/health" >/dev/null 2>&1 && break
  sleep 0.1
done

cd "$PROJ"
say "tgate plan"
"$WORK/tgate" plan --spec SPEC.md --sprints 1

say "the generated sprint file"
cat tgate-output/plan/sprint_1.md

say "tgate run -- zero manual steps"
"$WORK/tgate" run -s 1

say "event log"
"$WORK/tgate" log -s 1 --limit 45

say "assertions"
EVENTS="$PROJ/tgate-output/sprint_1/events.jsonl"
grep -q '"type":"plan_rendered"' "$EVENTS" && echo "plan_rendered present"
grep -q '"type":"plan_preflight_result"' "$EVENTS" && echo "L0 preflight ran"
grep -q '"type":"sprint_end"' "$EVENTS" && echo "sprint_end present"
grep -q 'func main' main.go && echo "source written by the executor"
go build . && echo "go build . OK"

say "plan demo passed"
