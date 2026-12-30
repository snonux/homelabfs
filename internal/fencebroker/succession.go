package fencebroker

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// The route host-boot-succession (docs/spec/Takeover/04-rc14-rc15-rc04-accept-loss.md, "The host boot route as built"): no guest lives on
// when its host starts again. So a launch that the guard started in one boot of this machine is over in every other boot of it.

// RecordStart says yes to the start of launch l of vm as PermitLaunch does, and records it with the machine and its
// boot. Only nil permits the start, and it means that the record is durable. If the guest then does not start, the record says
// too much, which costs nothing: a launch that never ran is over as well.
//
// A launch belongs to one boot of one machine. In another one its identities are refused for good, also those of a grant that
// still stands: else a store that was put back to before the second start would call a guest that runs over.
func RecordStart(s Store, vm record.UUID, l codec.NodeLaunch, k Kernel) error {
	if !k.valid() {
		return fmt.Errorf("%w: the machine or its boot is not known", ErrConfig)
	}
	if err := PermitLaunch(s, vm, l); err != nil {
		return err
	}
	audits, err := readAudits(s)
	if err != nil {
		return err
	}
	mine := Start{Launch: l, Kernel: k}
	for _, a := range audits {
		if a.shares(l) && (a.VM != vm || a.Start != mine) {
			return fmt.Errorf("%w: launch %v shares an identity with a start in another boot, machine or launch (audit %d): draw new ones, and have them granted if the guest was fenced",
				ErrInhibited, l.Launch, a.Sequence)
		}
	}
	return appendAudit(s, AuditRecord{Event: EventStarted, VM: vm, Start: mine})
}

// RecordStart is the function of that name for a caller inside the broker process.
func (b *Broker) RecordStart(vm record.UUID, l codec.NodeLaunch) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	k, err := b.kernel()
	if err != nil {
		return err
	}
	return b.met(vm, RecordStart(b.cfg.Store, vm, l, k))
}

// kernel asks the running kernel. A broker that was given another boot is not on the machine that it was made for.
func (b *Broker) kernel() (Kernel, error) {
	if b.cfg.Kernel == nil {
		return Kernel{}, fmt.Errorf("%w: this broker does not ask the kernel for its boot", ErrConfig)
	}
	k, err := b.cfg.Kernel()
	switch {
	case err != nil:
		return Kernel{}, fmt.Errorf("%w: the kernel does not say which boot this is: %w", ErrConfig, err)
	case !k.valid() || k.Boot != b.cfg.HostBoot:
		return Kernel{}, fmt.Errorf("%w: the kernel says boot %v, and the broker was started for boot %v", ErrConfig, k.Boot, b.cfg.HostBoot)
	}
	return k, nil
}

// shares reports whether a is a start of l or of one that has an identity of it.
func (a AuditRecord) shares(l codec.NodeLaunch) bool {
	return a.Event == EventStarted && (a.Start.Launch.Launch == l.Launch || a.Start.Launch.Incarnation == l.Incarnation)
}

// startOf returns the last recorded start of t. ErrNotFound: the guard recorded none, as every guard from before this record.
func (v vmRecords) startOf(t codec.Target) (last AuditRecord, err error) {
	for _, a := range v.audits {
		if !a.shares(t.Launch) {
			continue
		}
		if a.VM != t.VM || a.Start.Launch != t.Launch || last.Event != 0 && a.Start != last.Start {
			return AuditRecord{}, fmt.Errorf("%w: audit %d records a start that shares an identity with launch %v and is another one", ErrHistory, a.Sequence, t.Launch.Launch)
		}
		last = a
	}
	if last.Event == 0 {
		return last, fmt.Errorf("%w: no start of launch %v is recorded, so nobody knows in which boot of the host it ran", ErrNotFound, t.Launch.Launch)
	}
	return last, nil
}

// succession proves that t is over because this machine started again since. ErrNotFound is the word that it can still run, or
// that nothing is known; every other error is something that a person has to see to.
func (b *Broker) succession(v vmRecords, t codec.Target) (out codec.Succession, err error) {
	if b.cfg.Kernel == nil {
		return out, fmt.Errorf("%w: this broker does not ask the kernel for its boot", ErrNotFound)
	}
	a, err := v.startOf(t)
	if err != nil {
		return out, err
	}
	now, err := b.kernel()
	if err != nil {
		return out, err
	}
	ran := a.Start.Kernel
	if ran.Host != now.Host {
		return out, fmt.Errorf("%w: launch %v was started on another machine than this one, whose boots say nothing about it", ErrHistory, t.Launch.Launch)
	}
	if ran.Boot == now.Boot {
		return out, fmt.Errorf("%w: launch %v was started in the present boot of the host", ErrNotFound, t.Launch.Launch)
	}
	if i := slices.IndexFunc(v.audits[a.Sequence:], func(x AuditRecord) bool { return x.VM == t.VM && x.Event == EventIncident }); i >= 0 {
		x := v.audits[a.Sequence:][i]
		return out, fmt.Errorf("%w: audit %d records one after the start of launch %v: %s", ErrIncident, x.Sequence, t.Launch.Launch, x.Detail)
	}
	return codec.Succession{Host: ran.Host, Ran: ran.Boot, Now: now.Boot, Started: a.Sequence}, nil
}

