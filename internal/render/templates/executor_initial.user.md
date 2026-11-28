# Executor — initial phase task

Implement the following phase plan.

## Phase plan

{{.Plan}}

## Binding manifest

Declared paths:
{{range .Paths}}- {{.}}
{{end}}
Exit criteria:
{{range .ExitCriteria}}- {{.}}
{{end}}
Configured gate commands (the only external commands beyond the project
allowlist):
{{range .GateCommands}}- `{{.}}`
{{end}}

{{if .Resumed}}This run is a resume after an interruption. Inspect the tree
before writing: earlier chunks may be partially applied. Do not assume any
earlier tool call completed. Finish the phase, then stop.{{end}}
