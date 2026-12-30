package normalnode

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"

	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// The replica resync driver (task 4m5; Checkpoints E5). RoleConfig.runs, which no
// daemon sets, reaches it as it is here. What an operator asks for goes the same way
// from the policy on, but under other policies (RoleConfig.Resync, resync_follow.go).
// Here A writes a BASELINE_REQUIRED policy for
// every other replica of a published checkpoint. A B that is not A fetches
// that checkpoint and installs it with receiver.AdvanceResync, so B's pin can
// end.
//
// A capacity policy must be explicitly installed for this authority on
// each participant. Only tests provide one. A new authority needs a new
// snapshot, even when its sequencer happens to be the same launch.
type replicaCapacity struct {
	authority, digest record.Hash
}

func (p replicaCapacity) permits(hash record.Hash) bool {
	return p.authority == hash && hash != (record.Hash{}) && p.digest != (record.Hash{})
}

var errNeedPredecessor = errors.New("normalnode: the checkpoint names a predecessor that neither this disk nor a holder has")

// driveReplicaResync does this node's part once. A step of the catch-up runs a replica's
// part beside itself (resync_run.go).
func driveReplicaResync(ctx context.Context, c *CatchUp) error {
	if c == nil || c.repl == nil || c.repl.roles == nil || c.repl.roles.cfg.runs == nil {
		return nil
	}
	a, hash, _, ok := c.repl.installedAt()
	if !ok || !c.repl.roles.cfg.runs.capacity.permits(hash) {
		return nil
	}
	if c.self.Node == a.Sequencer.Node {
		return writeReplicaPolicies(ctx, c, a)
	}
	return fetchAndInstall(ctx, c, c.current(), a)
}

// writeReplicaPolicies reads the pointer, the manifest and the new frames of
// A's journal. A policy tells its replica to give up the frames for the
// checkpoint, so before the first one that names it every artifact is read too.
func writeReplicaPolicies(ctx context.Context, c *CatchUp, a record.NormalAuthority) error {
	at, ok, err := closurestore.ReadCurrentManifest(ctx, c.journals.backend, a.Cluster, a.Closure)
	if err != nil || !ok {
		return err
	}
	own, err := c.ownJournal(ctx, a)
	if err != nil {
		return err
	}
	k, policy := &c.resync, c.repl.roles.cfg.runs.capacity
	k.mu.Lock()
	defer k.mu.Unlock()
	latest, err := k.policies.read(ctx, own.OriginSource)
	if err != nil {
		return err
	}
	due, err := duePolicies(latest, c.self, a, at.Manifest, at.Digest, policy)
	if err != nil || len(due) == 0 {
		return err
	}
	if whole, err := k.checked.whole(ctx, c.journals.backend, a, at.Digest); err != nil || !whole {
		return err
	}
	err = own.Exclusive(ctx, func() error {
		return appendMissingPolicies(ctx, own, &k.policies, c.self, a, at.Manifest, at.Digest, policy)
	})
	k.checked.used(at.Digest, err)
	return err
}

func (c *CatchUp) ownJournal(ctx context.Context, a record.NormalAuthority) (*SharedJournal, error) {
	if r := c.current(); r != nil && r.own != nil {
		return r.own, nil
	}
	return c.journals.Journal(ctx, originStream(a, c.self.Node, c.roles.Journal))
}

// appendMissingPolicies looks at the journal again: the caller has excluded
// every other append only now.
func appendMissingPolicies(ctx context.Context, own *SharedJournal, scan *policyScan, self record.Launch, a record.NormalAuthority, m record.ClosureCheckpoint, d record.Hash, policy replicaCapacity) error {
	latest, err := scan.read(ctx, own.OriginSource)
	if err != nil {
		return err
	}
	due, err := duePolicies(latest, self, a, m, d, policy)
	if err != nil {
		return err
	}
	for _, replica := range due {
		raw, err := encodePolicy(own, self, a, m, d, replica, latest[replica], policy.digest)
		if err != nil {
			return err
		}
		if _, err := own.Append(ctx, raw); err != nil {
			return err
		}
	}
	return nil
}

