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
// host boot, process ID and start time. Both methods look now: a remembered
// answer could end the stage of a guest that runs.
type Launches interface {
	// Current names the VM process that runs now. No running process is an error.
	Current(ctx context.Context) (string, error)
	// Ended reports that the host saw that process end. Any doubt is an error.
	Ended(ctx context.Context, launch string) (bool, error)
}

var errLaunch = &csihostapi.Error{Code: csihostapi.CodeUnavailable, Reason: "guest-launch-unknown"}

// maxBoots bounds the remembered guest boots; the caller can invent any number.
const maxBoots = 64

// enterBoot ties the caller's boot to the VM process that runs now, before
// anything is recorded for it. A call that waited while the VM restarted is tied
// to the later process: it then blocks longer than needed, never less.
func (b *Backend) enterBoot(ctx context.Context, boot csirecord.ID) error {
	if b.c.Launches == nil {
		return nil
	}
	launch, known := b.boots[boot]
	if known {
		over, err := b.c.Launches.Ended(ctx, launch)
		if err != nil {
			return errors.Join(errLaunch, err)
		}
		if over {
			return csirecord.ErrOtherBoot
		}
		return nil
	}
	launch, err := b.c.Launches.Current(ctx)
	if err != nil {
		return errors.Join(errLaunch, err)
	}
	stage, staged := b.current()
	for old := range b.boots {
		if len(b.boots) < maxBoots {
			break
		}
		if !staged || old != stage.Boot {
			delete(b.boots, old)
		}
	}
	b.boots[boot] = launch
	return nil
}

// endBoot ends the current stage if its guest's VM process has ended. over
// reports that it has, whether or not the end is complete yet.
func (b *Backend) endBoot(ctx context.Context) (over bool, err error) {
	stage, ok := b.current()
	launch, known := b.boots[stage.Boot]
	if !ok || !known || b.c.Launches == nil {
		return false, nil
	}
	if over, err = b.c.Launches.Ended(ctx, launch); err != nil {
		return false, errors.Join(errLaunch, err)
	}
	if !over {
		return false, nil
	}
	installed, _, _, _ := b.view()
	ref := csirecord.StageRef{Volume: stage.Volume, View: stage.View, Boot: stage.Boot, Stage: stage.Generation}
	err = b.c.Records.EndBoot(ctx, ref, installed, b.revoke)
	if errors.Is(err, csirecord.ErrEnding) {
		// The old boot's umount was proved and recorded: finish that instead.
		err = b.c.Records.Unstage(ctx, ref, installed, b.revoke)
	}
	b.ended()
	return true, err
}

// settle brings the export and the records together: after a start, after the
// export was withdrawn, and when the guest's VM process ended.
func (b *Backend) settle(ctx context.Context) error {
	if _, adopted, _, _ := b.view(); adopted {
		_, err := b.endBoot(ctx)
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
	if !staged || stage.State != csirecord.Staged || b.c.RefuseAll {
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
	cur, staged := b.current()
	if !staged {
		return nil
	}
	if b.refused(cur) {
		// Not even a claim that names the stage again brings it back: another worker
		// may have written since. So the claim is not read (review 1 of yb5, B1, B2).
		if err := b.withhold(ctx, cur, nfsfront.ClaimRefused); err != nil {
			return errors.Join(csirecord.ErrClaimMismatch, err)
		}
		return fmt.Errorf("%w: %w: stage %d got IO because of its claim and is never served again; once the guest has unmounted, homelabfs nfs-csi-end-refused ends it", csirecord.ErrClaimMismatch, csirecord.ErrRefused, cur.Generation)
	}
	installed, _, _, _ := b.view()
	err := b.c.Records.Readopt(ctx, b.c.Volume, installed)
	if err != nil {
		state, _ := claimState(err)
		err = errors.Join(err, b.withhold(ctx, cur, state))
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
