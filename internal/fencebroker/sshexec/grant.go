package sshexec

import (
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fencebroker/grantrun"
)

// grant lets a fenced guest start once more, only with -apply and an approval. Without both it shows which guest needs one. It starts nothing.
func (c cli) grant(ctx context.Context, args []string) error {
	var store, copied, approval string
	var apply bool
	if err := parse("grant", args, func(f *flag.FlagSet) {
		f.StringVar(&store, "store", "", "")
		f.StringVar(&copied, "copy", "", "")
		f.StringVar(&approval, "approval", "", "")
		f.BoolVar(&apply, "apply", false, "")
	}); err != nil {
		return err
	}
	if store == "" || copied == "" || apply != (approval != "") {
		return errors.New(usage)
	}
	if err := namesNone(args); err != nil {
		return err
	}
	read := func() (fencebroker.Reader, error) { return c.read(store, copied) }
	start := fmt.Sprintf("hfs-fence launch -store %s -copy %s", store, copied)
	if !apply {
		s, err := read()
		if err != nil {
			return err
		}
		return grantrun.Show(c.out, s, start)
	}
	raw, err := c.file(approval)
	if err != nil {
		return err
	}
	return grantrun.Run{Out: c.out, Clock: c.clock, Synchronized: c.synced, Read: read, Approval: raw, Start: start,
		Open: func() (brokerend.Store, error) { return c.open(store, copied) },
		Key:  func() (ed25519.PrivateKey, error) { return c.key(store) },
	}.Do(ctx)
}