// duePolicies are the replicas whose latest policy does not name the
// checkpoint d with the manifest m.
func duePolicies(latest map[record.UUID]policyAt, self record.Launch, a record.NormalAuthority, m record.ClosureCheckpoint, d record.Hash, policy replicaCapacity) ([]record.UUID, error) {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil || !policy.permits(hash) || self != a.Sequencer || m.Authority != hash {
		return nil, errors.New("normalnode: no matching installed resync policy")
	}
	var due []record.UUID
	for _, replica := range a.Volumes[0].Replicas {
		if replica == self.Node {
			continue
		}
		prev, ok := latest[replica]
		if ok && (prev.p.Authority != policy.authority || prev.p.Approval != policy.digest || prev.p.Reason != record.PolicyReasonCapacity) {
			return nil, errors.New("normalnode: resync needs an explicit policy transition")
		}
		if !ok || prev.p.Policy != record.PolicyBaselineRequired || prev.p.Checkpoint == nil || *prev.p.Checkpoint != d {
			due = append(due, replica)
		}
	}
	return due, nil
}

func encodePolicy(own *SharedJournal, self record.Launch, a record.NormalAuthority, m record.ClosureCheckpoint, d record.Hash, replica record.UUID, prev policyAt, approval record.Hash) ([]byte, error) {
	ahash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return nil, err
	}
	pol := record.ReplicaPolicy{Authority: ahash, Volume: a.Volumes[0].Volume, Replica: replica, Serial: 1,
		Policy: record.PolicyBaselineRequired, Reason: record.PolicyReasonCapacity, Approval: approval,
		Checkpoint: &d, Suffix: policySuffix(m, replica)}
	if prev.raw != nil {
		ref := prev.ref
		pol.Serial, pol.Previous = prev.p.Serial+1, &ref
	}
	return encodePolicyFrame(own, self, pol)
}

// encodePolicyFrame is the next frame of A's stream, with pol.
func encodePolicyFrame(own *SharedJournal, self record.Launch, pol record.ReplicaPolicy) ([]byte, error) {
	var op record.UUID
	if _, err := rand.Read(op[:]); err != nil {
		return nil, err
	}
	now := time.Now()
	return record.EncodeNormal(record.NormalRecord{Stream: own.Stream(), Sequence: own.Next(), Operation: op, Creator: self,
		Observed: record.Time{Seconds: now.Unix(), Nanoseconds: uint32(now.Nanosecond())}, Payload: pol})
}

func policySuffix(m record.ClosureCheckpoint, replica record.UUID) []record.StreamStart {
	var out []record.StreamStart
	for _, sc := range m.Sources {
		if sc.Stream.Origin != replica {
			out = append(out, record.StreamStart{Stream: sc.Stream, Start: sc.Through + 1})
		}
	}
	slices.SortFunc(out, func(a, b record.StreamStart) int { return compareStreams(a.Stream, b.Stream) })
	return out
}

// fetchAndInstall brings the checkpoint of A's policy to the disk of r's receiver. First it
// ends an install whose root pointer is there: until then the copy with A's policy is closed.
//
// It asks for a readback at half of InstalledRecheck, so that it comes beside the steps and the
// look at the pin in a step (lookPin) finds a fresh one. Only if this run is in a long transfer
// a step reads the installed checkpoint itself, once in InstalledRecheck.
func fetchAndInstall(ctx context.Context, c *CatchUp, r *catchUpRound, a record.NormalAuthority) error {
	if r == nil || r.receiver == nil {
		return nil
	}
	got, installed, err := r.receiver.InstalledWithin(ctx, receiver.InstalledRecheck/2)
	if err != nil {
		return err
	}
	policy, d, err := c.resync.policyForSelf(ctx, r.receiver, a, c.self.Node, c.repl.roles.cfg.runs.capacity)
	if err != nil || policy == nil || installed && got == d {
		return err
	}
	return c.installFrom(ctx, r, a, policy, d)
}

// installFrom fetches the checkpoint d that policy names, and installs it.
func (c *CatchUp) installFrom(ctx context.Context, r *catchUpRound, a record.NormalAuthority, policy []byte, d record.Hash) error {
	holders, pred, err := c.resyncHolders(ctx, a, d)
	if err != nil || len(holders) == 0 {
		return err
	}
	if c.o.Space == nil {
		return errors.New("normalnode: replica resync needs free space on the receiving disk")
	}
	phase, err := r.receiver.AdvanceResync(ctx, receiver.Resync{Policy: policy, Inputs: ckpt.Inputs{Authority: a, Predecessor: pred}, Holders: holders, Room: c.stageRoom})
	if err != nil {
		return err
	}
	if phase != receiver.PhaseReplaying && phase != receiver.PhaseCurrent {
		return fmt.Errorf("normalnode: replica resync stopped in %s", phase)
	}
	return nil
}

