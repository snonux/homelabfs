package sshexec

import (
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"reflect"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/grantrun"
)

// downHere asks the installed helper of this host, as the launch guard does before a start. The helper takes its lock itself.
func downHere(ctx context.Context, t codec.EnrolledTarget) error {
	return isDown(ctx, &Client{run: localHelper{path: installedHelper, digest: HelperSHA256()}, helper: HelperSHA256()}, t)
}

func isDown(ctx context.Context, c *Client, t codec.EnrolledTarget) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := launchHost{client: c}.Look(t.Name)
	f.Target.Node, f.Target.Cluster = t.Node, t.Cluster // the host knows neither
	switch {
	case err != nil:
		return err
	case !reflect.DeepEqual(f.Target, t):
		return fmt.Errorf("%w: UUID, configuration, datasets or disks of %s are not the enrolled ones", ErrTarget, t.Name)
	case !f.Stopped || f.PID != "" || len(f.Others) != 0 || f.Context:
		return fmt.Errorf("%w: %s is not down: Stopped %v, bhyve %q, processes that name it %v, vmm context %v", ErrTarget, t.Name, f.Stopped, f.PID, f.Others, f.Context)
	}
	return nil
}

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
	return grantrun.Run{Out: c.out, Clock: c.clock, Synchronized: c.synced, Read: read, Approval: raw, Start: start, Down: c.down,
		Open: func() (brokerend.Store, error) { return c.open(store, copied) },
		Key:  func() (ed25519.PrivateKey, error) { return c.key(store) },
	}.Do(ctx)
}
