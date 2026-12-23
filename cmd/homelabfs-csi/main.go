//go:build linux

// Command homelabfs-csi is the CSI driver for disposable canary volumes. It is
// not in use (docs/spec/CSI-deployment.md).
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"git.buetow.org/homelabfs/internal/csicommand"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := csicommand.Run(ctx, os.Args[1:], os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "homelabfs-csi:", err)
		os.Exit(1)
	}
}
