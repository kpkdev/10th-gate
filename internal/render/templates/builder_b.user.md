# Builder B — fix-plan task (attempt {{.Attempt}})

Write the fix plan to `{{.ArtifactPath}}` with the write tool.

## Phase plan

{{.Plan}}

## Adjudicated findings

{{range .Findings}}- {{.ID}} [{{.Severity}}/{{.Confidence}}] {{.Location}} — {{.Claim}}
  Evidence: {{.Evidence}}
{{end}}

## Gate results

{{.GateResults}}

For each finding ID: state the fix, then give exact before/after snippets
(the `old` text must occur exactly once in the file). If the plan needs a
path outside the manifest, call it out explicitly.
