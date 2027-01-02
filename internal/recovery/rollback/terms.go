package rollback

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/loss"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
)

// Checked is what the check of a set found, beside the view that it wrote.
type Checked struct {
	Whole                 bool // the state of the nodes was part of it. A check of the content alone is no ground for a plan
	Cluster, Closure, Set record.UUID
	SetDigest, Checkpoint record.Hash
	Cut                   record.NormalCut
	Sources               []record.SourceCut
	View                  record.Hash   // nextview.View.Digest
	Statements            []record.Hash // Statement.Whole of each that it was held to, ascending
}

// Directory is an old control directory as its statement has it.
type Directory struct {
	Node             record.UUID
	Statement, Files record.Hash // Statement.Digest, which an order names, and the digest of all its files
	Whole            record.Hash // Statement.Whole: what the plan was made of
	Launches         []record.UUID
	// Gone, if it is not zero, says that a person gave their word that the directory is lost: it is neither shut nor retired. It is the SHA-256 of
	// the plan that this one supersedes, which named the directory, or that of the active authority if no plan did (planning.vanished). A new
	// directory of that plan has no statement, and that of an active authority neither.
	Gone record.Hash
	// Uncounted says that it is beside the directories that there have to be: no rollback named its statement, and the node has a new disk in its place.
	Uncounted bool `json:",omitempty"`
}

func (d Directory) gone() bool { return d.Gone != record.Hash{} }

func (d Directory) has(l record.Launch) bool {
	return d.Node == l.Node && slices.Contains(d.Launches, l.Incarnation)
}

// Agreed are the terms with all else that the run needs and the plan has no place for. The plan has the SHA-256 of these bytes, so an approval
// of the plan is one of this.
type Agreed struct {
	Terms        Terms
	Set          record.UUID
	Predecessors [][]byte    // record.EncodeNormalAuthority of each authority that ends, ascending by hash
	Directories  []Directory // all that are shut and retired, those of abandoned rollbacks too, and those that are gone
	Active       record.Hash // the authority that etcd names
	// Fenced are the launches of which no directory is left, and which ended before Active began (planning.fenced).
	Fenced     []record.Launch
	Tops       []Top // of each authority that a statement names a slot of, ascending by its hash
	Supersedes []record.UUID
	Ended      []record.UUID // each recovery generation that etcd and the statements know
	// What the plan saw in etcd. The revision of the policy is in the plan. No reservation is 0.
	Grant, Activation, Reservation int64
}

const (
	checkedMagic = "HOMELABFS-ROLLBACK-CHECKED/1\n"
	agreedMagic  = "HOMELABFS-ROLLBACK-TERMS/1\n"
)

func (c Checked) Encode() ([]byte, error) { return seal(checkedMagic, c) }
func (g Agreed) Encode() ([]byte, error)  { return seal(agreedMagic, g) }

// DecodeChecked reads what Encode wrote.
func DecodeChecked(raw []byte) (c Checked, err error) { return c, unseal(checkedMagic, raw, &c) }

// DecodeAgreed reads what Encode wrote.
func DecodeAgreed(raw []byte) (g Agreed, err error) { return g, unseal(agreedMagic, raw, &g) }

func (g Agreed) predecessors() (all []record.NormalAuthority, hashes []record.Hash, err error) {
	for _, raw := range g.Predecessors {
		a, err := record.DecodeNormalAuthority(raw)
		if err != nil {
			return nil, nil, err
		}
		h, err := record.NormalAuthorityHash(a)
		if err != nil {
			return nil, nil, err
		}
		all, hashes = append(all, a), append(hashes, h)
	}
	return all, hashes, nil
}

// bound is a plan with its terms and its view, each held against the others.
type bound struct {
	Agreed
	plan   loss.Plan
	digest record.Hash // of the plan
	terms  record.Hash // of the terms
	next   record.NormalAuthority
	hash   record.Hash // of next
	before []record.NormalAuthority
	ends   []record.Hash // of before
	view   *nextview.View
}

// bind refuses a plan, terms and a view that are not of one another.
func bind(plan, terms []byte, v *nextview.View) (*bound, error) {
	b := &bound{terms: sum(terms), digest: sum(plan), view: v}
	var err error
	if b.plan, err = loss.DecodePlan(plan); err != nil {
		return nil, err
	}
	if b.plan.Terms != b.terms {
		return nil, fmt.Errorf("rollback: %w: the plan is for other terms", fsapi.Stale)
	}
	if b.Agreed, err = DecodeAgreed(terms); err != nil {
		return nil, err
	}
	if b.before, b.ends, err = b.predecessors(); err != nil {
		return nil, err
	}
	if b.next, err = b.Terms.Authority(v, b.before, b.digest); err != nil {
		return nil, err
	}
	if b.hash, err = record.NormalAuthorityHash(b.next); err != nil {
		return nil, err
	}
	if b.plan.Transition != b.Terms.Transition || b.plan.RegistryRevision != b.Terms.RegistryRevision || b.plan.Cluster != b.next.Cluster || b.plan.Closure != b.next.Closure ||
		b.plan.A != b.next.Sequencer || b.plan.B != b.next.OwnerPartner || !slices.Equal(b.plan.Predecessors, b.ends) {
		return nil, fmt.Errorf("rollback: %w: the plan and its terms name different things", fsapi.Stale)
	}
	return b, nil
}

