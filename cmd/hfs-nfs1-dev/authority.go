package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/nfsfront"
)

// revokeWait bounds one revocation from outside. Revoke itself resets the
// connections after its drain limit (nfsfront.DefaultDrainLimit), so it
// normally reports closed well before this.
const revokeWait = 30 * time.Second

// signalAuthority returns an authority serving epoch 1 and the channel of
// SIGUSR1 (revoke) and SIGUSR2 (grant the next epoch) requests. It exists
// for the NFS4 kernel-client script (tools/lab/nfs4-authority.sh) only.
func signalAuthority() (*nfsfront.Authority, chan os.Signal, func(), error) {
	a := nfsfront.NewAuthority()
	if err := a.Grant(1); err != nil {
		return nil, nil, nil, err
	}
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGUSR1, syscall.SIGUSR2)
	return a, sigs, func() { signal.Stop(sigs) }, nil
}

// authorityLoop applies each request and prints one JSON line about it:
// {"authority":"revoked","epoch":N,"closed":true} after a revocation, or
// {"authority":"serving","epoch":N} after a grant. It ends with ctx.
func authorityLoop(ctx context.Context, a *nfsfront.Authority, sigs <-chan os.Signal, out io.Writer) {
	enc := json.NewEncoder(out)
	for {
		var sig os.Signal
		select {
		case <-ctx.Done():
			return
		case sig = <-sigs:
		}
		line := map[string]any{}
		switch sig {
		case syscall.SIGUSR1:
			rctx, cancel := context.WithTimeout(ctx, revokeWait)
			err := a.Revoke(rctx)
			cancel()
			line["authority"], line["closed"] = "revoked", err == nil
			if err != nil {
				line["error"] = err.Error()
			}
		case syscall.SIGUSR2:
			epoch, _ := a.Serving()
			line["authority"] = "serving"
			if err := a.Grant(epoch + 1); err != nil {
				line["authority"], line["error"] = "refused", err.Error()
			}
		default:
			continue
		}
		epoch, serving := a.Serving()
		line["epoch"], line["serving"] = epoch, serving
		_ = enc.Encode(line)
	}
}
