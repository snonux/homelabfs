package origintxn

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

var (
	// ErrWaiting: evidence is missing. Nothing may be decided or served.
	ErrWaiting = errors.New("origintxn: recovery evidence is missing")
	// ErrContradiction: evidence conflicts. The closure is quarantined.
	ErrContradiction = errors.New("origintxn: recovery evidence conflicts")
	// ErrUnsupported: the chain holds a record this engine cannot resume.
	ErrUnsupported = errors.New("origintxn: recovery of this record is not supported")
	// ErrStarted: a successor was started from this history before, and what
	// that one did since is not in it.
	ErrStarted = errors.New("origintxn: a history starts one successor only")
	// ErrOwnUndecided: neither A's journal nor what B held of A's own writes is there, so
	// "no choice anywhere" proves nothing (part 9 of the transactions, item 2). It waits.
	ErrOwnUndecided = fmt.Errorf("%w: an own write of A may be decided above the copy that is left", ErrWaiting)
	// ErrSealed refuses a message of an authority whose history was surveyed.
	ErrSealed = errors.New("origintxn: the authority is sealed for recovery")
)

// Journal is one node's complete durable origin journal: its streams of every
// epoch, in stream order. The caller vouches for three things: the frames are
// synced, none is left out (ReplayArchive supplies one verified prefix
// separately), and the node writes no more under any authority
// they name (Origin.Seal, or a fenced and ended launch). A hole inside is found
// here; a lost end is not, see RecoverInput.Gone.
type Journal struct {
	Node   record.UUID
	Frames [][]byte
}

// Equivalent is a copy of one node's journal for one authority. It completes
// the journal, or replaces that of a node that cannot be read: everything that
// node's memory holder retained (Memory.Seal). The slot rule makes it enough: A
// selects nothing that M has not accepted. Holder is the launch that sealed it,
// and only M itself counts. The caller vouches that a node without a journal is
// positively excluded and that the holder kept everything since the authority
// was installed; a copy without the choice of a result that is known elsewhere
// is found and refused. Frames that exist in RAM only
// must be made durable before the successor serves; see Recovered.Volatile.
// A node excluded since before the authority was installed has an equivalent
// without frames, under M's name at the caller's word: it stays admitted as an
// offline replica and chose nothing.
//
// Fence is the proof of that: the hash of the positive fence that ended the node's last
// launch, zero if there is none. It counts only if the authority's FenceLineage, which is
// fixed at the installation, has it, and if nothing in the evidence shows the node alive
// under any authority whose FenceLineage has it. The caller vouches that the fence is this
// node's and that no launch of the node was admitted after it. That is not to be taken from
// the lineage, which keeps the old fence of a node that came back: compare the launch in the
// record of the fence with the latest launch of the node. If only the node's own lost disk
// showed that it came back, a false word loses an answered commit without an error.
// Without the proof the node may have had the only statement about a lost choice.
type Equivalent struct {
	Authority record.Hash
	Holder    record.Launch
	Missing   record.UUID
	Frames    [][]byte
	Fence     record.Hash
	// EndsAt, if set, makes this a record of a place and not a copy (O3 of the review of
	// slice 5a): the serial of the last slot in the cut of the recovery that kept it, zero
	// for none. Its successor began from that cut. So a later recovery takes every ordinary
	// grant to another origin behind that serial as without effect, whatever a disk shows
	// then: a choice for one decides nothing. Nobody was answered for it unless A's journal
	// was in an older state then; a certificate of A for one is therefore a contradiction.
	// Such a record has no frames and no fence and stands for no disk and no journal: an
	// empty copy says that its holder held nothing, and this says nothing of the kind.
	// See lineage.keeps.
	EndsAt *uint64

	came [][]byte // Frames as they came, if a start inside Authority took those below its cuts out
}

