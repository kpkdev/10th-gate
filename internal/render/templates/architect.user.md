# Architect — sprint {{.Sprint}} of {{.Total}}

## Spec

{{.Spec}}

## Tech stack

{{.TechStack}}

## Prior sprint files

{{range .PriorPlans}}{{.}}

{{else}}(none — this is the first sprint)
{{end}}

## Gotchas that must shape this sprint

{{.Gotchas}}

Write the file to `{{.TargetPath}}` with the write tool. The manifest must
make this sprint independently executable: paths, create/modify classification,
dependencies, and exit criteria. Do not plan work that depends on a later
sprint.
