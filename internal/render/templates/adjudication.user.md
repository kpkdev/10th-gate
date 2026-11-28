# Reviewer — adjudication pass (task)

## Phase plan

{{.Plan}}

## Gate results

{{.GateResults}}

## Candidate findings

{{range .Candidates}}- {{.ID}} [{{.Severity}}/{{.Confidence}}] {{.Location}} — {{.Claim}}
  Evidence: {{.Evidence}}
{{end}}

## Changed source

{{.Source}}

Verify every candidate against the code. Return a JSON object with
"areas_reviewed" and "findings" (the confirmed finding list). Do not return a
confirmation-status object; this is adjudication, not the fix confirmation pass.

{{if .Protocol}}{{.Protocol}}{{end}}