// RecoverInput is the evidence for one closure. Predecessors are all
// authorities that the control root ever decided for it since Baseline, oldest
// first, also one that no node ever installed: missing journals cannot show that an authority existed, so a
// list taken from the journals would turn lost history into an empty one.
// Baseline is the hash the first of them was installed with.
//
// Every admitted origin of every predecessor needs the Equivalent of its memory
// holder (A for the other nodes, B for A's own), because only that shows that a
// journal lost its end. Gone lists the holders it cannot come from any more:
// launches that are positively ended, or whose Seal said ErrLost. Their
// origins' journals are then held against the Witnesses. An unreachable holder
// is not gone: Recover answers ErrWaiting for it.
//
// Unless each origin has such a copy, Witnesses must have the sealed disk of every
// admitted node, for each authority. A node may be missing there only if its journal is
// missing too and a copy replaces it. Then a grant without a choice waits, unless the
// node was fenced before the authority (Equivalent.Fence), or a grant that was chosen
// under a later authority rests on the history without it: then an earlier recovery
// decided it.
type RecoverInput struct {
	Predecessors []record.NormalAuthority
	Successor    record.NormalAuthority
	Baseline     record.Hash
	Journals     []Journal
	Equivalents  []Equivalent
	Gone         []record.Launch
	Witnesses    []Witness
	// OwnWrites lets the recovery read a chosen ordinary write of A's own (O is A, M is B):
	// part 9 of the transactions. False, which every daemon has: such a chain is refused,
	// ErrUnsupported. OthersWrites separately controls writes of other origins.
	OwnWrites bool
	// OthersWrites lets the recovery read a chosen ordinary write of another origin (O is
	// not A, M is A): part 10 of the transactions, item 2. False, which every daemon has:
	// such a chain is refused, ErrUnsupported. It is decided as every slot, by O's choice in
	// the evidence. The successor replays it in order with the other effects.
	OthersWrites bool
	// Checkpoint, if set, is a 5c checkpoint of this history. A checkpoint of a
	// build before 5c is refused by name. The recovery still reads the journals
	// from the first baseline and proves that the checkpoint is that history at
	// its place, the end of any one predecessor (part 10, items 4 and 5).
	Checkpoint *record.MixedClosureCheckpoint
	// CheckpointInside also takes a Checkpoint that A made while it went on: at any slot of its
	// authority that was over, with its result and outside a run, and not only at the end. Every
	// later slot is still read from the journals. False: such a checkpoint is refused, as a transfer
	// needs it, whose successor begins at the checkpoint. It has no Start, and none is below it.
	CheckpointInside bool
	// Archives, when non-nil, supplies the exact set of archive artifacts of
	// Checkpoint. Full history is still required. Nil checks metadata only.
	Archives map[record.ArtifactRef][]byte
	// ArchiveThrough requests a proof of each named stream's archived prefix
	// from frame one through an inclusive sealed instance end. A request
	// needs at least one stream, Checkpoint and Archives. Nil leaves gaps
	// allowed between the listed archives and makes no coverage claim.
	ArchiveThrough map[record.OriginStream]uint64
	// ReplayArchive supplies prefixes from Archives instead of Journal.Frames.
	// Requires one ArchiveThrough entry per requested origin (up to 32),
	// 4096 frames in 64 MiB total, the full original own-disk witnesses
	// and every frame above the prefix through that end. No trim authority.
	ReplayArchive bool
	// Start, if set, lets the recovery begin behind an authority that an earlier recovery
	// proved, or behind a slot inside one, see Start. Baseline is not used then: the start has the history's hash.
	Start *Start
	// Lost are the predecessors whose sequencer's disk never comes back: the disk of every other admitted node is a whole one
	// under one takeover, and the copy for A's node has all that its memory holder B kept, and what these disks have of
	// A's journal. The caller vouches for both. Then nobody waits for the ledger of A (lost.go).
	Lost []record.Hash
	// LostPartners are the predecessors whose owner partner's disk never comes back, while their sequencer reported itself in the launch
	// that they name and went on. The disk of every other admitted node is a whole one under one takeover, and the copy for B's node has
	// what these disks have of B's journal. The caller vouches for all of that (lost_partner.go):
	// no witness here names the launch that reported, so nothing here can see that the sequencer was started again.
	LostPartners []record.Hash
	// LostThirds are those of which the one node that was neither sequencer nor partner is given up in the same way, and both of these
	// went on.
	LostThirds []record.Hash

	skipped []record.NormalAuthority // the predecessors up to Start
	inside  *inside                  // of the first of Predecessors, if Start is inside it
	prefix  bool                     // of an authority that still runs, see RecoverPrefix
}

// Witness is what the sealed disk of one admitted node says of every journal of one
// authority, its own included (survey.Seal makes the Disk). Ledger has the grants of the
// authority that are on the disk of its sequencer's node: each that the Disk shows, else
// Recover waits. If that disk is gone, see Recovered.Unledgered.
type Witness struct {
	Authority record.Hash
	Disk      selection.Disk
	Ledger    [][]byte
}

// RecoveredTransaction is one claimed transaction as every authority up to now
// left it. An open one has no Outcome yet: the successor continues it from the
// claim (TxnContinue), aborts it with Code (TxnAbort) or finishes its decision
// (TxnResume, Commit and Code). Plan is set once a bind fixed it, and holds
// every participant's redo when Commit.
type RecoveredTransaction struct {
	ID        record.TxnID
	Original  record.OriginalRequest
	Creds     record.Credentials
	Operation record.UUID
	Origin    record.Launch
	Action    selection.TxnAction
	Commit    bool
	Code      uint16
	Term      uint64
	Plan      Plan
	Outcome   *record.TxnOutcome
	Result    record.NormalRef

	bound   bool
	planned int   // the authority of its first bind, counted as in place
	at      place // of its result
	claimed place
	claim   []byte // the frame of its first claim
	below   bool   // finished at or below RecoverInput.Start
}

type recoveredSession struct {
	id        fsapi.SessionID
	operation record.UUID
	creds     record.Credentials
	floors    []recoveredFloor
	closed    *record.UUID // the tombstone's operation
}

// recoveredFloor is one TxnFloor. The successor issues each of them again.
type recoveredFloor struct {
	operation       record.UUID
	previous, floor uint64
}

func (s recoveredSession) floor() uint64 {
	if n := len(s.floors); n > 0 {
		return s.floors[n-1].floor
	}
	return 0
}

// Recovered is the closure's transaction history over all its authorities. It
// is evidence for exactly one successor.
type Recovered struct {
	inside            record.MixedInside // of the authority that a prefix ends in
	place             Prefix             // that a prefix ends at
	prefix            bool               // from RecoverPrefix
	started           atomic.Bool        // by NewSuccessor
	successor         record.Hash
	predecessors      []record.Hash
	baseline          record.Hash
	generation        uint64
	sessions          []recoveredSession
	affinity          []record.UUID // one operation per member, or none
	transactions      []*RecoveredTransaction
	frames            map[record.NormalRef][]byte
	volatile          []Equivalent // copies, and what readLineages handed on
	places            []Equivalent // the places this recovery kept, see Volatile
	unledgered        []record.Hash
	own               []OwnWrite
	others            []OwnWrite               // of the other origins; no image has them yet
	checkpointEffects int                      // number of effects through the verified checkpoint
	checkpointAt      int                      // the predecessor that it is of
	highest           []record.AuthoritySerial // of each predecessor, chosen or not
	alive             []record.MixedAlive      // the nodes with a trace under each predecessor
	below             *record.MixedChain       // what RecoverInput.Start says
	start             *Start                   // RecoverInput.Start
	last              decision                 // see LastDecided
	rows              bool                     // its authorities say that operations have rows (record.Operations)
}

