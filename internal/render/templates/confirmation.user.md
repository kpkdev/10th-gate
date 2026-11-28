# Reviewer — confirmation re-review task

## Prior findings

{{range .Findings}}- {{.ID}} [{{.Severity}}/{{.Confidence}}] {{.Location}} — {{.Claim}}
  Evidence: {{.Evidence}}
{{end}}

## Fix plan that was applied

{{.FixPlan}}

## Gate results after the fix

{{.GateResults}}

## Current source

{{.Source}}

Return one confirmation per prior finding ID, plus any new findings caused by
the patch.

{{if .Protocol}}{{.Protocol}}{{end}}
