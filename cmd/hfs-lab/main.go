// Command hfs-lab orchestrates an explicitly approved disposable lab run.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"git.buetow.org/homelabfs/internal"
	"git.buetow.org/homelabfs/internal/labrunner"
	"git.buetow.org/homelabfs/internal/labrunner/canary"
	"git.buetow.org/homelabfs/internal/labrunner/powercycle"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "-version" {
		fmt.Println(internal.Version)
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	run := labrunner.CLI
	if len(os.Args) > 1 && (strings.HasPrefix(os.Args[1], "power-") || strings.HasPrefix(os.Args[1], "node-")) {
		run = powercycle.CLI
	} else if len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "canary-") {
		run = canary.CLI
	}
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "hfs-lab:", err)
		os.Exit(1)
	}
}
