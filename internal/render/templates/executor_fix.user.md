# Executor — fix task

Fix cycle attempt {{.Attempt}}. Apply the following adjudicated fix plan to
the source tree. Finding IDs are the handoff contract; every patch must
correspond to a finding or to the gate failure described below.

## Fix plan

{{.FixPlan}}

## Findings being fixed

{{range .Findings}}- {{.ID}} [{{.Severity}}/{{.Confidence}}] {{.Location}} — {{.Claim}}
  Evidence: {{.Evidence}}
{{end}}

## Binding manifest

Declared paths:
{{range .Paths}}- {{.}}
{{end}}
Exit criteria:
{{range .ExitCriteria}}- {{.}}
{{end}}
Configured gate commands:
{{range .GateCommands}}- `{{.}}`
{{end}}
