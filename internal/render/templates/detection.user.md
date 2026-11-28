# Reviewer — detection pass (task)

## Phase plan

{{.Plan}}

## Binding manifest

Declared paths:
{{range .Paths}}- {{.}}
{{end}}
Exit criteria:
{{range .ExitCriteria}}- {{.}}
{{end}}

## Gate results

{{.GateResults}}

## Plan requirement traceability

{{.Requirements}}

## Changed source

{{.Source}}

Find candidate defects in this source. Check the exit criteria and their
code/test evidence. Verify each finding against the files with the read tools
before reporting it. Attest the areas you reviewed, including test adequacy.

{{if .Protocol}}{{.Protocol}}{{end}}
