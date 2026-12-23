#!/usr/bin/env bash
# Offline find -> fix -> confirm demo (v0.0 1C/1D mechanics).
#
# The reviewer in demo/fakemodel is scripted to report one grounded major
# finding, Builder B writes a fix plan, the Executor applies the patch, and the
# confirmation pass reports the finding resolved. This proves the harness
# wiring; it is not a claim about model quality. Rig runs use llama-swap.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/tgate-fix-demo.XXXXXX")"
PORT="${PORT:-18082}"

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
mkdir -p "$PROJ/tgate-output/plan"
cat >"$PROJ/go.mod" <<'EOF'
module demo

go 1.22
EOF
cat >"$PROJ/tgate-output/plan/sprint_1_phase_1.md" <<'EOF'
```tgate:plan
paths = ["main.go"]
depends_on = []
exit_criteria = ["go build . succeeds"]
```

Create main.go. The scripted reviewer will report one major defect, the fix
cycle will patch it, and the confirmation pass will close it.
EOF
cat >"$PROJ/10th-gate-project.md" <<'EOF'
tech_stack: Go
EOF

cat >"$PROJ/tgate.toml" <<EOF
[project]
root = "."
tech_stack = "Go"

[models]
executor = "fake-exec"
reviewer = "fake-review"
builder_b = "fake-builder"

[review]
detection_temp_default = 0.8
detection_temp_schedule = [0.8, 0.6]
detection_seed = 7
review_pending_grace = 0
fail_on = ["blocker", "major"]
max_findings = 20

[pipeline]
mode = "precise"
chunk_size_lines = 300
max_gate_attempts = 2

[gates]
compile = ["go", "build", "."]
test = ["go", "test", "."]

[llm]
endpoint = "http://127.0.0.1:$PORT"
structured_output = "auto"

[output]
dir = "./tgate-output"
EOF

say "start scripted endpoint (fix scenario)"
"$WORK/fakemodel" -addr "127.0.0.1:$PORT" -fix >"$WORK/fake.log" 2>&1 &
FAKE_PID=$!
for _ in $(seq 1 50); do
  curl -fsS "http://127.0.0.1:$PORT/health" >/dev/null 2>&1 && break
  sleep 0.1
done

say "run the find -> fix -> confirm phase"
cd "$PROJ"
"$WORK/tgate" run -s 1
"$WORK/tgate" log -s 1 --limit 60

EVENTS="$PROJ/tgate-output/sprint_1/events.jsonl"
say "assertions"
grep -q '"result":"FAILED"' "$EVENTS" && echo "review derived FAILED"
grep -q '"type":"fix_plan"' "$EVENTS" && echo "Builder B fix plan logged"
grep -q '"type":"confirmation"' "$EVENTS" && echo "confirmation pass logged"
grep -q '"result":"PASSED"' "$EVENTS" && echo "confirmation derived PASSED"
grep -q '"status":"resolved"' "$EVENTS" && echo "F1 marked resolved"
grep -q '"type":"sprint_end"' "$EVENTS" && echo "sprint_end present"
grep -q 'println("fixed")' main.go && echo "patch applied to main.go"

say "fix demo passed"
