//go:build unix

// Command hfs-mount-ops does file operations for a test, on two mounts of one disposable volume:
// one JSON line in, one out (txconformance.ServeMounts). It runs on the client machine of
// TestTransactionSuiteThreeVMs and never mounts anything.
package main

import (
	"fmt"
	"os"

	"git.buetow.org/homelabfs/internal/txconformance"
)

func main() {
	if len(os.Args) != 4 || os.Args[1] != "--disposable-validation" {
		fmt.Fprintln(os.Stderr, "usage: hfs-mount-ops --disposable-validation MOUNT-1 MOUNT-2")
		os.Exit(2)
	}
	if err := txconformance.ServeMounts(&txconformance.Folders{Roots: [2]string{os.Args[2], os.Args[3]}}, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "hfs-mount-ops:", err)
		os.Exit(1)
	}
}
