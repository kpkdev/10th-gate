#!/usr/bin/env bash
# Offline end-to-end demo of the v0.0 slice.
#
#   ./scripts/demo.sh          # one phase through executor -> gates -> review
#   ./scripts/demo.sh --crash  # kill -9 mid-chunk, then resume to completion
#
# The model endpoint is demo/fakemodel, a scripted SSE double. It proves the
# harness mechanics; it says nothing about inference quality. Rig runs point
# tgate.toml at llama-swap instead.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/tgate-demo.XXXXXX")"
PORT="${PORT:-18081}"
CRASH=0
[[ "${1:-}" == "--crash" ]] && CRASH=1

export GOCACHE="${GOCACHE:-/tmp/tgate-gocache}"
export GOMODCACHE="${GOMODCACHE:-/tmp/tgate-modcache}"
export GOSUMDB=off

cleanup() {
  [[ -n "${FAKE_PID:-}" ]] && kill "$FAKE_PID" 2>/dev/null || true
  [[ -n "${TG_PID:-}" ]] && kill "$TG_PID" 2>/dev/null || true
}
trap cleanup EXIT

say() { printf '\n\033[1m== %s\033[0m\n' "$*"; }

say "build tgate and the fake endpoint"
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
exit_criteria = ["go build . succeeds", "main.go contains four chunks of prints"]
```

Create `main.go` with a `main` function that prints several lines. Write it in
chunks; the write tool rejects oversized payloads.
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

start_fake() {
  "$WORK/fakemodel" -addr "127.0.0.1:$PORT" -delay "${1:-1s}" >"$WORK/fake.log" 2>&1 &
  FAKE_PID=$!
  for _ in $(seq 1 50); do
    if curl -fsS "http://127.0.0.1:$PORT/health" >/dev/null 2>&1; then return 0; fi
    sleep 0.1
  done
  echo "fake endpoint did not start; log:" >&2
  cat "$WORK/fake.log" >&2
  exit 1
}

stop_fake() {
  kill "$FAKE_PID" 2>/dev/null || true
  wait "$FAKE_PID" 2>/dev/null || true
  FAKE_PID=""
}

EVENTS="$PROJ/tgate-output/sprint_1/events.jsonl"

say "start fake endpoint"
start_fake 1s

cd "$PROJ"
if [[ "$CRASH" == "1" ]]; then
  say "run until the first chunk is written"
  "$WORK/tgate" run -s 1 >"$WORK/run1.log" 2>&1 &
  TG_PID=$!
  for _ in $(seq 1 100); do
    count=$(grep -c '"type":"tool_result"' "$EVENTS" 2>/dev/null || true)
    [[ "${count:-0}" -ge 1 ]] && break
    sleep 0.1
  done
  sleep 0.3 # the endpoint is now delaying chunk two
  say "kill -9 mid-executor-chunk"
  kill -9 "$TG_PID" 2>/dev/null || true
  wait "$TG_PID" 2>/dev/null || true
  TG_PID=""
  stop_fake
  echo "events after kill: $(wc -l <"$EVENTS" | tr -d ' ')  bytes on disk: $(wc -c <main.go 2>/dev/null || echo 0)"
  say "restart a fresh endpoint and resume"
  start_fake 0s
  "$WORK/tgate" resume -s 1
else
  say "run the phase"
  "$WORK/tgate" run -s 1
fi

say "event log"
"$WORK/tgate" log -s 1 --limit 40

say "compiled artifact"
go build . && echo "go build . OK"
wc -l main.go
wc -c main.go

say "verify final state"
grep -q '"type":"sprint_end"' "$EVENTS" && echo "sprint_end present"
grep -q '"type":"confirmation"' "$EVENTS" && echo "confirmation pass present" || true

if [[ "$CRASH" == "1" ]]; then
  say "crash demo passed: kill -9 + resume completed with a valid log"
else
  say "demo passed"
fi
