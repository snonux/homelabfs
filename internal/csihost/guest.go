package csihost

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// The guest behind a Stage (tasks xb5 and cc5): which run of the VM process its boot is
// tied to, and the proof that this process is the export's NFS client.

var errLaunch = &csihostapi.Error{Code: csihostapi.CodeUnavailable, Reason: "guest-launch-unknown"}

// errClient can pass: a table entry that is old is new again after the guest's next call.
var errClient = &csihostapi.Error{Code: csihostapi.CodeUnavailable, Reason: "guest-not-client"}

// launchOf is the launch that boot is tied to. After guest_vm was changed, a tie to
// the VM named before does not count, exactly like a lost file.
func (b *Backend) launchOf(boot csirecord.ID) (launch string, known bool) {
	b.c.Boots.mu.Lock()
	launch, known = b.c.Boots.known[boot]
	b.c.Boots.mu.Unlock()
	return launch, known && b.c.Launches.Mine(launch)
}

// launchNow is the VM process of the caller's boot: the one that the boot is tied to, if
// that still runs, or the one that runs now. Only a step uses it.
func (b *Backend) launchNow(ctx context.Context, boot csirecord.ID) (launch string, tied bool, err error) {
	if launch, tied = b.launchOf(boot); !tied {
		if launch, err = b.c.Launches.Current(ctx); err != nil {
			return "", false, fmt.Errorf("%w: %w", errLaunch, err)
		}
		return launch, false, nil
	}
	over, err := b.c.Launches.Ended(ctx, launch)
	if err != nil {
		return "", true, fmt.Errorf("%w: %w", errLaunch, err)
	}
	if over {
		return "", true, csirecord.ErrOtherBoot
	}
	return launch, true, nil
}

// prove names the VM process of the request's boot, with the proof that it is the NFS
// client. Every Stage needs it, also for a boot that is tied already. It changes nothing.
//
// The proof can take seconds, so it runs outside the Backend's step: an end of the guest,
// a lost claim and an Unstage do not wait for it. What it says is of a moment before the
// step that uses it, and enterBoot checks there that the process is still the same.
func (b *Backend) prove(ctx context.Context, r csirecord.StageRequest) (launch string, err error) {
	select {
	case b.proving <- struct{}{}:
	default:
		return "", csirecord.ErrBusy
	}
	defer func() { <-b.proving }()
	defer b.contain(&err)
	if err := b.step(func() (err error) {
		if err := errors.Join(b.mine(r.Volume, r.View), b.ready()); err != nil {
			return err
		}
		launch, _, err = b.launchNow(ctx, r.Boot)
		return err
	}); err != nil {
		return "", err
	}
	if err := b.c.Launches.Client(ctx, launch); err != nil {
		return "", fmt.Errorf("%w: %w", errClient, err)
	}
	return launch, nil
}

// enterBoot ties the caller's boot to the VM process that was proved, before anything is
// recorded for it. If another one runs by now, nothing is tied. A call that waited while
// the VM restarted, before the proof, is tied to the later process: it then blocks longer
// than needed, never less.
func (b *Backend) enterBoot(ctx context.Context, boot csirecord.ID, proved string) error {
	if b.c.Launches == nil {
		return nil
	}
	launch, tied, err := b.launchNow(ctx, boot)
	if err != nil {
		return err
	}
	if launch != proved {
		return fmt.Errorf("%w: the VM process changed after its proof", csirecord.ErrOtherBoot)
	}
	if tied {
		return nil
	}
	stage, _ := b.current()
	// Durable before the stage is: after a restart the record of a boot that nobody
	// knows would block for good.
	if err := b.c.Boots.put(ctx, boot, launch, stage.Boot); err != nil {
		return fmt.Errorf("%w: %w", errLaunch, err)
	}
	return nil
}

// noteGuest logs why a Stage was refused for its guest, once for each new reason, and once
// that a proof is back. The guest gets only the label, and Status says ready meanwhile.
func (b *Backend) noteGuest(ctx context.Context, boot csirecord.ID, proved string, err error) {
	text := ""
	switch {
	case ctx.Err() != nil:
		return // the caller left or the daemon stops: that says nothing about the guest
	case errors.Is(err, errClient) || errors.Is(err, errLaunch):
		text = err.Error()
	case proved == "":
		return // refused before anybody looked at the guest
	}
	b.mu.Lock()
	last := b.guestRefused
	b.guestRefused = text
	b.mu.Unlock()
	switch {
	case text == last:
	case text != "":
		b.c.Log.Warn("a Stage is refused: the guest behind it is not proved; the reason is logged again when it changes", "volume", b.c.Volume.String(), "view", b.c.View, "boot", boot.String(), "error", text)
	default:
		b.c.Log.Info("the guest behind a Stage is proved again", "volume", b.c.Volume.String(), "view", b.c.View, "boot", boot.String())
	}
}

// GuestRefused reports that the last Stage whose guest was looked at was refused for it.
func (b *Backend) GuestRefused() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.guestRefused != ""
}
