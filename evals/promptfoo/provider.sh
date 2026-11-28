#!/usr/bin/env bash
# promptfoo exec provider: stdin is the case name, stdout is the JSON report
# from the real two-pass reviewer.
set -euo pipefail
case_name="$(cat | tr -d '\r\n')"
if [[ -z "$case_name" ]]; then
  echo "no case name on stdin" >&2
  exit 2
fi
exec go run . eval-review --case "$case_name" --json
