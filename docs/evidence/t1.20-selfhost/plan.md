# Sprint 1, Phase 1 — `tgate version --json`

```tgate:plan
paths = ["cmd/version.go", "cmd/version_test.go"]
modify = ["cmd/version.go", "cmd/version_test.go"]
create = []
depends_on = []
exit_criteria = [
  "tgate version --json prints a JSON object with a version field",
  "the existing tgate version output remains unchanged without --json",
  "go test ./cmd exits 0",
]
```

## Cross-reference notes

- `cmd/version.go` exists and matches the sprint's `modify` entry; it defines
  `newVersionCmd()` returning a cobra command that prints `tgate dev\n` to
  `cmd.OutOrStdout()`.
- `cmd/version_test.go` exists in the tree even though the sprint declares it
  under `create`. The existing file already contains `TestVersionCmd`, which
  asserts the subcommand exists and that plain output is exactly
  `"tgate dev\n"`. Treat the file as a modify-in-practice: keep the existing
  test intact and extend it (or add a new test function in the same file)
  rather than deleting it. The L0 preflight may flag `create` on an existing
  path; if so, the correct resolution is to keep the file and add the new
  test, which satisfies the sprint's intent.
- `cmd/root.go` wires `newVersionCmd()` into the root command; no change is
  needed there, and no other command may be touched.

## Implementation

### 1. `cmd/version.go` (modify)

Add a `--json` boolean flag to the version command:

- Declare `var jsonOut bool` (or a local captured by closure) and register
  `cmd.Flags().BoolVar(&jsonOut, "json", false, "print version as JSON")`
  inside the command definition (e.g. via `Flags()` on the returned command,
  or in `Run` before use — prefer registering on the command so `--help`
  shows it).
- In `Run`:
  - If `jsonOut` is true: print exactly `{"version":"tgate dev"}` followed by
    a newline to `cmd.OutOrStdout()`. Build it with
    `json.Marshal(map[string]string{"version": "tgate dev"})` (import
    `encoding/json`) and write the marshaled bytes plus `"\n"`, or use
    `fmt.Fprintf(cmd.OutOrStdout(), "{\"version\":\"%s\"}\n", "tgate dev")`.
    The key must be `version` and the value the same string the plain form
    prints without the `tgate ` prefix is NOT required — the sprint only
    requires a JSON object with a `version` field; using `"tgate dev"` as the
    value is the simplest consistent choice.
  - Otherwise: keep the existing behavior byte-identical —
    `fmt.Fprintln(cmd.OutOrStdout(), "tgate dev")`.

Do not change `Use`, `Short`, or any other command.

### 2. `cmd/version_test.go` (extend existing file)

Keep `TestVersionCmd` as-is (it already pins the plain output to
`"tgate dev\n"`). Add a new test, e.g. `TestVersionCmdJSON`:

- Build `root := NewRootCmd()`, set a `bytes.Buffer` via `root.SetOut(&buf)`.
- Run `root.SetArgs([]string{"version", "--json"})` and `root.Execute()`.
- Assert no error and that the output parses as JSON
  (`json.Unmarshal` into `map[string]string` or `map[string]any`).
- Assert the `version` field is present and non-empty.
- Optionally assert the exact bytes `{"version":"tgate dev"}\n` to pin the
  format.

Also add (or extend) a plain-path assertion that `tgate version` (no flag)
still yields exactly `"tgate dev\n"` — `TestVersionCmd` already does this;
keep it.

## Verification

- `go build ./...` compiles.
- `go test ./cmd` exits 0, covering both the plain and `--json` paths.
- `tgate version` prints `tgate dev` (unchanged); `tgate version --json`
  prints a JSON object with a `version` field.