// Transactions lists every claimed transaction in the closure's order.
func (r *Recovered) Transactions() []RecoveredTransaction {
	out := make([]RecoveredTransaction, 0, len(r.transactions))
	for _, t := range r.transactions {
		out = append(out, *t)
	}
	return out
}

// Visible lists the terminal COMMITTED transactions in the closure's order.
// Their effects over the first baseline are the successor's starting view; those below a
// Start are in its images and not listed. A
// COMMIT without a result is not among them: a reader may have seen it, so the
// successor must not serve before it has published it again.
func (r *Recovered) Visible() []RecoveredTransaction {
	return slices.DeleteFunc(r.Transactions(), func(t RecoveredTransaction) bool {
		return t.below || t.Outcome == nil || t.Outcome.Outcome != record.TxnCommitted
	})
}

// Operations lists the operations the successor issues again. It is their
// origin, so its Origin must own them.
func (r *Recovered) Operations() []record.UUID {
	out := slices.Clone(r.affinity)
	for _, s := range r.sessions {
		out = append(out, s.operation)
		for _, f := range s.floors {
			out = append(out, f.operation)
		}
		if s.closed != nil {
			out = append(out, *s.closed)
		}
	}
	for _, t := range r.transactions {
		if t.Outcome == nil {
			out = append(out, t.Operation)
		}
	}
	return out
}

// Sessions lists every session, CLOSED ones included.
func (r *Recovered) Sessions() []fsapi.SessionID {
	var out []fsapi.SessionID
	for _, s := range r.sessions {
		out = append(out, s.id)
	}
	return out
}

// Affine reports that the closure's affinity was complete, so that the
// successor protects it again itself.
func (r *Recovered) Affine() bool { return len(r.affinity) > 0 }

