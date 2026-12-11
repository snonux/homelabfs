package controlledvalidation

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/guestbridge"
	"git.buetow.org/homelabfs/internal/journal/record"
	bolt "go.etcd.io/bbolt"
)

func (p *Provider) bucket(tx *bolt.Tx, name string) *bolt.Bucket {
	return tx.Bucket([]byte(ledgerVersion)).Bucket([]byte(name))
}

func (p *Provider) principal(tx *bolt.Tx, c guestbridge.Claim) (principal, error) {
	var ps principal
	raw := p.bucket(tx, "principals").Get(principalKey(c))
	if raw == nil {
		return ps, nil
	}
	err := json.Unmarshal(raw, &ps)
	return ps, err
}

func (p *Provider) putPrincipal(tx *bolt.Tx, c guestbridge.Claim, ps principal) error {
	return put(p.bucket(tx, "principals"), principalKey(c), ps)
}

func (p *Provider) load(tx *bolt.Tx, c guestbridge.Claim) (entry, bool, error) {
	var e entry
	raw := p.bucket(tx, "claims").Get(claimKey(c))
	if raw == nil {
		return e, false, nil
	}
	err := json.Unmarshal(raw, &e)
	if err == nil && e.Plan != nil && len(e.Plan.MutationEncoding) > 0 {
		var decoded record.Record
		decoded, err = record.Decode(e.Plan.MutationEncoding)
		if err == nil {
			mutation, ok := decoded.Payload.(record.Mutation)
			if !ok {
				err = fsapi.Stale
			} else {
				e.Plan.Mutation = &mutation
			}
		}
	}
	if err == nil && e.Version != ledgerVersion {
		err = fsapi.Stale
	}
	if err == nil && e.PlannedOutcome != nil && e.Plan != nil && e.Plan.TooLarge {
		e.PlannedOutcome.DelegatedError = fsservice.ErrDelegatedFileTooLarge
	}
	if err == nil && e.Outcome != nil && e.Plan != nil && e.Plan.TooLarge {
		e.Outcome.DelegatedError = fsservice.ErrDelegatedFileTooLarge
	}
	return e, true, err
}

func (p *Provider) update(b guestbridge.Binding, change func(*entry) error) error {
	return p.updateOpen(func(tx *bolt.Tx) error {
		e, ok, err := p.load(tx, b.Call.Claim)
		if err != nil {
			return err
		}
		if !ok || !sameExact(e.Binding, b) {
			return fsapi.Stale
		}
		if err = change(&e); err != nil {
			return err
		}
		return p.putClaim(tx, claimKey(e.Claim), e)
	})
}

func (p *Provider) fail(name string) error {
	if p.config.Failpoint != nil {
		return p.config.Failpoint(name)
	}
	return nil
}

func put(b *bolt.Bucket, k []byte, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return b.Put(k, raw)
}

func state(e entry) guestbridge.ClaimState {
	status := e.Status
	if status == "DECLINED" {
		status = "INDETERMINATE"
	}
	return guestbridge.ClaimState{Status: status, Binding: e.Binding, Result: bytes.Clone(e.Result)}
}

func principalKey(c guestbridge.Claim) []byte {
	raw, _ := json.Marshal([]string{c.Realm, c.Subject, c.Anchor, c.Nonce})
	return raw
}

func claimKey(c guestbridge.Claim) []byte {
	key := principalKey(c)
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], c.Number)
	return append(key, n[:]...)
}

func sameBinding(a, b guestbridge.Binding) bool {
	return a.Context == b.Context && bytes.Equal(a.Canonical, b.Canonical)
}

func sameExact(a, b guestbridge.Binding) bool {
	if !sameBinding(a, b) || a.Operation != b.Operation || a.Allocation != b.Allocation {
		return false
	}
	raw, err := canonicalCall(b.Call)
	return err == nil && bytes.Equal(raw, a.Canonical)
}

func hash(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }

