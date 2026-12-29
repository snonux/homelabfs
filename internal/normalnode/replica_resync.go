package normalnode

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"time"

	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// The replica resync driver (task 4m5; Checkpoints E5). Only RoleConfig.runs
// reaches it, which no daemon sets. A writes a BASELINE_REQUIRED policy for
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

func writeReplicaPolicies(ctx context.Context, c *CatchUp, a record.NormalAuthority) error {
	h, m, err := storeHolder(ctx, c.journals.backend, a)
	if err != nil || h == nil {
		return err
	}
	own, err := c.ownJournal(ctx, a)
	if err != nil {
		return err
	}
	return own.Exclusive(ctx, func() error {
		return appendMissingPolicies(ctx, own, c.self, a, m, h.Checkpoint(), c.repl.roles.cfg.runs.capacity)
	})
}

func (c *CatchUp) ownJournal(ctx context.Context, a record.NormalAuthority) (*SharedJournal, error) {
	if r := c.current(); r != nil && r.own != nil {
		return r.own, nil
	}
	return c.journals.Journal(ctx, originStream(a, c.self.Node, c.roles.Journal))
}

func appendMissingPolicies(ctx context.Context, own *SharedJournal, self record.Launch, a record.NormalAuthority, m record.ClosureCheckpoint, d record.Hash, policy replicaCapacity) error {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil || !policy.permits(hash) || self != a.Sequencer || m.Authority != hash {
		return errors.New("normalnode: no matching installed resync policy")
	}
	latest, err := latestPolicies(ctx, own.OriginSource)
	if err != nil {
		return err
	}
	for _, replica := range a.Volumes[0].Replicas {
		if replica == self.Node {
			continue
		}
		if err := appendPolicyIfDue(ctx, own, self, a, m, d, replica, latest[replica], policy); err != nil {
			return err
		}
	}
	return nil
}

func appendPolicyIfDue(ctx context.Context, own *SharedJournal, self record.Launch, a record.NormalAuthority, m record.ClosureCheckpoint, d record.Hash, replica record.UUID, prev policyAt, policy replicaCapacity) error {
	if prev.raw != nil && (prev.p.Authority != policy.authority || prev.p.Approval != policy.digest || prev.p.Reason != record.PolicyReasonCapacity) {
		return errors.New("normalnode: resync needs an explicit policy transition")
	}
	if prev.raw != nil && prev.p.Policy == record.PolicyBaselineRequired && prev.p.Checkpoint != nil && *prev.p.Checkpoint == d {
		return nil
	}
	raw, err := encodePolicy(own, self, a, m, d, replica, prev, policy.digest)
	if err != nil {
		return err
	}
	_, err = own.Append(ctx, raw)
	return err
}

type policyAt struct {
	raw []byte
	ref record.NormalRef
	p   record.ReplicaPolicy
}

func latestPolicies(ctx context.Context, src *segment.OriginSource) (map[record.UUID]policyAt, error) {
	cur, err := src.Cursor(ctx, nil)
	if err != nil {
		return nil, err
	}
	out := map[record.UUID]policyAt{}
	for {
		frame, ref, err := cur.Next(ctx)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		rec, err := record.DecodeNormal(frame)
		if err != nil {
			return nil, err
		}
		if p, ok := rec.Payload.(record.ReplicaPolicy); ok {
			out[p.Replica] = policyAt{raw: frame, ref: ref, p: p}
		}
	}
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

// fetchAndInstall brings the checkpoint of A's policy to the disk of r's receiver.
func fetchAndInstall(ctx context.Context, c *CatchUp, r *catchUpRound, a record.NormalAuthority) error {
	if r == nil || r.receiver == nil {
		return nil
	}
	policy, d, err := policyForSelf(ctx, r.receiver, a, c.self.Node, c.repl.roles.cfg.runs.capacity)
	if err != nil || policy == nil {
		return err
	}
	if got, ok, err := r.receiver.InstalledCheckpoint(ctx); err != nil || ok && got == d {
		return err
	}
	holders, pred, err := c.resyncHolders(ctx, a, d)
	if err != nil || len(holders) == 0 {
		return err
	}
	if c.o.Space == nil {
		return errors.New("normalnode: replica resync needs free space on the receiving disk")
	}
	phase, err := r.receiver.AdvanceResync(ctx, receiver.Resync{
		Policy: policy, Inputs: ckpt.Inputs{Authority: a, Predecessor: pred}, Holders: holders,
		Room: func(ctx context.Context, need uint64) error {
			return archiveRoom(ctx, c.o.Space, c.repl.largestCheckpoint(), need)
		},
	})
	if err != nil {
		return err
	}
	if phase != receiver.PhaseReplaying && phase != receiver.PhaseCurrent {
		return fmt.Errorf("normalnode: replica resync stopped in %s", phase)
	}
	return nil
}

func policyForSelf(ctx context.Context, rcv *receiver.Receiver, a record.NormalAuthority, self record.UUID, policy replicaCapacity) ([]byte, record.Hash, error) {
	src := copyOf(rcv, a, a.Sequencer.Node)
	if src == nil {
		return nil, record.Hash{}, nil
	}
	latest, err := latestPolicies(ctx, src)
	if err != nil {
		return nil, record.Hash{}, err
	}
	got, ok := latest[self]
	if !ok || got.p.Policy != record.PolicyBaselineRequired || got.p.Checkpoint == nil {
		return nil, record.Hash{}, nil
	}
	if got.p.Authority != policy.authority || got.p.Reason != record.PolicyReasonCapacity || got.p.Approval != policy.digest {
		return nil, record.Hash{}, errors.New("normalnode: checkpoint policy differs from the installed capacity policy")
	}
	return got.raw, *got.p.Checkpoint, nil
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

func (c *CatchUp) stageHolders(ctx context.Context, a record.NormalAuthority) ([]receiver.StageSource, error) {
	holders := slices.Clone(c.holders)
	if h, _, err := localHolder(ctx, c.journals.backend, a); err != nil {
		return nil, err
	} else if h != nil {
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
// that missed checkpoints never had it. The digest in m, which A's policy
// vouches for, decides about the bytes, so it does not matter whose they are.
func predecessorOf(ctx context.Context, b segment.Backend, a record.NormalAuthority, m record.ClosureCheckpoint, holders []receiver.StageSource) (*record.ClosureCheckpoint, error) {
	if m.Predecessor == nil {
		return nil, nil
	}
	prev, err := receiver.StagedManifest(ctx, b, a, *m.Predecessor)
	if err == nil {
		return &prev, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	raw, err := fetchManifest(ctx, holders, *m.Predecessor)
	if err != nil {
		return nil, errors.Join(errNeedPredecessor, err)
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
