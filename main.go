// Command tgate is the CLI entry point of The 10th Gate sprint harness:
// "You shall not pass unless you compile."
//
// The scaffold implements the v0.0 contract surface (config, state log,
// findings, enforced tools, gates, manifest preflight, CLI) and refuses to
// pretend anything else works: unwired subsystems return explicit errors.
package main

import "tgate/cmd"

func main() {
	cmd.Execute()
}
