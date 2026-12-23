package csihost

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/nfsfront"
)

// Launches tells the runs of the guest's VM process apart, from the host's own
// observation. A launch is named by what no other process can have, for example
// host boot, process ID and start time, in at most 256 printable ASCII characters. The
// name outlives the daemon (Boots). Both methods look now: a remembered answer could
// end the stage of a guest that runs.
type Launches interface {
	// Mine reports that launch is one of the VM that is observed now. Another VM's
	// says nothing about this guest: a boot that is tied to it counts as unknown.
	Mine(launch string) bool
	// Current names the VM process that runs now. No running process is an error.
	Current(ctx context.Context) (string, error)
	// Ended reports that the host saw that process end. Any doubt is an error.
	Ended(ctx context.Context, launch string) (bool, error)
	// Client proves that this launch, which runs now, is the export's NFS client: what
	// the client's address sends comes out of that process. nil is a proof for this
	// moment. Anything missing, old or ambiguous is an error.
	Client(ctx context.Context, launch string) error
}

var errLaunch = &csihostapi.Error{Code: csihostapi.CodeUnavailable, Reason: "guest-launch-unknown"}

// errClient can pass: a table entry that is old is new again after the guest's next call.
var errClient = &csihostapi.Error{Code: csihostapi.CodeUnavailable, Reason: "guest-not-client"}

// warnUnproven is the number of unproven stages in the claim from which each further
// end of a guest is logged as a warning: at csirecord.MaxUnproven this worker cannot
// stage the volume any more, and nothing removes an entry.
const warnUnproven = 96

// maxBoots bounds the remembered guest boots; the caller can invent any number.
const maxBoots = 64

// launchOf is the launch that boot is tied to. After guest_vm was changed, a tie to
// the VM named before does not count, exactly like a lost file.
func (b *Backend) launchOf(boot csirecord.ID) (launch string, known bool) {
	launch, known = b.c.Boots.known[boot]
	return launch, known && b.c.Launches.Mine(launch)
}

// enterBoot ties the caller's boot to the VM process that runs now, before
// anything is recorded for it. A call that waited while the VM restarted is tied
// to the later process: it then blocks longer than needed, never less.
//
// Every Stage needs the proof that this process is the NFS client, also for a boot that
// is tied already. Without it nothing changes: no tie, no record, and no end.
func (b *Backend) enterBoot(ctx context.Context, boot csirecord.ID) error {
	if b.c.Launches == nil {
		return nil
	}
	launch, known := b.launchOf(boot)
	if known {
		over, err := b.c.Launches.Ended(ctx, launch)
		if err != nil {
			return errors.Join(errLaunch, err)
		}
		if over {
			return csirecord.ErrOtherBoot
		}
	} else {
		var err error
		if launch, err = b.c.Launches.Current(ctx); err != nil {
			return errors.Join(errLaunch, err)
		}
	}
	if err := b.c.Launches.Client(ctx, launch); err != nil {
		return errors.Join(errClient, err)
	}
	if known {
		return nil
	}
	stage, _ := b.current()
	// Durable before the stage is: after a restart the record of a boot that nobody
	// knows would block for good.
	if err := b.c.Boots.put(ctx, boot, launch, stage.Boot); err != nil {
		return errors.Join(errLaunch, err)
	}
	return nil
}

// endBoot ends the current stage if its guest's VM process has ended. over
// reports that it has, whether or not the end is complete yet.
func (b *Backend) endBoot(ctx context.Context) (over bool, err error) {
	stage, ok := b.current()
	if !ok {
		return false, nil
	}
	// An end that is recorded as "rebooted" is finished without another look: the host
	// saw the process end before that was written, and the boot can be unknown by now.
	// An "abandoned" stage was never returned to a guest or served, so nothing is mounted
	// and whether the guest still runs does not matter. For "unmounted" only the look
	// tells that the guest is gone.
	if b.c.Launches == nil && stage.End != csirecord.Rebooted {
		return false, nil // the guest's own Unstage finishes it
	}
	if stage.End != csirecord.Rebooted && stage.End != csirecord.Abandoned {
		launch, known := b.launchOf(stage.Boot)
		if !known {
			return false, nil
		}
		if over, err = b.c.Launches.Ended(ctx, launch); err != nil {
			return false, errors.Join(errLaunch, err)
		}
		if !over {
			return false, nil
		}
	}
	installed, _, _, _ := b.view()
	ref := csirecord.StageRef{Volume: stage.Volume, View: stage.View, Boot: stage.Boot, Stage: stage.Generation}
	err = b.c.Records.EndBoot(ctx, ref, installed, b.revokeAll)
	if errors.Is(err, csirecord.ErrEnding) {
		// The old boot's umount was proved and recorded: finish that instead.
		err = b.c.Records.Unstage(ctx, ref, installed, b.revokeAll)
	}
	b.ended()
	if err == nil {
		b.warnUnproven(ctx)
	}
	return true, err
}

