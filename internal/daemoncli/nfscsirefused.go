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

// endRefusedHook serves csi-refused-end from the publication backend (task fc5).
func endRefusedHook(b *csihost.Backend) func(*admin.Config) {
	return func(c *admin.Config) {
		c.EndRefused = func(ctx context.Context, stage uint64, alone bool) error {
			err := b.EndRefused(ctx, stage, alone)
			if errors.Is(err, csihost.ErrEndUncertain) {
				err = errors.Join(admin.ErrUncertain, err)
			}
			return err
		}
	}
}

// runNFSCSIEndRefused asks the running daemon to end the stage that got IO because of its
// claim. It writes nothing itself: only the daemon may change its records and claim.
func runNFSCSIEndRefused(ctx context.Context, args []string, output, stderr io.Writer) error {
	f := flag.NewFlagSet("nfs-csi-end-refused", flag.ContinueOnError)
	f.SetOutput(stderr)
	name := f.String("config", "", "private version 1 JSON configuration file")
	stage := f.Uint64("stage", 0, "the stage that got IO because of its claim, as the log names it")
	confirm := f.String("confirm", "", "the statement that the stage is unmounted; without it the command says what to write")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *name == "" || *stage == 0 || f.NArg() != 0 {
		return errors.New("nfs-csi-end-refused requires --config FILE, --stage N and no positional arguments")
	}
	c, err := withSockets(loadStatusConfig(ctx, *name))
	if err != nil {
		return err
	}
	if c.NFSCSI == "" {
		return errors.New("nfs-csi-end-refused requires nfs_csi")
	}
	unmounted, alone := admin.CSIRefusedConfirmation(c.VolumeID, *stage, false), admin.CSIRefusedConfirmation(c.VolumeID, *stage, true)
	if *confirm != unmounted && *confirm != alone {
		return fmt.Errorf("nfs-csi-end-refused refuses without --confirm %q: write it only if no mount of the volume is left in this host's guest, in no pod either; this host cannot see that. "+
			"If the claim names the stage again, or is older than the stage, it is a copy that does not show who has the volume now, and this host can stage again afterwards. Then it needs --confirm %q: look at every other host first, because if one has a stage, two will write; a host whose guest rebooted or stopped with a stage counts as having one", unmounted, alone)
	}
	if err := checkNode(c); err != nil {
		return err
	}
	generation, err := volumeGeneration(ctx, c)
	if err != nil {
		return err
	}
	ended, err := admin.CallCSIRefusedEnd(ctx, socketPath(c), admin.CSIRefusedRequest{Stage: *stage, Confirm: *confirm, ExpectedNode: c.NodeID, ExpectedVolume: c.VolumeID, ExpectedGeneration: generation})
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(ended)
}

// volumeGeneration binds a request to the daemon that answers now.
func volumeGeneration(ctx context.Context, c Config) (string, error) {
	response, err := admin.Call(ctx, socketPath(c), admin.Request{Version: 1, Operation: "status"})
	if err != nil {
		return "", err
	}
	if response.Status == nil || response.Status.NodeID != c.NodeID || len(response.Status.Volumes) != 1 || response.Status.Volumes[0].VolumeID != c.VolumeID {
		return "", errors.New("admin status target mismatch")
	}
	return response.Status.Volumes[0].Generation, nil
}
