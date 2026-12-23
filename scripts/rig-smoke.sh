#!/usr/bin/env bash
# Real-model smoke test against a reachable OpenAI-compatible endpoint.
#
#   ./scripts/rig-smoke.sh http://<rig-lan-ip>:8080 [executor] [reviewer] [builder]
#
# Creates a throwaway Go module and runs one real phase through the harness:
# Executor -> scope check -> go build/test -> detection -> adjudication ->
# derived verdict. Model IDs default to the first ID reported by /v1/models.
#
# This is a real-inference smoke, not the T1.17 corpus acceptance run.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ENDPOINT="${1:-}"
if [[ -z "$ENDPOINT" ]]; then
  echo "usage: $0 <base-url> [executor] [reviewer] [builder]" >&2
  exit 2
fi
ENDPOINT="${ENDPOINT%/}"
if [[ "$ENDPOINT" == */v1 ]]; then
  API="$ENDPOINT"
else
  API="$ENDPOINT/v1"
fi
WORK="$(mktemp -d "${TMPDIR:-/tmp}/tgate-rig-smoke.XXXXXX")"

export GOCACHE="${GOCACHE:-/tmp/tgate-gocache}"
export GOMODCACHE="${GOMODCACHE:-/tmp/tgate-modcache}"
export GOSUMDB=off

say() { printf '\n\033[1m== %s\033[0m\n' "$*"; }

say "probe $API/models"
MODELS_JSON="$WORK/models.json"
if ! curl -fsS -m 15 "$API/models" >"$MODELS_JSON"; then
  echo "cannot reach $API/models; check the address, binding and firewall" >&2
  exit 1
fi
IDS=()
while IFS= read -r id; do
  [[ -n "$id" ]] && IDS+=("$id")
done < <(tr '{' '\n' <"$MODELS_JSON" | sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
if [[ ${#IDS[@]} -eq 0 ]]; then
  echo "endpoint responded but reported no model IDs:" >&2
  cat "$MODELS_JSON" >&2
  exit 1
fi
EXECUTOR="${2:-${IDS[0]}}"
REVIEWER="${3:-${IDS[0]}}"
BUILDER="${4:-${REVIEWER}}"
printf 'models: %s\n  executor=%s\n  reviewer=%s\n  builder_b=%s\n' "${IDS[*]}" "$EXECUTOR" "$REVIEWER" "$BUILDER"

say "build tgate"
(cd "$ROOT" && go build -o "$WORK/tgate" .)

PROJ="$WORK/proj"
mkdir -p "$PROJ/tgate-output/plan"
cat >"$PROJ/go.mod" <<'EOF'
module rigsmoke

go 1.22
EOF
cat >"$PROJ/tgate-output/plan/sprint_1_phase_1.md" <<'EOF'
```tgate:plan
paths = ["main.go", "main_test.go"]
depends_on = []
exit_criteria = ["go build . succeeds", "go test . succeeds"]
```

Create `main.go` in package main with a small, real function and a matching
test. Keep it minimal: one exported function and one table-driven test that
calls it. The gates must pass.
EOF
cat >"$PROJ/10th-gate-project.md" <<'EOF'
tech_stack: Go
EOF

cat >"$PROJ/tgate.toml" <<EOF
[project]
root = "."
tech_stack = "Go"

[models]
executor = "$EXECUTOR"
reviewer = "$REVIEWER"
builder_b = "$BUILDER"

[review]
detection_temp_default = 0.4
detection_seed = 42
review_pending_grace = 0
fail_on = ["blocker", "major"]
max_findings = 10

[pipeline]
mode = "precise"
chunk_size_lines = 300
max_gate_attempts = 1

[gates]
compile = ["go", "build", "."]
test = ["go", "test", "."]

[llm]
endpoint = "$ENDPOINT"
structured_output = "auto"

[output]
dir = "./tgate-output"
EOF

say "run one real phase"
cd "$PROJ"
"$WORK/tgate" run -s 1

say "event log"
"$WORK/tgate" log -s 1 --limit 80

say "artifact"
ls -l main.go 2>/dev/null || true
go build . && echo "go build . OK"

say "result files"
echo "project: $PROJ"
echo "events:  $PROJ/tgate-output/sprint_1/events.jsonl"
