// Command hfs-smoke-adapter is the deployment adapter of the Stage 2 smoke runner.
// It is started by hfs-smoke-driver with one request on stdin. So far it
// answers preflight and L01 by reading, and refuses every other operation
// (docs/Live-smoke-runner.md, slices A1 and A2).
package main

import (
	"fmt"
	"os"

	"git.buetow.org/homelabfs/internal"
	"git.buetow.org/homelabfs/internal/smokeadapter"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "-version" {
		fmt.Println(internal.Version)
		return
	}
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: hfs-smoke-adapter < request, or -version")
		os.Exit(20)
	}
	if err := smokeadapter.Serve(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(20)
	}
}
