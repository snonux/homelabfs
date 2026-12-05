package controlledvalidation

import (
	"encoding/json"

	"git.buetow.org/homelabfs/internal/guestbridge"
	bolt "go.etcd.io/bbolt"
)

// Exited credential recycling, provider side (task rt4). The bridge snapshot
// keeps an exited process's credential rows only while an unretired claim
// or earmark still carries that process's credentials, or a live PATH or
// DESCRIPTION grant is bound to them (guestbridge.PruneExitedCredentials
// gives the rule and its spec basis). Only the provider knows which numbers are unretired, so the
// rows are dropped here, in the Retire transaction that advances a floor
// (pruneRetiredSnapshot), where the protected snapshot changes exactly once.

// busyProcesses lists the processes that still have an unretired claim entry
// or earmark in any family, given that claim's family is being retired
// through floor in this transaction (its principal is written afterwards).
// Retired numbers are still present until recycleRetired, so retirement is
// read from the floors, never from presence. Both the current and the
// original binding of an entry count.
func (p *Provider) busyProcesses(tx *bolt.Tx, claim guestbridge.Claim, floor uint64) (map[string]bool, error) {
	floors := map[string]uint64{string(principalKey(claim)): floor}
	retired := func(c guestbridge.Claim) (bool, error) {
		key := string(principalKey(c))
		if f, ok := floors[key]; ok {
			return c.Number <= f, nil
		}
		ps, err := p.principal(tx, c)
		floors[key] = ps.Floor
		return c.Number <= ps.Floor, err
	}
	busy := map[string]bool{}
	err := p.bucket(tx, "claims").ForEach(func(_, raw []byte) error {
		var e entry
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		if done, err := retired(e.Claim); err != nil || done {
			return err
		}
		busy[e.Binding.Call.Credentials.Process] = true
		if e.Original != nil {
			busy[e.Original.Call.Credentials.Process] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return busy, p.busyEarmarks(tx, retired, busy)
}

// busyEarmarks adds the processes of unretired earmarks to busy.
func (p *Provider) busyEarmarks(tx *bolt.Tx, retired func(guestbridge.Claim) (bool, error), busy map[string]bool) error {
	return p.bucket(tx, "earmarks").ForEach(func(_, raw []byte) error {
		var e Earmark
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		n := e.Number
		done, err := retired(guestbridge.Claim{Realm: n.Realm, Subject: n.Subject, Anchor: n.Anchor, Nonce: n.Nonce, Number: n.Number})
		if err != nil || done {
			return err
		}
		busy[e.Credentials.Process] = true
		return nil
	})
}

// pruneSnapshot applies the grant tombstone prune and the exited credential
// prune to snapshot and reports whether either removed anything.
func (p *Provider) pruneSnapshot(tx *bolt.Tx, scope guestbridge.Context, claim guestbridge.Claim, floor uint64, snapshot json.RawMessage) (json.RawMessage, bool, error) {
	retired := guestbridge.ClaimNumber{Realm: claim.Realm, Subject: claim.Subject, Anchor: claim.Anchor, Nonce: claim.Nonce, Number: floor}
	updated, grants, err := guestbridge.PruneRetiredGrants(scope, snapshot, retired)
	if err != nil {
		return nil, false, nil
	}
	busy, err := p.busyProcesses(tx, claim, floor)
	if err != nil {
		return nil, false, err
	}
	updated, credentials, err := guestbridge.PruneExitedCredentials(scope, updated, func(process string) bool { return busy[process] })
	if err != nil {
		return nil, false, nil
	}
	return updated, grants+credentials > 0, nil
}