func canonicalCall(call guestbridge.Call) ([]byte, error) { return canonicalJSON(call) }
func canonicalJSON(value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var v any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err = decoder.Decode(&v); err != nil {
		return nil, err
	}
	var canonical bytes.Buffer
	encoder := json.NewEncoder(&canonical)
	encoder.SetEscapeHTML(false)
	err = encoder.Encode(v)
	raw = bytes.TrimSuffix(canonical.Bytes(), []byte{'\n'})
	if err != nil {
		return nil, err
	}
	if _, err = guestbridge.Canonical(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func validClaim(c guestbridge.Claim) bool {
	_, a := fsapi.ParseUUID(c.Realm)
	_, b := fsapi.ParseUUID(c.Anchor)
	_, d := fsapi.ParseUUID(c.Nonce)
	subject, e := hex.DecodeString(c.Subject)
	digest, f := hex.DecodeString(c.OriginalHash)
	return a == nil && b == nil && d == nil && e == nil && f == nil && len(subject) > 0 && len(subject) <= 1024 && len(digest) == 32 && c.Number > 0
}

func newUUID() (fsapi.UUID, error) {
	var id fsapi.UUID
	if _, err := rand.Read(id[:]); err != nil {
		return id, err
	}
	id[6] = (id[6] & 15) | 64
	id[8] = (id[8] & 63) | 128
	return id, nil
}

func nilValue(v any) bool {
	if v == nil {
		return true
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Chan, reflect.Func, reflect.Interface:
		return r.IsNil()
	}
	return false
}

func controlledResult(raw json.RawMessage) bool {
	if !json.Valid(raw) {
		return false
	}
	var result struct{ Publication json.RawMessage }
	return json.Unmarshal(raw, &result) == nil && string(result.Publication) == "null"
}

func (p *Provider) protectSnapshot(tx *bolt.Tx, e entry) error {
	bucket := p.bucket(tx, "bridge")
	key := []byte(e.Binding.Context.Session)
	versionKey := []byte(e.Binding.Context.Session + "/version")
	if raw := bucket.Get(versionKey); raw != nil {
		if len(raw) != 8 {
			return fsapi.Stale
		}
		if binary.BigEndian.Uint64(raw) > e.SnapshotVersion {
			// A newer snapshot is never rolled back, but the older one's
			// exit markers must not be lost (task vv4, review note N3).
			return p.mergeExited(tx, bucket, e)
		}
	}
	if err := bucket.Put(key, e.BridgeState); err != nil {
		return err
	}
	var version [8]byte
	binary.BigEndian.PutUint64(version[:], e.SnapshotVersion)
	if err := bucket.Put(versionKey, version[:]); err != nil {
		return err
	}
	return bucket.Put([]byte(e.Binding.Context.Session+"/owner"), claimKey(e.Claim))
}

// mergeExited adds the exit of e's older snapshot to the newer protected
// one (task vv4, review note N3). protectSnapshot keeps a newer snapshot,
// and before vv4 that silently dropped the older one: a PROCESS_EXIT left
// PENDING by an uncertain error, then a claim RETIRE whose
// pruneRetiredSnapshot wrote a newer version from the previous owner's
// snapshot, then the QUERY that resumes the exit (RecoverOutcome,
// applyAndRecord) ended TERMINAL OK with no marker in the bucket. The bridge
// restores from the bucket, so it forgot the exit and admitted the exited
// process again, and the view controller, which reads the markers
// (ExitedProcesses), would never retire its families
// (TestExitMarkerCommittedOnRecoveryPath).
//
// What is merged (mergedSnapshot):
//   - every Exited marker of the older snapshot: markers are never removed
//     and only grow, so the union is what both snapshots together say;
//   - every Credentials row of the older snapshot whose process the newer
//     one has not marked exited. While a PENDING plan holds the session
//     (checkPendingStage), a newer snapshot only drops rows from the
//     previous owner's (prune, READDIR cleanup), and a credential row is
//     dropped only for an exited process (guestbridge
//     PruneExitedCredentials). So these rows were not pruned: they are the
//     resumed operation's own, such as the exiting process's row that its
//     claim RETIRE still needs (the bridge refuses an exited process's
//     credentials without a retained row).
//
// Nothing else of the older snapshot is merged (grants and close sequences
// of a resumed operation stay as before vv4; not analysed here). A stored
// snapshot that is not a JSON object, or a merge that adds no marker, is
// left alone and nothing is written.
//
// Bound (review rounds 1 and 2): the merged bytes are charged to the
// stored snapshot's owner entry (<session>/owner), which is rewritten with
// them and a new version so pruneRetiredSnapshot still matches. The rewrite
// must stay within the owner's RetainedCredit (mergedOwnerFits, the absolute
// bound of readdirOwnerFits and checkPlanCredit). Three tiers:
//   - the full merge above, when it fits;
//   - else the fallback: the markers plus the credential rows of exactly the
//     processes it newly marks exited. It leaves out only rows of processes
//     that have not exited, which the older snapshot holds because they
//     were admitted after the newer one's source was taken (a live process
//     ALLOCATEd before the exit; TestMergeFallbackKeepsClaimsRetirable). A
//     process that has not exited is admitted again on its next request, so
//     leaving its row out costs a credential slot at most. The newly exited
//     process's row must stay: the bridge refuses an exited process's
//     credentials without a retained row, so without it the resumed exit's
//     own RETIRE answers Stale, its number never retires, and every later
//     RETIRE of the claim family answers BLOCKED for good (review round 2).
//     The merged row is pruned again by the RETIRE that retires the
//     process's last claim, as any exited process's row is (rt4, with tv4's
//     viewBusy rule);
//   - else NoSpace, and nothing is written. The resumed operation stays
//     PENDING, and its plan keeps holding the session (checkPendingStage), so
//     every CALL of the session, the exited process's included, is rejected
//     WouldBlock: the exited process cannot act again
//     (TestExitMarkerOverCreditFailsClosed). Nothing frees the owner's
//     credit, so the session stays blocked and has to be ended.
//
// The owner entry must hold the stored bytes, else Stale and nothing is
// written (TestMergeNeedsTheOwner). By reading, every writer of the bucket
// snapshot (protectSnapshot, pruneRetiredSnapshot, the READDIR cleanup and
// this merge) rewrites the owner entry in the same transaction, so a
// mismatch means a damaged ledger; refusing keeps the exit PENDING (fail
// closed) instead of charging bytes to an entry that does not hold them.
func (p *Provider) mergeExited(tx *bolt.Tx, bucket *bolt.Bucket, e entry) error {
	session := e.Binding.Context.Session
	stored := bucket.Get([]byte(session))
	full, ok := mergedSnapshot(stored, e.BridgeState, true)
	if !ok {
		return nil
	}
	ownerKey := bucket.Get([]byte(session + "/owner"))
	var owner entry
	var raw []byte
	if ownerKey != nil {
		raw = p.bucket(tx, "claims").Get(ownerKey)
	}
	if raw == nil || json.Unmarshal(raw, &owner) != nil || !bytes.Equal(owner.BridgeState, stored) {
		return fsapi.Stale // no owner funds the merged bytes
	}
	version, err := bucket.NextSequence()
	if err != nil {
		return err
	}
	owner.SnapshotVersion = version
	merged := full
	if !mergedOwnerFits(owner, merged) {
		if merged, _ = mergedSnapshot(stored, e.BridgeState, false); !mergedOwnerFits(owner, merged) {
			return fsapi.NoSpace
		}
	}
	owner.BridgeState = merged
	if err = p.putClaim(tx, bytes.Clone(ownerKey), owner); err != nil {
		return err
	}
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], version)
	if err = bucket.Put([]byte(session), merged); err != nil {
		return err
	}
	return bucket.Put([]byte(session+"/version"), encoded[:])
}

