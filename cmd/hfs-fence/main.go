// Command hfs-fence enrols the disposable lab guests for native-vm-stop-v1
// and runs the isolated fence exercise (docs/lab/Fence-exercise.md). It is an
// operator tool; the daemon does not use it.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"git.buetow.org/homelabfs/internal/fencebroker/sshexec"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := sshexec.CLI(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "hfs-fence:", err)
		os.Exit(1)
	}
}
