//go:build !unix

package main

import (
	"fmt"
	"os"

	"draarl/internal/hotreload"
)

func runMaster(_ cliOptions) int {
	fmt.Fprintln(os.Stderr, "draarl-master requires Linux/Unix socket FD handoff")
	return hotreload.ExitError
}