// checkNewest requires that the inventory looked at the guest in the launch that was started last. An older look can miss a view
// that lives in the present launch, and the node would not hear of that launch. It returns that start.
func (v vmRecords) checkNewest(vm record.UUID, present []codec.GuestViews) (newest Start, err error) {
	for _, a := range slices.Backward(v.audits) {
		if a.Event != EventStarted || a.VM != vm {
			continue
		}
		if !slices.ContainsFunc(present, func(g codec.GuestViews) bool { return g.Target == codec.Target{VM: vm, Launch: a.Start.Launch} }) {
			return a.Start, fmt.Errorf("%w: the present inventory did not look at VM %v in launch %v, which was started last: look anew", ErrCollateral, vm, a.Start.Launch.Launch)
		}
		return a.Start, nil
	}
	return newest, fmt.Errorf("%w: no start of VM %v is recorded", ErrHistory, vm)
}

// checkGone asks the host now whether the guest can be here with no record of it: by a permit that a power cut left, or by a
// configuration that somebody opened. Such a guest runs under the launch of its last guarded start, and that one would be called over.
// A guest that is there is right only if ours: the guard started it last, and in the present boot.
func (b *Broker) checkGone(ctx context.Context, vm record.UUID, ours bool) error {
	host, ok := b.cfg.Executor.(Looker)
	if !ok {
		return fmt.Errorf("%w: this host cannot be asked how a guest stands", ErrStanding)
	}
	target, _ := b.enrolled(vm)
	asked := b.cfg.Clock.Now()
	deadline := asked.Add(RPCBudget)
	s, err := host.Look(ctx, target, deadline)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrStanding, target.Name, err)
	}
	now := b.cfg.Clock.Now()
	switch {
	case now.After(deadline) || now.Before(asked):
		err = errors.New("the answer came after its time, or the clock went back")
	case s.HostBoot != b.cfg.HostBoot:
		err = fmt.Errorf("the answer is of boot %v of a host, and the broker was started for boot %v", s.HostBoot, b.cfg.HostBoot)
	case !s.NoPermit:
		err = errors.New("a permit of the launch guard is there, with which anybody can start it")
	case !s.Closed:
		err = errors.New("its configuration is not closed, so anybody can start it")
	case !ours && (!s.NoProcess || !s.NoContext):
		err = errors.New("it is there, by a process or a vmm context, and no start of it is recorded in this boot: somebody went round the launch guard")
	}
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrStanding, target.Name, err)
	}
	return nil
}

// endBy fills the part of s that says how the launch ended, and returns what the inventory has to be held against. A
// recorded stop comes first. For a question that takes it a restart of the host comes next, also where a stop is recorded that proves
// nothing: a grant came before its end was seen, or it was under another allowlist.
func (b *Broker) endBy(ctx context.Context, v vmRecords, s *codec.RecordedStop) (looked func([]codec.GuestViews) error, err error) {
	t := s.Question.Target
	op, err := b.recordedEnd(v, t)
	if err == nil {
		s.Guard, s.Proof, s.Requested = v.binding(), op.state.Attestation, op.req.Views
		return func(present []codec.GuestViews) error { return v.checkLookedAt(op, present) }, nil
	}
	if !s.Question.HostBoot || errors.Is(err, ErrIncident) || errors.Is(err, ErrCorrupt) {
		return nil, err
	}
	end, other := b.succession(v, t)
	switch {
	case errors.Is(other, ErrNotFound):
		return nil, fmt.Errorf("%w; and no restart of the host: %v", err, other)
	case other != nil:
		return nil, fmt.Errorf("%w; and no recorded stop: %v", other, err)
	}
	if s.Succession = end; v.exists {
		s.Guard = v.binding()
	}
	return func(present []codec.GuestViews) error {
		newest, err := v.checkNewest(t.VM, present)
		if err != nil {
			return err
		}
		return b.checkGone(ctx, t.VM, newest.Kernel == Kernel{Host: end.Host, Boot: end.Now})
	}, nil
}