// mergedOwnerFits reports whether owner, rewritten to hold snapshot, stays
// within its RetainedCredit, measured as readdirOwnerFits measures its
// absolute bound (entryFootprint plus the bucket's copy of the snapshot
// plus the per-entry allowance, as checkPlanCredit admitted the plan).
// readdirOwnerFits's second check, that the stored entry does not grow, is
// left out on purpose: a merge grows the snapshot by design, and the
// per-claim credit is the bound the ledger budget is built on.
func mergedOwnerFits(owner entry, snapshot []byte) bool {
	owner.BridgeState = snapshot
	footprint, err := entryFootprint(owner)
	return err == nil && uint64(len(footprint)+len(snapshot)+4096-readdirSnapshotSequenceBytes) <= owner.RetainedCredit
}

// snapshotExit is the part of a bridge snapshot mergeExited reads.
type snapshotExit struct {
	Exited      map[string]uint64
	Credentials map[string]json.RawMessage
}

// mergedSnapshot returns stored with older's exit merged (see mergeExited),
// and false when older has no marker to add or stored is not a JSON object.
// With allRows it merges every older credential row of a process stored has
// not marked exited; without, only the rows of the processes it newly marks
// exited (the fallback tier of mergeExited).
func mergedSnapshot(stored, older []byte, allRows bool) (json.RawMessage, bool) {
	var add, current snapshotExit
	if json.Unmarshal(older, &add) != nil || len(add.Exited) == 0 {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(stored, &fields) != nil || fields == nil || json.Unmarshal(stored, &current) != nil {
		return nil, false
	}
	exited := map[string]uint64{}
	for process, sequence := range current.Exited {
		exited[process] = sequence
	}
	added := false
	for process, sequence := range add.Exited {
		if have, ok := exited[process]; !ok || have < sequence {
			exited[process] = sequence
			added = true
		}
	}
	if !added {
		return nil, false
	}
	if current.Credentials == nil {
		current.Credentials = map[string]json.RawMessage{}
	}
	for key, row := range add.Credentials {
		process, _, _ := strings.Cut(key, ":")
		if _, exiting := add.Exited[process]; !allRows && !exiting {
			continue
		}
		if _, pruned := current.Exited[process]; !pruned {
			if _, ok := current.Credentials[key]; !ok {
				current.Credentials[key] = row
			}
		}
	}
	return encodeMerged(fields, exited, current.Credentials)
}

// encodeMerged writes the merged Exited and Credentials into the stored
// snapshot's fields and encodes them.
func encodeMerged(fields map[string]json.RawMessage, exited map[string]uint64, credentials map[string]json.RawMessage) (json.RawMessage, bool) {
	var err error
	if fields["Exited"], err = json.Marshal(exited); err != nil {
		return nil, false
	}
	if fields["Credentials"], err = json.Marshal(credentials); err != nil {
		return nil, false
	}
	merged, err := json.Marshal(fields)
	return merged, err == nil
}

func (p *Provider) reserveCredit(tx *bolt.Tx, name string, amount, maximum uint64) error {
	root := tx.Bucket([]byte(ledgerVersion))
	var used uint64
	if raw := root.Get([]byte(name)); raw != nil {
		if len(raw) != 8 {
			return fsapi.Stale
		}
		used = binary.BigEndian.Uint64(raw)
	}
	if used > maximum || amount > maximum-used {
		return fsapi.NoSpace
	}
	var next [8]byte
	binary.BigEndian.PutUint64(next[:], used+amount)
	return root.Put([]byte(name), next[:])
}

func validateEnrollment(e Enrollment) error {
	scope := e.Scope
	for _, value := range []string{scope.Cluster, scope.Configuration, scope.Export, scope.ExporterIncarnation, scope.FuseSession, scope.Generation, scope.GuestBoot, scope.GuestMount, scope.OriginIncarnation, scope.OriginJournal, scope.OriginNode, scope.Session, scope.VM, scope.Volume} {
		if _, err := fsapi.ParseUUID(value); err != nil {
			return fsapi.Invalid
		}
	}
	for _, value := range []string{scope.AuthorityHash, scope.PolicyHash, scope.RegistryHash} {
		raw, err := hex.DecodeString(value)
		if err != nil || len(raw) != 32 || hex.EncodeToString(raw) != value {
			return fsapi.Invalid
		}
	}
	endpoint := e.Endpoint
	if !e.ServingGeneration.Valid() || endpoint.FuseSession != scope.FuseSession || endpoint.CommandNode <= 1 || endpoint.ResultNode <= 1 || endpoint.RecallNode <= 1 || endpoint.CommandNode == endpoint.ResultNode || endpoint.CommandNode == endpoint.RecallNode || endpoint.ResultNode == endpoint.RecallNode {
		return fsapi.Invalid
	}
	return nil
}

func (p *Provider) reserveUUID(tx *bolt.Tx, namespace string) (fsapi.UUID, error) {
	bucket := p.bucket(tx, namespace)
	for range 128 {
		id, err := newUUID()
		if err != nil {
			return fsapi.UUID{}, err
		}
		if bucket.Get(id[:]) != nil {
			continue
		}
		if err = bucket.Put(id[:], []byte{1}); err != nil {
			return fsapi.UUID{}, err
		}
		return id, nil
	}
	return fsapi.UUID{}, fsapi.NoSpace
}

// checkPendingStage is durable session admission exclusion, independent of
// Check so original claim queries and recovery remain available. It reads
// only the pending-index candidates (pending_index.go), which cover every
// PENDING entry with a plan in the latest committed state, and applies the full predicate to
// their stored bytes in tx.
func (p *Provider) checkPendingStage(tx *bolt.Tx, scope guestbridge.Context, except fsapi.UUID) error {
	return p.forEachPendingCandidate(tx, func(e entry) error {
		if e.Binding.Context == scope && e.Binding.Operation != except && e.Status == "PENDING" && e.Plan != nil && len(e.BridgeState) > 0 {
			return fsapi.WouldBlock
		}
		return nil
	})
}