// stageRoom is receiver.Resync.Room.
func (c *CatchUp) stageRoom(ctx context.Context, need uint64) error {
	if c.o.Space == nil {
		return errors.New("normalnode: replica resync needs free space on the receiving disk")
	}
	return archiveRoom(ctx, c.o.Space, c.repl.largestCheckpoint(), need)
}

// policyForSelf reads the whole copy.
func policyForSelf(ctx context.Context, rcv *receiver.Receiver, a record.NormalAuthority, self record.UUID, policy replicaCapacity) ([]byte, record.Hash, error) {
	return new(resyncMemory).policyForSelf(ctx, rcv, a, self, policy)
}

// copyOf returns the copy of the journal that origin writes under a. Copies
// of its journals under earlier authorities may lie beside it.
func copyOf(rcv *receiver.Receiver, a record.NormalAuthority, origin record.UUID) *segment.OriginSource {
	for _, s := range rcv.Copies() {
		if s != originStream(a, origin, s.Journal) {
			continue
		}
		src, err := rcv.Copy(s)
		if err != nil {
			return nil
		}
		return src
	}
	return nil
}

// stageHolders are the sources for a stage. A checkpoint on this disk that does not read is none of
// them, and no reason not to ask the others: what is fetched may be its cure.
func (c *CatchUp) stageHolders(ctx context.Context, a record.NormalAuthority) ([]receiver.StageSource, error) {
	holders := slices.Clone(c.holders)
	if h, err := localSource(ctx, c.journals.backend, a); ctx.Err() != nil {
		return nil, ctx.Err()
	} else if err == nil && h != nil {
		holders = append(holders, h)
	}
	if h := c.transportHolder(a); h != nil {
		holders = append(holders, h)
	}
	return holders, nil
}

func (c *CatchUp) resyncHolders(ctx context.Context, a record.NormalAuthority, d record.Hash) ([]receiver.StageSource, *record.ClosureCheckpoint, error) {
	holders, err := c.stageHolders(ctx, a)
	if err != nil {
		return nil, nil, err
	}
	pred, err := predecessorFor(ctx, c.journals.backend, a, d, holders)
	return holders, pred, err
}

func predecessorFor(ctx context.Context, b segment.Backend, a record.NormalAuthority, d record.Hash, holders []receiver.StageSource) (*record.ClosureCheckpoint, error) {
	raw, err := fetchManifest(ctx, holders, d)
	if err != nil {
		return nil, err
	}
	m, err := record.DecodeClosureCheckpoint(raw)
	if err != nil {
		return nil, err
	}
	return predecessorOf(ctx, b, a, m, holders)
}

// predecessorOf is the manifest that m names as its predecessor: from a stage
// on this disk, which stays until RetireResync, else from a holder. A replica
// that missed checkpoints never had it, and one there that does not read is as good as none. The digest in m, which A's policy
// vouches for, decides about the bytes, so it does not matter whose they are.
func predecessorOf(ctx context.Context, b segment.Backend, a record.NormalAuthority, m record.ClosureCheckpoint, holders []receiver.StageSource) (*record.ClosureCheckpoint, error) {
	if m.Predecessor == nil {
		return nil, nil
	}
	prev, err := receiver.StagedManifest(ctx, b, a, *m.Predecessor)
	if err == nil {
		return &prev, nil
	}
	raw, ferr := fetchManifest(ctx, holders, *m.Predecessor)
	if ferr != nil && errors.Is(err, fs.ErrNotExist) {
		return nil, errors.Join(errNeedPredecessor, ferr)
	} else if ferr != nil {
		return nil, errors.Join(errNeedPredecessor, ferr, err)
	}
	prev, err = record.DecodeClosureCheckpoint(raw)
	return &prev, err
}

func fetchManifest(ctx context.Context, holders []receiver.StageSource, d record.Hash) ([]byte, error) {
	for _, h := range holders {
		raw, err := fetchPart(ctx, h, d)
		if err == nil {
			return raw, nil
		}
	}
	return nil, receiver.ErrNoHolder
}

func fetchPart(ctx context.Context, h receiver.StageSource, d record.Hash) ([]byte, error) {
	return receiver.FetchManifest(ctx, h, d)
}
