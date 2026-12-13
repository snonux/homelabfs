package controlledvalidation

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
	bolt "go.etcd.io/bbolt"
	bolterrors "go.etcd.io/bbolt/errors"
)

// Exited credential recycling, provider side (task rt4). The bridge snapshot
// keeps an exited process's credential rows only while an unretired claim
// or earmark still carries that process's credentials, a live PATH or
// DESCRIPTION grant is bound to them (guestbridge.PruneExitedCredentials
// gives the rule and its spec basis), or the process still has view state
// (viewBusy, task tv4). Only the provider knows which numbers are unretired,
// so the rows are dropped here, in the Retire transaction that advances a floor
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

// ViewProcesses is the optional Admission seam (the view controller) that
// lists the processes with view state in scope: an unretired view ticket,
// which every active lease implies, or an open reservation (task tv4).
type ViewProcesses interface {
	ViewProcesses(ctx context.Context, scope guestbridge.Context) (map[string]bool, error)
}

// viewBusy reports whether a process still has view state in scope (tv4).
//
// The guest sends VIEW_RELEASE, VIEW_RETIRE, DIRTY_FREEZE, VIEW_QUERY and
// VIEW_CANCEL with the credentials of the process that issued the lease or
// ticket, from its cleanup worker, so they can arrive after that process's
// PROCESS_EXIT, and it sends the claim RETIRE before the VIEW_RETIREs. The
// bridge admits those operations of an exited process only against its
// retained row. A holder with no grant of its own (an inherited descriptor,
// a page-fault lease) had nothing else that kept the row: the RETIRE of its
// exit dropped it, the view operations got Stale, the lease stayed active
// and its tickets were never retired. So view state keeps the rows, and the
// first RETIRE after the last view ticket retired drops them.
//
// The controller is asked at most once, and only when a process is not busy
// otherwise, i.e. for an exited process that would be recycled. It reads its
// committed ledger without a lock, so asking inside the retirement
// transaction cannot deadlock. If it cannot answer, every process counts as
// busy: pruning only reclaims space and the next RETIRE tries again. Without
// a controller (no views) nothing is busy.
//
// An exited process cannot gain view state it does not already have: the
// bridge refuses its VIEW_ACQUIRE, VIEW_RENEW and DIRTY_RESERVE, and the
// other operations need an existing ticket, lease or reservation. So a
// process that is not listed here stays unlisted.
func (p *Provider) viewBusy(ctx context.Context, scope guestbridge.Context) func(string) bool {
	var asked, failed bool
	var busy map[string]bool
	return func(process string) bool {
		if !asked {
			asked = true
			if views, ok := p.currentAdmission().(ViewProcesses); ok && !nilValue(views) {
				var err error
				busy, err = views.ViewProcesses(ctx, scope)
				// Any error counts as "cannot answer", including the
				// Permission of a closed controller that is still bound:
				// then every exited process is busy and nothing is pruned
				// for as long as that controller stays bound. That is
				// fail-safe and accepted (task nx4): rows are only kept
				// longer, never wrongly dropped, and pruning resumes at
				// the first RETIRE after a live controller is bound.
				failed = err != nil
			}
		}
		return failed || busy[process]
	}
}

// ExitedProcesses returns the processes of scope whose PROCESS_EXIT the
// bridge applied: the Exited markers of the protected bridge snapshot (task
// vv4, docs/design/vv4-family-retirement.md 3.3). The view controller reads
// them to retire the ticket families of exited processes: a read, not a
// push from the bridge, so no write ever spans the two ledgers.
//
// version is the <session>/version value protectSnapshot stores beside the
// snapshot (0 without a snapshot, and then nothing has exited). known is the
// version of the caller's cached set: when it equals version (and is not 0)
// exited is nil and nothing is decoded, so the controller pays one key read
// per use (review note N4). Otherwise only the Exited field is decoded (Q7).
// The marker set only grows (guestbridge credential_recycle.go: "the exited
// marker is never removed"; protectSnapshot merges it, mergeExited), so a
// cached set is never wrong, only possibly short.
//
// It reads the committed snapshot in a bbolt read transaction and takes no
// provider lock, so the view controller may call it while it holds its own
// mutex, also while another goroutine holds a provider write transaction.
// It does not call Facts.Check: it reads only protected bytes, and the
// controller has checked its facts in ExchangeView. Unavailable once closed,
// Permission for another scope, Stale for undecodable bytes.
func (p *Provider) ExitedProcesses(ctx context.Context, scope guestbridge.Context, known uint64) (exited map[string]bool, version uint64, err error) {
	if p.closed.Load() {
		return nil, 0, fsapi.Unavailable
	}
	if scope != p.config.Authorization.Enrollment.Scope {
		return nil, 0, fsapi.Permission
	}
	err = p.db.View(func(tx *bolt.Tx) error {
		bucket := p.bucket(tx, "bridge")
		if raw := bucket.Get([]byte(scope.Session + "/version")); raw != nil {
			if len(raw) != 8 {
				return fsapi.Stale
			}
			version = binary.BigEndian.Uint64(raw)
		}
		if version != 0 && version == known {
			return nil
		}
		exited, err = decodeExited(bucket.Get([]byte(scope.Session)))
		return err
	})
	if errors.Is(err, bolterrors.ErrDatabaseNotOpen) {
		return nil, 0, fsapi.Unavailable
	}
	if err != nil {
		return nil, 0, err
	}
	return exited, version, nil
}

// decodeExited decodes only the Exited markers of a protected bridge
// snapshot; no snapshot means no exited process.
func decodeExited(snapshot []byte) (map[string]bool, error) {
	exited := map[string]bool{}
	if snapshot == nil {
		return exited, nil
	}
	var markers struct{ Exited map[string]uint64 }
	if json.Unmarshal(snapshot, &markers) != nil {
		return nil, fsapi.Stale
	}
	for process := range markers.Exited {
		exited[process] = true
	}
	return exited, nil
}

// pruneSnapshot applies the grant tombstone prune and the exited credential
// prune to snapshot and reports whether either removed anything. A process
// keeps its rows while busyProcesses or viewBusy names it.
func (p *Provider) pruneSnapshot(ctx context.Context, tx *bolt.Tx, scope guestbridge.Context, claim guestbridge.Claim, floor uint64, snapshot json.RawMessage) (json.RawMessage, bool, error) {
	retired := guestbridge.ClaimNumber{Realm: claim.Realm, Subject: claim.Subject, Anchor: claim.Anchor, Nonce: claim.Nonce, Number: floor}
	updated, grants, err := guestbridge.PruneRetiredGrants(scope, snapshot, retired)
	if err != nil {
		return nil, false, nil
	}
	busy, err := p.busyProcesses(tx, claim, floor)
	if err != nil {
		return nil, false, err
	}
	views := p.viewBusy(ctx, scope)
	updated, credentials, err := guestbridge.PruneExitedCredentials(scope, updated, func(process string) bool { return busy[process] || views(process) })
	if err != nil {
		return nil, false, nil
	}
	return updated, grants+credentials > 0, nil
}