// Volatile lists the equivalents the history rests on. Each also has what the
// node's journal holds beyond the copy, a choice that M had not accepted, since
// the successor's baseline includes it: a later recovery from these alone reads
// the same history.
//
// The order is part of it (W1 of the review of O1 to O3): every copy comes before every
// record of a place (Equivalent.EndsAt), and whoever keeps them writes them in this
// order, each durable before the next, or all as one. A place says that a recovery ended
// there. Without the copy that it decided from, a later recovery over a disk that lost a
// choice would wait for ever, though nothing shows that the successor ever served. A
// beginning of the list has no place without its copies.
//
// Copies of an authority at or below a Start are listed as they were given and are not
// completed. They must not replace a copy that is kept already.
func (r *Recovered) Volatile() []Equivalent {
	out := slices.Concat(r.volatile, r.places)
	slices.SortStableFunc(out, func(a, b Equivalent) int { return cmp.Compare(btoi(a.EndsAt != nil), btoi(b.EndsAt != nil)) })
	return out
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Baseline is what the successor's chain binds: the hash of this history. The order and the
// memory roles of a closure that resumes it are made with it (sequencer.Config.Baseline,
// memory.Config.Baseline).
func (r *Recovered) Baseline() record.Hash { return r.baseline }

// Generation is the highest visibility generation of the history. The Base of the
// successor's Order is not below it.
func (r *Recovered) Generation() uint64 { return r.generation }

// Unledgered lists the authorities, oldest first, of which nobody had the sequencer's
// ledger: its node's sealed disk was not handed in, and not every origin had the copy of its
// memory holder. The recovery did not wait for it. But if an origin's disk lost its end too,
// an answered transaction can be missing without an error, so the operator must hear of it.
func (r *Recovered) Unledgered() []record.Hash { return slices.Clone(r.unledgered) }

// OwnWrites lists the chosen ordinary writes of A's own of every authority, in the order of
// their slots. Empty unless RecoverInput.OwnWrites. No image of fsservice has them yet.
func (r *Recovered) OwnWrites() []OwnWrite { return slices.Clone(r.own) }

// OthersWrites lists the chosen ordinary writes of the other origins of every authority,
// in the order of their slots, each with its Origin. Empty unless RecoverInput.OthersWrites.
// The COMMITs among them are in Effects, each at its place (slice 5b).
func (r *Recovered) OthersWrites() []OwnWrite { return slices.Clone(r.others) }

// lineage is one authority's chain as the evidence shows it.
type lineage struct {
	hash             record.Hash
	authority        record.NormalAuthority
	grants           map[record.NormalRef]grant
	chosen           map[record.NormalRef]record.NormalRef // a grant's choice
	choices          []selection.Choice
	results          []selection.Result
	resultSelections map[record.NormalRef]record.SelectedRef // by result frame, only for a checkpoint proof
	through          map[record.OriginStream]record.NormalRef
	ends             []selection.End  // the journals of its slots
	disks            []selection.Disk // of the witnesses
	ledger           []grant          // on the disk of its sequencer
	cut              []selection.Slot
	verdicts         []selection.TxnVerdict
	decided          decision
	lost             bool         // see RecoverInput.Lost
	givenUp          *record.UUID // the node given up beside an A that lives, see RecoverInput.LostPartners and LostThirds
	later            []*lineage   // the authorities after it
	all              []*lineage
	streams          []record.OriginStream // with a frame of any kind in a journal or copy
	// See certificate.go: A's certificates by their grant, the nodes whose journal they
	// stand for, the choices taken from them, and the first grant of such a node without one.
	certificates map[record.NormalRef][]certificate
	certified    map[record.UUID]bool
	selections   []selection.Selection
	uncertified  *grant
	journals     map[record.UUID][][]byte // each node's own frames of this authority's slots
	endsAt       *uint64                  // the first Equivalent.EndsAt of the copies for this authority
	// The serial of the slot of each fragment, choice and result that was read, chosen or
	// not, decided or lost: what a source cut inside the authority may not take in.
	frames map[record.NormalRef]uint64
	from   *inside                   // what a start inside c says of it, nil without one
	shorts []short                   // the disks that end below from's source cuts
	opened []record.MixedOpened      // the sessions that c opened, also below from
	behind map[record.NormalRef]bool // the frames of slots above the cut, only in what upTo returns
}

// Recover resolves every slot of every authority from the origins' durable
// journals and folds the authorities into one history. It reads all of them
// because a successor protects adopted records again one by one: after a crash
// in between, its chain alone shows a bound transaction without a decision
// where an older chain holds the durable COMMIT.
//
// A's grant ledger is needed for that last part only. Every selected slot has a durable choice
// that encloses its exact grant, and a grant names its predecessor, so with
// all admitted origins read the chosen slots are complete exactly when they
// have no gap. A later grant without a choice, and that there is no later one that
// a lost end took along, is never the origin's word alone: see witness.go.
func Recover(in RecoverInput) (*Recovered, error) {
	successor, err := record.NormalAuthorityHash(in.Successor)
	if err != nil {
		return nil, err
	}
	if in.Checkpoint != nil {
		if err := proveCheckpoint(*in.Checkpoint); err != nil {
			return nil, err
		}
	} else if in.Archives != nil || in.ArchiveThrough != nil {
		return nil, fmt.Errorf("%w: archives without a mixed checkpoint", ErrContradiction)
	}
	r := &Recovered{successor: successor, baseline: in.Baseline, frames: map[record.NormalRef][]byte{}}
	if in.Start != nil {
		if in, err = r.begin(in); err != nil {
			return nil, err
		}
	}
	if in.ReplayArchive {
		in.Journals, err = in.replayArchive()
		if err != nil {
			return nil, err
		}
	}
	chains, copies, err := readLineages(in)
	if err != nil {
		return nil, err
	}
	first := len(r.predecessors)
	r.volatile = append(r.volatile, copies...)
	if in.Checkpoint != nil && !slices.ContainsFunc(chains, func(c *lineage) bool { return c.hash == in.Checkpoint.Manifest.Authority }) {
		return nil, fmt.Errorf("%w: checkpoint of an authority that was never installed before", ErrContradiction)
	}
	for i, c := range chains {
		next := in.Successor
		if i+1 < len(chains) {
			next = chains[i+1].authority
		}
		c.later = chains[i+1:]
		if err := r.addAuthority(in, c, next); err != nil {
			return nil, err
		}
		if in.Checkpoint != nil && in.Checkpoint.Manifest.Authority == c.hash {
			check := func() error { return r.checkCheckpoint(in, c) }
			if c.inside(in) {
				check = func() error { return r.checkInside(in, chains, i) }
			}
			if err := check(); err != nil {
				return nil, err
			}
			r.checkpointAt = first + i
		}
	}
	return r, r.close()
}

// addAuthority resolves one predecessor against the history up to its start.
func (r *Recovered) addAuthority(in RecoverInput, c *lineage, next record.NormalAuthority) error {
	if err := succeeds(c.authority, next); err != nil {
		return err
	}
	if err := c.covered(in); err != nil {
		return err
	}
	if err := errors.Join(c.checkLost(in), c.checkGivenUp(in)); err != nil {
		return err
	}
	if err := c.shorter(in); err != nil {
		return err
	}
	if err := c.certify(in); err != nil {
		return err
	}
	if err := c.rests(); err != nil {
		return err
	}
	if c.unledgered(in) {
		r.unledgered = append(r.unledgered, c.hash)
	}
	if err := c.resolve(in, r.baseline); err != nil {
		return err
	}
	if err := r.fold(c); err != nil {
		return err
	}
	r.ownWrites(c)
	if err := c.reaches(); err != nil {
		return err
	}
	copies, places := c.keeps(in)
	r.volatile, r.places = append(r.volatile, copies...), append(r.places, places...)
	r.pass(c)
	return nil
}

// pass goes on to the authority after c, whose cut r has folded.
func (r *Recovered) pass(c *lineage) {
	r.baseline = c.digest(r.baseline)
	r.predecessors = append(r.predecessors, c.hash)
	r.highest = append(r.highest, record.AuthoritySerial{Authority: c.hash, Serial: c.highest()})
	r.alive = append(r.alive, c.traces())
	r.last = c.decided
}

func (c *lineage) cover(ref record.NormalRef) {
	if ref.Sequence > c.through[ref.Stream].Sequence {
		c.through[ref.Stream] = ref
	}
}

// succeeds checks that b may follow a: the same closure, no older installation
// and a new epoch on every member, so that no stream position or slot of a can
// come back in b. A takeover changes no membership, so it keeps the registry revision. The sequencer may stay the same launch (a new partner).
func succeeds(a, b record.NormalAuthority) error {
	valid := a.Cluster == b.Cluster && a.Registry == b.Registry && a.Closure == b.Closure && len(a.Volumes) == len(b.Volumes)
	if !valid {
		return fmt.Errorf("%w: the authorities are not of one closure", ErrContradiction)
	}
	valid = a.RegistryRevision <= b.RegistryRevision && a.ManifestVersion <= b.ManifestVersion
	for i := range a.Volumes {
		valid = valid && a.Volumes[i].Volume == b.Volumes[i].Volume && a.Volumes[i].Epoch < b.Volumes[i].Epoch
	}
	if !valid {
		return fmt.Errorf("%w: an authority does not follow the one before it", ErrContradiction)
	}
	return nil
}

// resolve selects the authority's cut and each transaction's verdict in it. Every grant
// goes through Select, but a slot that nobody chose is left out of the cut: it is the last
// one, and a later recovery need not know its grant.
//
// If that last slot is all that waits, it need not be asked again when a later authority was
// started from this chain without it.
func (c *lineage) resolve(evidence RecoverInput, baseline record.Hash) error {
	err := c.choose(evidence, baseline, nil)
	open, one := c.open()
	if !errors.Is(err, ErrWaiting) {
		return err
	}
	if one && c.choose(evidence, baseline, &open) == nil && c.decidedLater(c.digest(baseline)) {
		return nil
	}
	c.cut, c.verdicts = nil, nil
	return c.waitsForDisk(err)
}

// choose is resolve for all grants but without.
func (c *lineage) choose(evidence RecoverInput, baseline record.Hash, without *record.NormalRef) error {
	in := selection.Input{Base: c.base(), Choices: c.choices, Selections: c.selections, Results: c.results, Frontier: selection.Frontier{Through: c.base(), Basis: selection.FrontierSurvey}}
	last := map[record.Launch]uint64{}
	phases, err := c.granted(evidence, baseline, without, &in, last)
	if err != nil {
		return err
	}
	for _, g := range c.ledger {
		if err := g.restsOn(baseline); err != nil {
			return err
		}
		if _, known := c.grants[g.ref]; !known && (without == nil || g.ref != *without) {
			in.Frontier.Through = max(in.Frontier.Through, g.header.Slot.Serial)
			last[g.header.OriginLaunch] = max(last[g.header.OriginLaunch], g.header.Slot.Serial)
			in.Grants = append(in.Grants, unchosen(g))
		}
	}
	gone, err := c.survey(evidence, &in)
	if err != nil {
		return err
	}
	closeOrigins(&in, last, gone)
	c.withoutA(&in)
	c.besideA(&in)
	for stream, ref := range c.through {
		in.Sources = append(in.Sources, record.SourceCoverage{Stream: stream, Holder: ref.Creator, Through: ref.Sequence, Last: ref})
	}
	d := selection.Select(in)
	if err := blocked(d.Blocks, d.Quarantined()); err != nil {
		return err
	}
	all := slices.Clone(d.Cut)
	d.Cut = slices.DeleteFunc(d.Cut, func(s selection.Slot) bool { return s.Basis == selection.BasisClosedAbsence })
	t := selection.SelectTransactions(selection.TxnInput{Base: c.base(), Cut: d.Cut, Phases: phases})
	if err := blocked(t.Blocks, t.Quarantined()); err != nil {
		return err
	}
	in.Authority = c.hash
	c.decided = decision{in, all}
	c.cut, c.verdicts = d.Cut, t.Transactions
	return nil
}

// ownWrite reports that g is an ordinary write of A's own under c: its origin is the
// sequencer's launch and its memory holder the partner, as the slot rule has it for O=A.
// Only such a one is read (part 9 of the transactions, item 5).
func (c *lineage) ownWrite(g grant) bool {
	_, ordinary := g.rec.Payload.(record.NormalGrant)
	return ordinary && g.header.OriginLaunch == c.authority.Sequencer && g.header.Recipient == c.authority.OwnerPartner
}

// othersWrite reports that g is an ordinary write of another origin under c: its origin is
// not the sequencer's launch and its memory holder is the sequencer, as the slot rule has it
// for O != A (part 10 of the transactions, item 2).
func (c *lineage) othersWrite(g grant) bool {
	_, ordinary := g.rec.Payload.(record.NormalGrant)
	return ordinary && g.header.OriginLaunch != c.authority.Sequencer && g.header.Recipient == c.authority.Sequencer
}

// ownWrites notes the chosen ordinary writes of c's cut, in the order of the slots: A's own
// and, apart from them, those of the other origins. COMMIT if the slot's outcome is, else
// DECLINE. A grant that nobody chose is no write.
func (r *Recovered) ownWrites(c *lineage) {
	r.rows = c.authority.NamesObjects()
	for _, slot := range c.cut {
		g := c.grants[slot.Grant]
		own := c.ownWrite(g)
		if _, chosen := c.chosen[slot.Grant]; !chosen || !own && !c.othersWrite(g) {
			continue
		}
		p := g.rec.Payload.(record.NormalGrant)
		w := OwnWrite{Authority: c.hash, Serial: slot.Serial, Grant: slot.Grant, Operation: g.rec.Operation, Commit: slot.Outcome == selection.OutcomeCommit,
			Volume: p.Origin.Volume, Mutation: p.Mutation, Origin: g.header.OriginLaunch, at: place{len(r.predecessors), slot.Serial}}
		if i := slices.IndexFunc(c.results, func(x selection.Result) bool { return x.Grant == slot.Grant }); i >= 0 {
			w.Result = &c.results[i].Ref
		}
		if w.Value = p.Result; !w.Commit {
			w.Value = p.NoEffectResult
		}
		if own {
			r.own = append(r.own, w)
		} else {
			r.others = append(r.others, w)
		}
	}
}

// granted puts every grant of the journals but without into in, and returns the phases of
// the chosen ones. last gets each origin's highest serial. A chosen grant that this engine
// cannot resume is refused: an ordinary write unless it is A's own and the evidence reads those.
func (c *lineage) granted(evidence RecoverInput, baseline record.Hash, without *record.NormalRef, in *selection.Input, last map[record.Launch]uint64) (phases []selection.TxnPhase, err error) {
	for ref, g := range c.grants {
		if without != nil && ref == *without {
			continue
		}
		h := g.header
		in.Frontier.Through = max(in.Frontier.Through, h.Slot.Serial)
		last[h.OriginLaunch] = max(last[h.OriginLaunch], h.Slot.Serial)
		if err := g.restsOn(baseline); err != nil {
			return nil, err
		}
		if _, ok := c.chosen[ref]; !ok {
			in.Grants = append(in.Grants, unchosen(g))
			continue
		}
		switch g.rec.Payload.(type) {
		case record.TxnHome, record.TxnLifetime:
			return nil, fmt.Errorf("%w: kind %d", ErrUnsupported, ref.Kind)
		case record.NormalGrant:
			if read := evidence.OwnWrites && c.ownWrite(g) || evidence.OthersWrites && c.othersWrite(g); !read {
				return nil, fmt.Errorf("%w: ordinary operation", ErrUnsupported)
			}
			in.Grants = append(in.Grants, unchosen(g)) // no phase: its choice alone decides it
			continue
		}
		sg, phase, _ := selection.PhaseOf(ref, g.rec)
		in.Grants, phases = append(in.Grants, sg), append(phases, phase)
	}
	return phases, nil
}

// restsOn refuses a grant that names another history than the one recovered before its
// authority. It needs no choice for that: its sequencer started from the history it names.
func (g grant) restsOn(baseline record.Hash) error {
	if g.header.Baseline != baseline {
		return fmt.Errorf("%w: serial %d rests on another history than the one recovered before it", ErrContradiction, g.header.Slot.Serial)
	}
	return nil
}

// unchosen is a grant as Select takes it, of whatever kind.
func unchosen(g grant) selection.Grant {
	out := selection.Grant{Ref: g.ref, Serial: g.header.Slot.Serial, Origin: g.header.OriginLaunch, Dependencies: g.header.Dependencies}
	if p := g.header.Predecessor; p != nil {
		out.Predecessor = p.Slot.Serial
	}
	return out
}

func blocked(blocks []selection.Block, quarantined bool) error {
	if len(blocks) == 0 {
		return nil
	}
	kind := ErrWaiting
	if quarantined {
		kind = ErrContradiction
	}
	return fmt.Errorf("%w: serial %d: %s: %s", kind, blocks[0].Serial, blocks[0].Reason, blocks[0].Detail)
}

// digest is the Baseline of the next authority's chain: this chain's baseline
// and every slot with its outcome. A later recovery computes it again, so
// evidence that was lost, rolled back or added since is found.
//
// It is a chain with a link for each slot, so that the digest at a slot is all that one needs
// to go on behind it (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 3).
func (c *lineage) digest(baseline record.Hash) record.Hash {
	if c.from != nil {
		return digestSlots(c.from.history, c.cut)
	}
	h := record.Hash(sha256.Sum256(slices.Concat([]byte("homelabfs transaction lineage 2\x00"), baseline[:], c.hash[:])))
	return digestSlots(h, c.cut)
}

// digestSlots goes on from h, the digest at the slot before the first of cut.
func digestSlots(h record.Hash, cut []selection.Slot) record.Hash {
	for _, slot := range cut {
		link := slices.Concat([]byte("homelabfs transaction slot\x00"), h[:], binary.BigEndian.AppendUint64(nil, slot.Serial), slot.Grant.SHA256[:], []byte{byte(slot.Outcome)})
		h = sha256.Sum256(link)
	}
	return h
}

// fold adds one later authority's cut to the history.
func (r *Recovered) fold(c *lineage) error {
	members := map[record.UUID]record.UUID{}
	for _, slot := range c.cut {
		g := c.grants[slot.Grant]
		switch p := g.rec.Payload.(type) {
		case record.TxnViewBarrier: // counted even if declined: never reused
			r.generation = max(r.generation, p.Generation)
		case record.TxnSession:
			if slot.Outcome == selection.OutcomeCommit {
				if err := r.addSession(p, g.rec.Operation); err != nil {
					return err
				}
				if p.State == record.TxnSessionOpen {
					c.opened = append(c.opened, record.MixedOpened{Operation: g.rec.Operation, Frame: slot.Grant})
				}
			}
		case record.TxnFloor:
			if slot.Outcome != selection.OutcomeCommit {
				continue
			}
			open, ok := c.session(p.Session, r)
			if !ok {
				return fmt.Errorf("%w: a floor without its session", ErrWaiting)
			}
			if err := r.addFloor(open.id, p, g.rec.Operation); err != nil {
				return err
			}
		case record.TxnAffinity:
			if slot.Outcome == selection.OutcomeCommit {
				members[slot.Grant.Stream.Volume] = g.rec.Operation
			}
		}
	}
	if len(r.affinity) == 0 && len(members) == len(c.authority.Volumes) {
		for _, v := range c.authority.Volumes {
			r.affinity = append(r.affinity, members[v.Volume])
		}
	}
	for _, v := range c.verdicts {
		if v.Action == selection.TxnNone {
			continue
		}
		if err := r.transaction(c, v); err != nil {
			return fmt.Errorf("request %d: %w", v.ID.Request.Number, err)
		}
	}
	return nil
}

func sessionID(p record.TxnSession) fsapi.SessionID {
	return fsapi.SessionID{Principal: p.Principal, Anchor: p.Anchor, Nonce: p.Nonce}
}

// addSession folds an OPEN record or a tombstone. The successor repeats both
// with the same operation.
func (r *Recovered) addSession(p record.TxnSession, operation record.UUID) error {
	id := sessionID(p)
	i := slices.IndexFunc(r.sessions, func(s recoveredSession) bool { return s.id == id })
	if p.State == record.TxnSessionOpen {
		if i < 0 {
			r.sessions = append(r.sessions, recoveredSession{id: id, operation: operation, creds: p.Credentials})
		} else if r.sessions[i].operation != operation {
			return fmt.Errorf("%w: a session was opened twice", ErrContradiction)
		}
		return nil
	}
	if i < 0 || r.sessions[i].floor() != p.Floor || r.sessions[i].closed != nil && *r.sessions[i].closed != operation {
		return fmt.Errorf("%w: a CLOSED session that its floors do not lead to", ErrContradiction)
	}
	r.sessions[i].closed = &operation
	return nil
}

// addFloor folds one floor: the next one of its session, or the repeat of one
// that an earlier authority protected.
func (r *Recovered) addFloor(id fsapi.SessionID, p record.TxnFloor, operation record.UUID) error {
	i := slices.IndexFunc(r.sessions, func(s recoveredSession) bool { return s.id == id })
	if i < 0 {
		return fmt.Errorf("%w: a floor without its session", ErrContradiction)
	}
	s, f := &r.sessions[i], recoveredFloor{operation: operation, previous: p.PreviousFloor, floor: p.NewFloor}
	switch {
	case slices.Contains(s.floors, f):
	case s.closed == nil && f.previous == s.floor() && f.floor > f.previous:
		s.floors = append(s.floors, f)
	default:
		return fmt.Errorf("%w: floor %d does not follow floor %d", ErrContradiction, f.floor, s.floor())
	}
	return nil
}

// transaction folds one authority's verdict into the request's history. What
// an older authority decided stays; the same content may only appear again.
func (r *Recovered) transaction(c *lineage, v selection.TxnVerdict) error {
	claim := c.grants[*v.Claim]
	content := claim.rec.Payload.(record.TxnClaim)
	i := slices.IndexFunc(r.transactions, func(t *RecoveredTransaction) bool { return t.ID.Request == v.ID.Request })
	if i < 0 {
		// The reservation encloses a transaction, so nothing follows an open one.
		if n := len(r.transactions); n > 0 && r.transactions[n-1].Outcome == nil {
			return fmt.Errorf("%w: claimed behind an open transaction", ErrContradiction)
		}
		if r.retiredBelow(v.ID.Request) {
			return fmt.Errorf("%w: a claim of a request that is retired below the start", ErrContradiction)
		}
		i = len(r.transactions)
		defer func() { r.transactions[i].claimed = place{len(r.predecessors), claim.header.Slot.Serial} }()
		r.transactions = append(r.transactions, &RecoveredTransaction{ID: v.ID, Original: content.Original, Creds: content.Credentials, Operation: claim.rec.Operation, Origin: claim.header.OriginLaunch, claim: claim.raw})
	}
	t := r.transactions[i]
	if t.ID != v.ID || t.Operation != claim.rec.Operation || !reflect.DeepEqual(t.Original, content.Original) || !reflect.DeepEqual(t.Creds, content.Credentials) {
		return fmt.Errorf("%w: another claim for the same identity", ErrContradiction)
	}
	if t.Outcome != nil {
		return fmt.Errorf("%w: phases after its result", ErrContradiction)
	}
	term := v.Term
	if v.Action == selection.TxnAbort {
		term-- // the term proposed for the abort, not one that exists
	}
	t.Term = max(t.Term, term)
	if err := t.bind(c, v, len(r.predecessors)); err != nil {
		return err
	}
	if v.Decision != nil {
		if err := t.decide(c, v); err != nil {
			return err
		}
	}
	switch {
	case v.Result != nil:
		return r.terminal(c, t, *v.Result)
	case t.Action == selection.TxnResume:
	case t.bound:
		t.Action, t.Code = selection.TxnAbort, uint16(fsapi.AuthorityUnavailable)
	default:
		t.Action = selection.TxnContinue
	}
	return nil
}

func (t *RecoveredTransaction) bind(c *lineage, v selection.TxnVerdict, chain int) error {
	for _, ref := range v.Retained {
		b, ok := c.grants[ref].rec.Payload.(record.TxnBind)
		if !ok {
			continue
		}
		plan := Plan{Participants: b.Participants, Intent: b.Intent, Authorizations: b.Authorizations}
		plan.Source, plan.Replacement = intentObjects(b.Intent)
		if t.bound {
			old := t.Plan
			old.Redo = nil
			if !reflect.DeepEqual(old, plan) {
				return fmt.Errorf("%w: another bind for the same identity", ErrContradiction)
			}
			continue
		}
		t.bound, t.planned, t.Plan = true, chain, plan
	}
	return nil
}

// intentObjects names the outcome's source and replaced object of an intent.
func intentObjects(i record.Intent) (record.ObjectID, *record.ObjectID) {
	switch a := i.Arguments.(type) {
	case record.Rename:
		if a.Noop || a.Replaced == nil {
			return a.Source, nil
		}
		replaced := *a.Replaced
		return a.Source, &replaced
	case record.Link:
		return a.Source, nil
	}
	return record.ObjectID{}, nil
}

func (t *RecoveredTransaction) decide(c *lineage, v selection.TxnVerdict) error {
	d := c.grants[*v.Decision].rec.Payload.(record.TxnDecision)
	commit := d.Outcome == record.TxnCommit
	redo := map[record.UUID]record.Redo{}
	if commit {
		for _, p := range d.Prepares {
			redo[p.Volume] = c.grants[p.Prepared].rec.Payload.(record.TxnPrepared).Redo
		}
	}
	if t.Action != selection.TxnResume {
		t.Action, t.Commit, t.Code = selection.TxnResume, commit, d.Code
		if commit {
			t.Plan.Redo = redo
		}
		return nil
	}
	same := t.Commit == commit && t.Code == d.Code && len(redo) == len(t.Plan.Redo)
	for volume, x := range redo {
		a, errA := record.TxnRedoDigest(x)
		b, errB := record.TxnRedoDigest(t.Plan.Redo[volume])
		same = same && errA == nil && errB == nil && a == b
	}
	if !same {
		return fmt.Errorf("%w: a later authority decided differently", ErrContradiction)
	}
	return nil
}

// terminal keeps the result and the frames its receipt is read from.
func (r *Recovered) terminal(c *lineage, t *RecoveredTransaction, ref record.NormalRef) error {
	result := c.grants[ref].rec.Payload.(record.TxnResult)
	outcome := result.Outcome
	if t.Action == selection.TxnResume && (outcome.Outcome == record.TxnCommitted) != t.Commit || t.Action == selection.TxnAbort && outcome.Outcome != record.TxnAborted {
		return fmt.Errorf("%w: the result reverses an older decision", ErrContradiction)
	}
	t.Action, t.Outcome, t.Result = selection.TxnKeep, &outcome, ref
	t.at = place{len(r.predecessors), c.grants[ref].header.Slot.Serial}
	r.frames[ref] = c.grants[ref].raw
	if result.Complete != nil {
		complete := c.grants[*result.Complete]
		decision := complete.rec.Payload.(record.TxnComplete).Decision
		r.frames[complete.ref], r.frames[decision] = complete.raw, c.grants[decision].raw
	}
	return nil
}

// behindOpen refuses an ordinary write behind the claim of t, if t is still open
// (V1 of part 10 of the transactions, item 3). A's own writes and those of the
// other origins follow the same rule:
//   - t has a COMMIT decision and no result: the successor publishes that COMMIT after its
//     start, and the write would come into the view before it. Under such a transaction A
//     answers every write UNAVAILABLE, so evidence that shows one is not built over.
//   - the write is under the authority of the claim: a run holds the closure, so there is
//     none; if the evidence shows one all the same, nothing is built over it.
//
// What is left stands: a write of any origin under a later authority behind a
// transaction without a COMMIT decision. That successor adopted the transaction as an
// ABORT and granted the write, which it does only once its first run is over; the run
// left no result, so it was taken back (part 6, item 3). The ABORT has no effect,
// whenever it is published, and this recovery's successor adopts it again. After that
// take-back A's own writes and C's may both stand behind the still-open transaction.
func (r *Recovered) behindOpen(t *RecoveredTransaction) error {
	if t.Outcome != nil {
		return nil
	}
	if err := writesBehind(t, r.own, "an own write of A"); err != nil {
		return err
	}
	return writesBehind(t, r.others, "an ordinary write of another origin")
}

// writesBehind refuses one origin's ordinary writes behind t by the V1 names.
func writesBehind(t *RecoveredTransaction, writes []OwnWrite, who string) error {
	for _, w := range writes {
		switch {
		case !t.claimed.before(w.at):
		case t.Commit:
			return fmt.Errorf("%w: %s behind the transaction of request %d, which has a COMMIT decision and no result", ErrUnsupported, who, t.ID.Request.Number)
		case w.at.chain == t.claimed.chain:
			return fmt.Errorf("%w: %s behind the open transaction of request %d", ErrUnsupported, who, t.ID.Request.Number)
		}
	}
	return nil
}

// close checks what the engine relies on.
func (r *Recovered) close() error {
	for _, t := range r.transactions {
		if err := r.behindOpen(t); err != nil {
			return err
		}
	}
	for _, t := range r.transactions {
		if t.Commit && t.Plan.Source == (record.ObjectID{}) {
			return fmt.Errorf("%w: intent %d", ErrUnsupported, t.Plan.Intent.Kind)
		}
		if t.Outcome == nil && t.Term >= math.MaxUint64-1 {
			return fmt.Errorf("%w: coordinator terms are exhausted", ErrUnsupported)
		}
		i := slices.IndexFunc(r.sessions, func(s recoveredSession) bool { return s.id == t.ID.Request.Session })
		if i < 0 {
			return fmt.Errorf("%w: a claim without its session", ErrWaiting)
		}
		if t.Outcome == nil && (r.sessions[i].closed != nil || t.ID.Request.Number <= r.sessions[i].floor()) {
			return fmt.Errorf("%w: an open request that is retired", ErrContradiction)
		}
		if t.Outcome == nil && t.Action != selection.TxnContinue && len(r.affinity) == 0 {
			return fmt.Errorf("%w: a bound transaction without the closure's affinity", ErrWaiting)
		}
	}
	return nil
}
