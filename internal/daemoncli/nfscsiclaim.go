package daemoncli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/csihost"
)

// provisionHook serves csi-claim-provision from the publication backend (yb5).
func provisionHook(b *csihost.Backend) func(*admin.Config) {
	return func(c *admin.Config) {
		c.ProvisionClaim = func(ctx context.Context) (admin.CSIClaim, error) {
			claim, created, err := b.Provision(ctx)
			if errors.Is(err, csihost.ErrUncertain) {
				err = errors.Join(admin.ErrUncertain, err)
			}
			if err != nil {
				return admin.CSIClaim{}, err
			}
			state := admin.CSIClaimExists
			if created {
				state = admin.CSIClaimCreated
			}
			return admin.CSIClaim{State: state, Worker: claim.Worker, Stage: claim.Stage, Highest: claim.Highest, Unproven: len(claim.Unproven)}, nil
		}
	}
}

// runNFSCSIClaim asks the running daemon to make the first claim of its volume. It
// writes to no claim store itself: only the daemon knows whether its records
// already show a stage.
func runNFSCSIClaim(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("nfs-csi-claim", flag.ContinueOnError)
	f.SetOutput(stderr)
	name := f.String("config", "", "private version 1 JSON configuration file")
	confirm := f.String("confirm", "", "the statement that no host has ever staged the volume; without it the command says what to write")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *name == "" || f.NArg() != 0 {
		return errors.New("nfs-csi-claim requires --config FILE and no positional arguments")
	}
	c, err := loadStatusConfig(ctx, *name)
	if err != nil {
		return err
	}
	if c.NFSCSI == "" {
		return errors.New("nfs-csi-claim requires nfs_csi")
	}
	if want := admin.CSIClaimConfirmation(c.VolumeID); *confirm != want {
		return fmt.Errorf("nfs-csi-claim refuses without --confirm %q: write it only if no host has ever staged this volume; a claim that was lost must not be made again. "+
			"This checks only this host's records. It cannot see: a stage or a serving export on another host; a claim that was deleted, or lost when etcd was wiped or restored; records of this host that were made anew or rolled back. Check every host first", want)
	}
	if err := checkNode(c); err != nil {
		return err
	}
	// The generation binds the request to the daemon that answers now.
	response, err := admin.Call(ctx, socketPath(c), admin.Request{Version: 1, Operation: "status"})
	if err != nil {
		return err
	}
	if response.Status == nil || response.Status.NodeID != c.NodeID || len(response.Status.Volumes) != 1 || response.Status.Volumes[0].VolumeID != c.VolumeID {
		return errors.New("admin status target mismatch")
	}
	claim, err := admin.CallCSIClaim(ctx, socketPath(c), admin.CSIClaimRequest{Confirm: *confirm, ExpectedNode: c.NodeID, ExpectedVolume: c.VolumeID, ExpectedGeneration: response.Status.Volumes[0].Generation})
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(claim)
}