// request is that of L2.
func (b *bound) request() coord.RollbackRequest {
	v := b.next.Volumes[0]
	r := coord.RollbackRequest{Transition: b.Terms.Transition, Closure: b.next.Closure, Volume: v.Volume, Plan: hexOf(b.digest),
		History:   cluster.History{Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, CoordinatorTerm: 1},
		Sequencer: coord.Launch(b.next.Sequencer), Partner: coord.Launch(b.next.OwnerPartner), Supersedes: b.Supersedes, Ended: b.Ended,
		Registry: b.Terms.RegistryRevision, Serial: b.plan.ObservedMaxSerial, PolicyRevision: int64(b.plan.PolicyRevision), //nolint:gosec // it was one
		GrantRevision: b.Grant, ActivationRevision: b.Activation, ReservationRevision: b.Reservation}
	for _, h := range b.ends {
		r.Predecessors = append(r.Predecessors, hexOf(h))
	}
	return r
}

// commit is that of L7.
func (b *bound) commit() coord.RollbackCommit {
	c := coord.RollbackCommit{Transition: b.Terms.Transition, Authority: hexOf(b.hash)}
	for _, h := range b.next.FenceLineage {
		c.Lineage = append(c.Lineage, hexOf(h))
	}
	return c
}

// writable makes the record of L6 as it will be, but for the few values that only the steps before it know. What cannot be written has to be refused
// before L2.
func (b *bound) writable() error {
	open, frame, err := loss.TryRecord(b.plan, b.digest, lineage{b})
	if err != nil {
		return fmt.Errorf("%w: the record of this loss cannot be written. It takes at most %d journals and copies behind the set, and as many launches: %w", fsapi.Unsupported, record.MaxArray, err)
	}
	s := Start{Open: open, Loss: frame, Predecessors: b.Predecessors}
	if _, err := s.Verify(b.next, b.view); err != nil {
		return err
	}
	raw, err := s.Encode()
	if err == nil {
		raw, err = Order{Start: raw, Supersedes: b.Supersedes}.Encode()
	}
	if err == nil && len(raw) > maxPaper {
		err = fmt.Errorf("%w: an order with the record of this loss has %d bytes, and it can have %d", fsapi.Unsupported, len(raw), maxPaper)
	}
	return err
}

// stream is the first journal of the new A. Its name follows from the launch, so the frames can be made while that daemon waits.
func (b *bound) stream() record.OriginStream {
	v, a := b.next.Volumes[0], b.next.Sequencer
	return record.OriginStream{Cluster: b.next.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: a.Node, Journal: JournalOf(a)}
}

func sum(raw []byte) record.Hash { return sha256.Sum256(raw) }

func hexOf(h record.Hash) string { return hex.EncodeToString(h[:]) }

// ascending is a sorted copy without the repeated ones, and nil for none.
func ascending(ids []record.UUID) []record.UUID {
	s := slices.Clone(ids)
	slices.SortFunc(s, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	if s = slices.Compact(s); len(s) == 0 {
		return nil
	}
	return s
}

// lost are the streams that no reader of the new volume may take anything of, from which frame on. One of an epoch before that of the set ended with
// its authority, and what it decided is in the files; one behind it is left out whole.
func lost(c Checked, set record.NormalAuthority, statements []Statement) []record.LossSuffix {
	last, all := map[record.OriginStream]uint64{}, []record.LossSuffix(nil)
	for _, s := range statements {
		for _, x := range s.Streams {
			if x.Last != nil {
				last[x.Stream] = max(last[x.Stream], x.Last.Sequence)
			}
		}
	}
	for stream, end := range last {
		var through uint64
		for _, source := range c.Sources {
			if source.Stream == stream {
				through = source.Through
			}
		}
		if stream.Epoch >= set.Volumes[0].Epoch && end > through {
			all = append(all, record.LossSuffix{Stream: stream, After: through})
		}
	}
	slices.SortFunc(all, func(a, b record.LossSuffix) int {
		return cmp.Or(cmp.Compare(a.Stream.Epoch, b.Stream.Epoch), bytes.Compare(a.Stream.Origin[:], b.Stream.Origin[:]), bytes.Compare(a.Stream.Journal[:], b.Stream.Journal[:]))
	})
	return all
}

// lifetime is the route of each former launch: its directory cannot be opened by a daemon while the command has its lifetime lock, and never again
// behind the shut. The handles of its clients open nothing behind the new generation, so their caches are covered too.
func lifetime(l record.Launch, proof record.Hash) evidence.Exclusion {
	yes := true
	return evidence.Exclusion{Launch: l, Route: evidence.LifetimeExclusion, Attestation: &proof, CacheDomainsCovered: &yes}
}
