package fencebroker

import (
	"crypto/sha256"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// End is what proves that a launch of a guest is over.
type End uint8

const (
	// EndNone: nothing does, and PastLaunch.Why says why not.
	EndNone End = iota
	// EndStop: a stop of it is COMPLETED.
	EndStop
	// EndLaterStart: the launch guard started the guest in another launch since, in the present boot of the host.
	EndLaterStart
	// EndHostBoot: the host started again since. Only a cold start takes that.
	EndHostBoot
)

// PastLaunch is what the records say of one launch of a guest that was started or stopped.
type PastLaunch struct {
	Launch codec.NodeLaunch
	Audit  uint64 // the record of its last start by the guard, zero if there is none
	Starts int    // how many there are: nothing proves the run before the last one over
	Boot   record.UUID
	End    End
	Next   uint64 // the record of the later start, and its launch
	By     codec.NodeLaunch
	Why    error
}

// Launches gives the launches of vm that the records name, in the order of their first record, for whoever only looks. It holds each against what a broker holds a
// question against (Broker.RecordedStop), so the two cannot differ. But the inventory, the host, the views, the plan and an open operation are not
// looked at: the broker can still refuse. kernel is that of the broker (Config.Kernel). Nil leaves it open: then it is that of the newest start in s.
func Launches(s Reader, vm record.UUID, kernel func() (Kernel, error)) ([]PastLaunch, error) {
	v, err := checkVM(s, vm)
	if err != nil {
		return nil, err
	}
	raw, err := s.Get(AllowlistPath)
	if err != nil {
		return nil, err
	}
	allow, err := codec.DecodeAllowlist(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: allowlist: %w", ErrCorrupt, err)
	}
	if kernel == nil {
		var now Kernel
		for _, a := range v.audits {
			if a.Event.isStart() {
				now = a.Start.Kernel
			}
		}
		kernel = func() (Kernel, error) { return now, nil }
	}
	p := prover{store: s, key: allow.AttestationKey[:], allow: sha256.Sum256(raw)}
	out := v.launches(vm)
	for i := range out {
		if err := out[i].ends(v, p, vm, kernel); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// launches are those that were started, and those that were only revoked.
func (v vmRecords) launches(vm record.UUID) (out []PastLaunch) {
	at := map[codec.NodeLaunch]int{}
	of := func(l codec.NodeLaunch) *PastLaunch {
		i, ok := at[l]
		if !ok {
			i, at[l] = len(out), len(out)
			out = append(out, PastLaunch{Launch: l})
		}
		return &out[i]
	}
	started := map[codec.NodeLaunch]bool{}
	for _, a := range v.audits {
		if a.Event.isStart() && a.VM == vm {
			started[a.Start.Launch] = true
		}
	}
	for _, r := range v.guard.Revoked { // without a start they are older than the guard that records one
		if !started[r.Launch] {
			of(r.Launch)
		}
	}
	for _, a := range v.audits {
		if a.Event.isStart() && a.VM == vm {
			l := of(a.Start.Launch)
			l.Audit, l.Boot = a.Sequence, a.Start.Kernel.Boot
			l.Starts++
		}
	}
	return out
}

// ends fills in what proves the end, in the order of Broker.endBy. An error is one of the store, and not of this launch.
func (l *PastLaunch) ends(v vmRecords, p prover, vm record.UUID, kernel func() (Kernel, error)) error {
	t := codec.Target{VM: vm, Launch: l.Launch}
	op, err := p.completedStop(v, t)
	if err == nil {
		if a, ok := v.incidentAfter(op); ok {
			l.Why = fmt.Errorf("%w: audit %d records one after its stop: %q", ErrIncident, a.Sequence, a.Detail)
			return nil
		}
		l.End = EndStop
		return nil
	}
	switch {
	case errors.Is(err, ErrIncident), errors.Is(err, ErrCorrupt):
		l.Why = err
		return nil
	case !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrHistory) && !errors.Is(err, ErrTarget):
		return err
	}
	end, other := v.succession(codec.StopQuestion{Target: t, HostBoot: true, LaterStart: true}, kernel)
	switch {
	case other != nil && l.Audit == 0:
		l.Why = err
	case other != nil:
		l.Why = other
	case end.Next != 0:
		l.End, l.Next, l.By = EndLaterStart, end.Next, end.By
	default:
		l.End = EndHostBoot
	}
	return nil
}
