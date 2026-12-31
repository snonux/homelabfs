package sshexec

import (
	"context"
	"encoding/hex"
	"fmt"
	"reflect"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Executor is the fencebroker.Executor of native-vm-stop-v1 over SSH. It
// acts only on the exact targets and launches of one guarded Enrolment.
type Executor struct {
	client    *Client
	clock     fencebroker.Clock
	enrolment Enrolment
}

var _ fencebroker.Executor = (*Executor)(nil)

// New refuses an invalid enrolment, one without a proven launch guard, and
// one made against another host key than the SSH path pins. The enrolled guard
// is only a claim here: the host compares it with its own on every call.
func New(ssh SSH, clock fencebroker.Clock, e Enrolment) (*Executor, error) {
	if err := ssh.validate(); err != nil {
		return nil, err
	}
	key, err := ssh.HostKeySHA256()
	if err != nil {
		return nil, err
	}
	if key != e.HostKeySHA256 {
		return nil, fmt.Errorf("%w: enrolled host key differs from the pinned one", ErrConfig)
	}
	return newExecutor(NewClient(ssh), clock, e)
}

func newExecutor(c *Client, clock fencebroker.Clock, e Enrolment) (*Executor, error) {
	if clock == nil {
		return nil, fmt.Errorf("%w: no clock", ErrConfig)
	}
	if err := e.Validate(); err != nil {
		return nil, err
	}
	if slices.ContainsFunc(e.Guests, func(g Guest) bool { return g.LaunchGuard == noGuard }) {
		return nil, ErrUnguarded
	}
	return &Executor{client: c, clock: clock, enrolment: e}, nil
}

// guest returns the enrolled guest only if the call names it exactly: every
// enrolled identity of the target and the launch.
func (x *Executor) guest(c fencebroker.Call) (Guest, error) {
	for _, g := range x.enrolment.Guests {
		t, l, err := g.codec()
		if err != nil {
			return Guest{}, err
		}
		if t.Name == c.Target.Name && reflect.DeepEqual(t, c.Target) && l == c.Launch {
			return g, nil
		}
	}
	return Guest{}, fmt.Errorf("%w: %q is not an enrolled launch", ErrTarget, c.Target.Name)
}

// Arm starts supervision of every enrolled launch. It must succeed while the
// guests run, before any stop: an exit nobody supervised is never proven.
func (x *Executor) Arm(ctx context.Context) error {
	for _, g := range x.enrolment.Guests {
		if err := x.client.arm(ctx, fencebroker.RPCBudget, g); err != nil {
			return err
		}
	}
	return nil
}

// ArmLaunch is Arm for the one launch that a call names. A launch that has ended is an error.
func (x *Executor) ArmLaunch(ctx context.Context, c fencebroker.Call) error {
	g, err := x.guest(c)
	if err != nil {
		return err
	}
	return x.client.arm(ctx, x.left(c), g)
}

// left is the time that a call may take: also after a clock that went back never more than
// the bound of one call.
func (x *Executor) left(c fencebroker.Call) time.Duration {
	return min(c.Deadline.Sub(x.clock.Now()), fencebroker.RPCBudget)
}

// Stop implements fencebroker.Executor.
func (x *Executor) Stop(ctx context.Context, c fencebroker.Call) error {
	g, err := x.guest(c)
	if err != nil {
		return err
	}
	return x.client.stop(ctx, x.left(c), g, c.Request, c.Attempt)
}

// Observe implements fencebroker.Executor. An error or any flag that is not
// set leaves the operation without positive completion.
func (x *Executor) Observe(ctx context.Context, c fencebroker.Call) (fencebroker.Observation, error) {
	g, err := x.guest(c)
	if err != nil {
		return fencebroker.Observation{}, err
	}
	o, err := x.client.observe(ctx, x.left(c), g)
	if err != nil {
		return fencebroker.Observation{}, err
	}
	boot, err := hexUUID(g.Boot)
	if err != nil {
		return fencebroker.Observation{}, err
	}
	return fencebroker.Observation{Launch: c.Launch, Exited: o.Exited, NoDomain: o.NoDomain, NoReplacement: o.NoReplacement,
		Continuous: o.Continuous, HostBoot: boot, Stopped: o.Stopped}, nil
}

var _ fencebroker.Looker = (*Executor)(nil)

// Look implements fencebroker.Looker with the helper's read-only inspect. The enrolled launch does not count: it is of the boot of the
// enrolment, and who runs now is the question. A guest whose identities changed since, or that the helper refuses to
// describe, as beside Rocky, is an error.
func (x *Executor) Look(ctx context.Context, t codec.EnrolledTarget, deadline time.Time) (s fencebroker.Standing, err error) {
	i := slices.IndexFunc(x.enrolment.Guests, func(g Guest) bool { return g.Name == t.Name })
	if i < 0 {
		return s, fmt.Errorf("%w: %q is not enrolled", ErrTarget, t.Name)
	}
	r, err := x.client.call(ctx, x.left(fencebroker.Call{Deadline: deadline}), "inspect", t.Name)
	if err != nil {
		return s, err
	}
	g, err := inspected(r, t.Name)
	if err != nil {
		return s, err
	}
	shown, err := g.shown()
	if err != nil {
		return s, err
	}
	if shown.Node, shown.Cluster = t.Node, t.Cluster; !reflect.DeepEqual(shown, t) { // the host knows neither
		return s, fmt.Errorf("%w: UUID, configuration, datasets or disks of %s are not the enrolled ones", ErrTarget, t.Name)
	}
	permit, err := r.flag("permit")
	if err != nil {
		return s, err
	}
	closed, err := r.flag("closed")
	if err != nil {
		return s, err
	}
	inKernel, err := r.flag("context")
	if err != nil {
		return s, err
	}
	boot, err := hexUUID(g.Boot)
	return fencebroker.Standing{HostBoot: boot, NoPermit: !permit, Closed: closed && g.LaunchGuard == x.enrolment.Guests[i].LaunchGuard,
		NoProcess: g.PID == "Stopped" && len(r["process"]) == 0, NoContext: !inKernel}, err
}

// codec returns the guest's allowlist entry and launch.
func (g Guest) codec() (codec.EnrolledTarget, codec.NodeLaunch, error) {
	var l codec.NodeLaunch
	t, err := g.shown()
	if err != nil {
		return t, l, err
	}
	for _, f := range []struct {
		s    string
		into *record.UUID
	}{{g.Node, &t.Node}, {g.Cluster, &t.Cluster}, {g.Node, &l.Node}, {g.Incarnation, &l.Incarnation}, {g.Launch, &l.Launch}} {
		u, err := parseUUID(f.s)
		if err != nil {
			return t, l, err
		}
		*f.into = u
	}
	return t, l, nil
}

// shown is the part of the allowlist entry that the host itself shows.
func (g Guest) shown() (codec.EnrolledTarget, error) {
	t := codec.EnrolledTarget{Name: g.Name, ConfigPath: g.ConfigPath, Datasets: g.Datasets}
	var err error
	if t.VM, err = parseUUID(g.VM); err != nil {
		return t, err
	}
	if t.ConfigSHA256, err = parseHash(g.ConfigSHA256); err != nil {
		return t, err
	}
	for _, d := range g.Disks {
		sum, err := parseHash(d)
		if err != nil {
			return t, err
		}
		t.Disks = append(t.Disks, sum)
	}
	return t, nil
}

func parseHash(s string) (h record.Hash, err error) {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != len(h) || hex.EncodeToString(b) != s {
		return h, fmt.Errorf("%w: digest %q", ErrConfig, s)
	}
	copy(h[:], b)
	return h, nil
}
