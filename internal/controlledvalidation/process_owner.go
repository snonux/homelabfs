package controlledvalidation

import (
	"encoding/binary"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/guestbridge"
	bolt "go.etcd.io/bbolt"
)

// The processes bucket maps a guest process (Credentials.Process) to the
// token of its advisory-lock owner, {session, generation, token}, which a
// DESCRIPTION_CLOSE or PROCESS_EXIT of that process releases.
//
// Lifetime (task jt4). An entry is created by the process's first
// DESCRIPTION_CLOSE or PROCESS_EXIT preparation and dropped in the same
// transaction that records the outcome of its own successful PROCESS_EXIT
// (dropExitedProcess). Before jt4 entries were never dropped, so the
// (MaxClaims+1)th distinct process to close or exit on a domain got NoSpace,
// and a refused PROCESS_EXIT blocks the guest mount. The rule follows the
// specs:
//   - Retained-9p-protocol.md and Retained-9p-controlled.md: after a
//     completed PROCESS_EXIT, DESCRIPTION_CLOSE "remains refused" because
//     "PROCESS_EXIT already released that process's locks", and a fresh
//     PROCESS_EXIT is refused too (an exited issuer only reaches FORGET or
//     DESCRIPTION_RELEASE, which carry no lock owner). The bridge enforces
//     this with its Exited marker, kept for the session and set from the
//     same protected result; on the private path the preparer rechecks it
//     under resultMu before calling processLockOwner. So no new plan ever
//     needs the exited process's owner again.
//   - A controlled lock owner never holds lock state: PlanControlled plans
//     no lock operation (TryLock, WaitLock, GetLock and Unlock are
//     Unsupported) and the guest sends no lock RPCs (et4 D12). Its release
//     only records the exit in fsservice.
//   - A replay of the exit, live or after a restart, reads its protected
//     plan, which names the token; it does not prepare again, and
//     ApplyControlled's recovery path repeats no lock effect.
//
// A freed token is reused: a new process takes the smallest token no live
// entry holds. While the exit is PENDING no other claim of the scope can
// plan (checkPendingStage), so no unapplied plan of the same session still
// names the token when it is freed. Reuse also keeps fsservice's per-owner
// exit records (bounded by its Locks limit, never pruned) from growing by
// one per exited process. MaxClaims now bounds the processes that have sent
// a DESCRIPTION_CLOSE or PROCESS_EXIT and not yet completed their exit, not
// a lifetime count.
// Entries of processes that never send PROCESS_EXIT (still alive when the
// session ends; a closing session refuses PROCESS_EXIT) are not dropped.

// processLockOwner is the advisory-lock owner a DESCRIPTION_CLOSE or
// PROCESS_EXIT releases: the session plus a per-process token, stable until
// the process's PROCESS_EXIT completes.
func (p *Provider) processLockOwner(b guestbridge.Binding, generation fsapi.UUID) (fsapi.LockOwner, error) {
	var token uint64
	err := p.updateOpen(func(tx *bolt.Tx) error {
		bucket := p.bucket(tx, "processes")
		key := []byte(b.Call.Credentials.Process)
		if raw := bucket.Get(key); raw != nil {
			if len(raw) != 8 {
				return fsapi.Stale
			}
			token = binary.BigEndian.Uint64(raw)
			return nil
		}
		var err error
		if token, err = p.freeProcessToken(bucket); err != nil {
			return err
		}
		var raw [8]byte
		binary.BigEndian.PutUint64(raw[:], token)
		return bucket.Put(key, raw[:])
	})
	if err != nil {
		return fsapi.LockOwner{}, err
	}
	session, err := fsapi.ParseUUID(b.Context.Session)
	if err != nil {
		return fsapi.LockOwner{}, err
	}
	return fsapi.LockOwner{Session: session, Generation: generation, Token: token}, nil
}

// freeProcessToken returns the smallest token in 1..MaxClaims that no entry
// holds, or NoSpace when MaxClaims entries are live. With n live entries one
// of 1..n+1 is free, so only those are tracked. A malformed entry is Stale.
func (p *Provider) freeProcessToken(bucket *bolt.Bucket) (uint64, error) {
	used := map[uint64]bool{}
	if err := bucket.ForEach(func(_, raw []byte) error {
		if len(raw) != 8 {
			return fsapi.Stale
		}
		used[binary.BigEndian.Uint64(raw)] = true
		return nil
	}); err != nil {
		return 0, err
	}
	if len(used) >= p.config.MaxClaims {
		return 0, fsapi.NoSpace
	}
	for token := uint64(1); ; token++ {
		if !used[token] {
			return token, nil
		}
	}
}

// dropExitedProcess drops the processes entry of b's process when b is that
// process's own PROCESS_EXIT and its outcome is OK, in the transaction that
// records the outcome. Only the entry still holding the plan's token is
// dropped, so a replay (the entry is already gone) changes nothing. A
// failed exit (a refused plan, a NoSpace) did not exit the process and keeps
// its entry.
func (p *Provider) dropExitedProcess(tx *bolt.Tx, b guestbridge.Binding, plan fsservice.ControlledPlan, out guestbridge.Outcome) error {
	if b.Call.Intent.Opcode != "PROCESS_EXIT" || plan.Command.Operation != fsapi.ProcessExit || out.Result.Code != fsapi.OK {
		return nil
	}
	bucket := p.bucket(tx, "processes")
	key := []byte(b.Call.Credentials.Process)
	raw := bucket.Get(key)
	if len(raw) != 8 || binary.BigEndian.Uint64(raw) != plan.Command.Lock.Owner.Token {
		return nil
	}
	return bucket.Delete(key)
}