// warnUnproven tells the operator in time that this worker loses the volume.
func (b *Backend) warnUnproven(ctx context.Context) {
	r, err := csirecord.ReadClaim(ctx, b.c.Claims, b.c.Volume)
	if n := len(r.Claim.Unproven); err == nil && n >= warnUnproven {
		b.c.Log.Warn("the claim collects stages without a proven end; at the limit no worker can stage this volume and no tool helps: move its data to a new volume before", "volume", b.c.Volume.String(), "unproven", n, "limit", csirecord.MaxUnproven)
	}
}

// settle brings the export and the records together: after a start, after the
// export was withdrawn, and when the guest's VM process ended.
func (b *Backend) settle(ctx context.Context) error {
	if _, adopted, _, _ := b.view(); adopted {
		_, err := b.endBoot(ctx)
		// The dead guest's own late Unstage can end the stage before its listener is back.
		if _, staged := b.current(); err == nil && !staged && b.c.Authority.ListenerLost() {
			return b.revokeAll(ctx)
		}
		return err
	}
	if err := b.readopt(ctx); err != nil {
		return err
	}
	// Before the stage counts as adopted: if the guest's process cannot be looked
	// at, the next pass must start here again, not take the stage as settled.
	over, err := b.endBoot(ctx)
	if err != nil && !over {
		return err
	}
	b.next(true)
	stage, staged := b.current()
	if !staged || stage.State != csirecord.Staged {
		b.c.Gate.set(nfsfront.ClaimRefused)
		return err
	}
	if over {
		return err
	}
	if err := b.serve(); err != nil {
		return err
	}
	b.c.Log.Info("CSI stage readopted; the export serves", "volume", b.c.Volume.String(), "view", b.c.View, "stage", stage.Generation, "epoch", b.epoch())
	return nil
}

// readopt closes the export and puts the stage, if there is one, under the
// installed authority, which reads its claim.
func (b *Backend) readopt(ctx context.Context) error {
	// Nothing of an earlier epoch may be left before the next one is granted.
	if err := b.c.Authority.Revoke(ctx); err != nil {
		return &csihostapi.Error{Code: csihostapi.CodeUnavailable, Reason: "export-not-closed"}
	}
	b.next(false)
	if _, staged := b.current(); !staged {
		return nil
	}
	if b.gotIO() {
		// Not even a claim that names the stage again brings it back: another worker
		// may have written since. So the claim is not read (review 1 of yb5, B1, B2).
		b.c.Gate.set(nfsfront.ClaimRefused)
		return fmt.Errorf("%w: the stage got IO and is not served again by this daemon; a restart serves it if the claim names it: check every other host first", csirecord.ErrClaimMismatch)
	}
	installed, _, _, _ := b.view()
	err := b.c.Records.Readopt(ctx, b.c.Volume, installed)
	if err != nil {
		state, _ := b.withheld(err)
		b.c.Gate.set(state)
	}
	return err
}

func (b *Backend) epoch() uint64 { installed, _, _, _ := b.view(); return installed.Epoch }

// Run settles until ctx ends, now and every Config.Retry. It returns after the
// step it is in. The export answers JUKEBOX until the first step that worked.
func (b *Backend) Run(ctx context.Context) {
	tick := time.NewTicker(b.c.Retry)
	defer tick.Stop()
	last := ""
	for ctx.Err() == nil {
		err := b.step(func() error { return b.settle(ctx) })
		if !errors.Is(err, csirecord.ErrBusy) && ctx.Err() == nil {
			text := ""
			if err != nil {
				text = err.Error()
			}
			if text != last && text != "" {
				b.c.Log.Warn("CSI stage not settled yet; trying again", "volume", b.c.Volume.String(), "view", b.c.View, "error", text)
			}
			last = text
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}
