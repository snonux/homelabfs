package retain

import (
	"fmt"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// ReplicaState is an assigned replica's state during emergency mode.
type ReplicaState uint8

// Replica states. Offline and Barred replicas recover later from retained
// history; their obligations are what retention must protect.
const (
	Serving ReplicaState = iota + 1
	Offline
	Barred
)

// Replica is one assigned replica of a closure.
type Replica struct {
	Node  em.UUID
	State ReplicaState
}

// Unserved returns the offline and barred replicas: the ones every trim
// must find pinned in the verified archive (TrimRequest.Offline).
func Unserved(assigned []Replica) []em.UUID {
	var out []em.UUID
	for _, r := range assigned {
		if r.State == Offline || r.State == Barred {
			out = append(out, r.Node)
		}
	}
	return out
}

// CheckObligations requires one valid Obligation for every assigned replica
// whose histories name every closure volume. Obligations of replicas no
// longer assigned may remain (CheckCarry keeps them).
func CheckObligations(k em.ClosureKey, assigned []Replica, set []em.Obligation, minor uint16) error {
	if err := k.Validate(); err != nil {
		return err
	}
	byReplica := make(map[em.UUID]map[em.UUID]bool, len(set))
	for _, o := range set {
		if err := o.Validate(minor); err != nil {
			return fmt.Errorf("%w: %w", ErrObligation, err)
		}
		if _, dup := byReplica[o.Replica]; dup {
			return fmt.Errorf("%w: two obligations of replica %x", ErrObligation, o.Replica)
		}
		byReplica[o.Replica] = historyVolumes(o)
	}
	for _, r := range assigned {
		if r.State < Serving || r.State > Barred {
			return fmt.Errorf("%w: replica %x state %d", em.ErrValue, r.Node, r.State)
		}
		vols, ok := byReplica[r.Node]
		if !ok {
			return fmt.Errorf("%w: no obligation of assigned replica %x", ErrObligation, r.Node)
		}
		for _, v := range k.Volumes {
			if !vols[v] {
				return fmt.Errorf("%w: obligation of replica %x misses volume %x", ErrObligation, r.Node, v)
			}
		}
	}
	return nil
}

// CheckCarry requires that next keeps every replica of prev with at least
// the same history volumes: obligations persist across generation and
// configuration changes, and membership is never dropped to free space.
func CheckCarry(prev, next []em.Obligation) error {
	kept := make(map[em.UUID]map[em.UUID]bool, len(next))
	for _, o := range next {
		kept[o.Replica] = historyVolumes(o)
	}
	for _, o := range prev {
		vols, ok := kept[o.Replica]
		if !ok {
			return fmt.Errorf("%w: obligation of replica %x dropped", ErrObligation, o.Replica)
		}
		for v := range historyVolumes(o) {
			if !vols[v] {
				return fmt.Errorf("%w: volume %x of replica %x dropped", ErrObligation, v, o.Replica)
			}
		}
	}
	return nil
}

func historyVolumes(o em.Obligation) map[em.UUID]bool {
	out := make(map[em.UUID]bool, len(o.Histories)+len(o.Histories3))
	for _, h := range o.Histories {
		out[h.Volume] = true
	}
	for _, h := range o.Histories3 {
		out[h.Volume] = true
	}
	return out
}
