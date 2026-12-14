// fog drives a fog server without its web UI: see internal/fogcli and
// docs/admin-contract.md.
package main

import (
	"os"

	"gitea.lan/matthew/fog/internal/fogcli"
)

func main() {
	os.Exit(fogcli.Run(os.Args[1:], fogcli.Env{Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv}))
}
