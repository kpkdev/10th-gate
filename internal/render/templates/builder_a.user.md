# Builder A — phase plan for sprint {{.Sprint}}, phase {{.Phase}}

## Sprint file

{{.SprintPlan}}

## Current source context

{{.Source}}

## Gotchas

{{.Gotchas}}

Write the phase plan to `{{.TargetPath}}` and the gap report to
`{{.GapPath}}`. Use the source context above; do not re-read the whole module.
Stop exploring and write both files. Read tools disappear after turn 3.

The phase plan must be implementable in one pass: concrete paths, create vs
modify, and exit criteria that the configured gates can check. The gap report
must attest what you cross-referenced, even when no gaps exist.
