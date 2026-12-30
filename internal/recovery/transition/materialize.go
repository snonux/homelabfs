package transition

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Step codes of MATERIALIZING and INSTALLING used by the RC12 actions.
const (
	codeD2 uint16 = 18
	codeM1 uint16 = 81
	codeM2 uint16 = 82
	codeM3 uint16 = 83
	codeM4 uint16 = 84
	codeI1 uint16 = 97
	codeI2 uint16 = 98
)

// Hold reasons of the RC12 actions.
const (
	reasonPair     = "pair-unavailable"
	reasonOrder    = "order-partner-unavailable" // no eligible launch builds the one order
	reasonDistinct = "pair-not-distinct"
	reasonView     = "view-mismatch"
)

// ErrPlan reports a step asked before the step it depends on completed, or a
// recorded completion this action cannot read. It is an action defect.
var ErrPlan = errors.New("transition: step input not recorded")

// Recorded is the attempt log as the actions read it; *Log implements it.
// Actions read completed evidence of earlier steps from it and never write.
type Recorded interface{ Records() []Record }

// Key is a participant request's idempotency key (attempt, code, instance).
type Key struct {
	Attempt  record.UUID
	Code     uint16
	Instance record.UUID
}

func keyFor(r Request) Key {
	k := Key{Attempt: r.Attempt, Code: r.Step.Code}
	if r.Instance != nil {
		k.Instance = *r.Instance
	}
	return k
}

// Floor is what the closure recorded for one node before this attempt: its
// disk identity and durable source prefixes. A different disk identity never
// resets it: a shorter disk plus a new UUID is never eligibility.
type Floor struct {
	Node    record.UUID
	Disk    record.UUID
	Sources []record.SourceCoverage
}

// NodeStatus is a node's read-only status answer (M1): the actual incarnation
// that answered, its disk identity, RecoveryReady and its durable prefixes.
type NodeStatus struct {
	Launch  record.Launch
	Disk    record.UUID
	Ready   bool
	Sources []record.SourceCoverage
	// OneOrder is the launch's plain property that it builds both memory roles over one
	// order (Transactions part 6, item 1). Only MaterializeConfig.OneOrder reads it.
	OneOrder bool
}

// Graph is the complete selected graph L2 resolved, which M2 and M3 write:
// every frame (selected graph, payload bases, closed-frontier evidence,
// claims/results, retention obligations) and the NormalRecovery.
type Graph struct {
	Refs     []record.NormalRef
	Recovery record.NormalRecovery
}

// Receipt is a participant's answer to a durable write: the exact refs its
// actual incarnation Holder read back from durable storage, including its
// kind-10 Recovery frame. Applied is the received/applied maximum the node
// reports; it is never evidence of anything.
type Receipt struct {
	Holder   record.Launch
	Durable  []record.NormalRef
	Recovery *record.NormalRef
	Applied  uint64
}

// MaterializeNodes is the participant side of M1–M4. Write and View are
// idempotent by key: a resent key answers from persisted state. Status and
// Receipt are read-only.
type MaterializeNodes interface {
	Status(ctx context.Context, node record.UUID) (NodeStatus, error)
	Write(ctx context.Context, k Key, to record.Launch, g Graph) (Receipt, error)
	Receipt(ctx context.Context, k Key, to record.Launch) (Receipt, bool, error)
	View(ctx context.Context, k Key, to record.Launch) (record.Hash, error)
}

// GraphSource returns the attempt's selected graph (the L2 result).
type GraphSource interface {
	Graph(ctx context.Context, attempt record.UUID) (Graph, error)
}

// MaterializeConfig binds the Materializer. Candidates is the RC03 ranking of
// prospective members, best first; Floors the recorded per-node floors.
type MaterializeConfig struct {
	Log        Recorded
	Nodes      MaterializeNodes
	Graphs     GraphSource
	Candidates []record.UUID
	Floors     []Floor
	// OneOrder asks that the launch chosen as B says that it builds both memory roles over
	// one order (NodeStatus.OneOrder; Transactions part 6, items 1 and 8, 4d-5). False, the
	// default: the property is not read, and the pair is chosen as before. No daemon sets it.
	OneOrder bool
}

// Materialize implements Materializer (M1–M4).
type Materialize struct{ cfg MaterializeConfig }

var _ Materializer = (*Materialize)(nil)

// NewMaterialize validates the configuration.
func NewMaterialize(cfg MaterializeConfig) (*Materialize, error) {
	if cfg.Log == nil || cfg.Nodes == nil || cfg.Graphs == nil {
		return nil, errors.New("transition: incomplete materialize configuration")
	}
	return &Materialize{cfg: cfg}, nil
}

// Pair is the prospective A and distinct B. The spec chooses it at D1 and lets M1
// only confirm it (Takeover, part 3, T2); this code still chooses at M1.
type Pair struct{ A, B record.Launch }

// errPartnerScope refuses a PARTNER request: the RC12 actions implement the
// SEQUENCER/COLD scopes only, and RC02b's PARTNER scopes (A' = A, B'-only
// M4, I6–I10) differ.
func errPartnerScope(r Request) error {
	if r.Header.Trigger == TriggerPartner {
		return fmt.Errorf("%w: RC12 %s has no PARTNER scope", ErrPlan, r.Step.ID)
	}
	return nil
}

// Participants: M2 is A, M3 is B, M4 both.
func (m *Materialize) Participants(_ context.Context, r Request) ([]record.UUID, error) {
	if err := errPartnerScope(r); err != nil {
		return nil, err
	}
	p, err := recordedPair(m.cfg.Log)
	if err != nil {
		return nil, err
	}
	switch r.Step.Code {
	case codeM2:
		return []record.UUID{p.A.Node}, nil
	case codeM3:
		return []record.UUID{p.B.Node}, nil
	case codeM4:
		return []record.UUID{p.A.Node, p.B.Node}, nil
	}
	return nil, fmt.Errorf("transition: %s has no participants", r.Step.ID)
}

// Perform runs M1–M4.
func (m *Materialize) Perform(ctx context.Context, r Request) (Outcome, error) {
	if err := errPartnerScope(r); err != nil {
		return Outcome{}, err
	}
	switch r.Step.Code {
	case codeM1:
		return m.choosePair(ctx)
	case codeM2, codeM3:
		return m.write(ctx, r)
	case codeM4:
		return m.view(ctx, r)
	}
	return Outcome{}, fmt.Errorf("transition: materialize cannot run %s", r.Step.ID)
}

// Verify re-checks recorded evidence. M1 must decode to a distinct pair; M2
// and M3 re-read the receipt from the participant; M4 binds the pair launch
// and, once both completed, equal digests.
func (m *Materialize) Verify(ctx context.Context, r Request, ev []Evidence) (bool, error) {
	switch r.Step.Code {
	case codeM1:
		return m.verifyPair(ctx, ev)
	case codeM2, codeM3:
		return m.verifyWrite(ctx, r, ev)
	case codeM4:
		return m.verifyView(r, ev)
	}
	return false, nil
}

// choosePair picks the first two eligible candidates on distinct nodes, and asks no
// candidate behind them. With
// cfg.OneOrder B is an eligible one whose launch builds the one order (orderPair): a B
// without that property would give no word, and runs would stay off under the new
// authority for good.
func (m *Materialize) choosePair(ctx context.Context) (Outcome, error) {
	var ready []NodeStatus
	for _, node := range m.cfg.Candidates {
		if slices.ContainsFunc(ready, func(st NodeStatus) bool { return st.Launch.Node == node }) {
			continue
		}
		st, err := m.cfg.Nodes.Status(ctx, node)
		if err != nil {
			return Outcome{}, err
		}
		if m.eligible(node, st) {
			ready = append(ready, st)
		}
		if !m.cfg.OneOrder && len(ready) == 2 {
			break // as before the option: no further candidate is asked, so one that is down fails nothing
		}
	}
	if len(ready) < 2 {
		return Outcome{Hold: Waiting, Reason: reasonPair}, nil
	}
	a, b := 0, 1
	if m.cfg.OneOrder {
		if a, b = orderPair(ready); b < 0 {
			return Outcome{Hold: Waiting, Reason: reasonOrder}, nil
		}
	}
	return Outcome{Evidence: pairEvidence(Pair{A: ready[a].Launch, B: ready[b].Launch})}, nil
}

// orderPair chooses among at least two eligible launches. If two build the one order, the
// first of them is A and the second B: an A that does not build it leaves runs off, and
// must refuse a chain with phase slots (C1 of the review of 4d-5). If only one does, it is
// B, and A is the first of the others. b is -1 if none does.
func orderPair(ready []NodeStatus) (a, b int) {
	var can []int
	for i, st := range ready {
		if st.OneOrder {
			can = append(can, i)
		}
	}
	switch {
	case len(can) >= 2:
		return can[0], can[1]
	case len(can) == 0:
		return 0, -1
	case can[0] == 0:
		return 1, 0
	}
	return 0, can[0]
}

// verifyPair reads a recorded pair again: distinct nodes, and with cfg.OneOrder each of
// the two is the launch that answers now and still eligible, and B still says that it
// builds the one order (V1 of the review of 4d-5). Without the option no node is asked.
func (m *Materialize) verifyPair(ctx context.Context, ev []Evidence) (bool, error) {
	p, ok := decodePair(ev)
	if !ok || p.A.Node == p.B.Node {
		return false, nil
	}
	if !m.cfg.OneOrder {
		return true, nil
	}
	for _, l := range []record.Launch{p.A, p.B} {
		st, err := m.cfg.Nodes.Status(ctx, l.Node)
		if err != nil {
			return false, err
		}
		if st.Launch != l || !m.eligible(l.Node, st) || l == p.B && !st.OneOrder {
			return false, nil
		}
	}
	return true, nil
}

// eligible applies the M1 rule: an actual incarnation of the candidate node,
// RecoveryReady, and no recorded durable prefix of the node missing or
// shorter, whatever disk identity it now reports.
func (m *Materialize) eligible(node record.UUID, st NodeStatus) bool {
	if st.Launch.Node != node || !st.Launch.Incarnation.Valid() || !st.Disk.Valid() || !st.Ready {
		return false
	}
	for _, f := range m.cfg.Floors {
		if f.Node != node {
			continue
		}
		for _, want := range f.Sources {
			if !coveredBy(want, st.Sources) {
				return false
			}
		}
	}
	return true
}

func coveredBy(want record.SourceCoverage, have []record.SourceCoverage) bool {
	for _, h := range have {
		if h.Stream == want.Stream && h.Through >= want.Through {
			return true
		}
	}
	return false
}

// write sends M2 (A) or M3 (B) and checks the durable receipt.
func (m *Materialize) write(ctx context.Context, r Request) (Outcome, error) {
	to, err := m.target(r)
	if err != nil {
		return Outcome{}, err
	}
	if to == (record.Launch{}) {
		return Outcome{Hold: Quarantined, Reason: reasonDistinct}, nil
	}
	g, err := m.cfg.Graphs.Graph(ctx, r.Attempt)
	if err != nil {
		return Outcome{}, err
	}
	rc, err := m.cfg.Nodes.Write(ctx, keyFor(r), to, g)
	if err != nil {
		return Outcome{}, err
	}
	if !receiptCovers(rc, to, g) {
		return Outcome{Hold: Waiting, Reason: "receipt:" + r.Step.ID}, nil
	}
	return Outcome{Evidence: receiptEvidence(rc)}, nil
}

// target is the launch M2/M3 writes to; zero when the recorded pair is not
// distinct (B == A), which no write may proceed on.
func (m *Materialize) target(r Request) (record.Launch, error) {
	p, err := recordedPair(m.cfg.Log)
	if err != nil {
		return record.Launch{}, err
	}
	if p.A.Node == p.B.Node {
		return record.Launch{}, nil
	}
	to := p.A
	if r.Step.Code == codeM3 {
		to = p.B
	}
	if r.Instance == nil || *r.Instance != to.Node {
		return record.Launch{}, fmt.Errorf("%w: %s instance is not the recorded member", ErrPlan, r.Step.ID)
	}
	return to, nil
}

// receiptCovers is the M2/M3 evidence rule: the receipt comes from the exact
// incarnation of the pair and lists every graph ref and its own kind-10
// recovery frame as durable. Applied maxima are never consulted.
func receiptCovers(rc Receipt, to record.Launch, g Graph) bool {
	if rc.Holder != to || rc.Recovery == nil || rc.Recovery.Kind != record.NormalRecoveryKind || rc.Recovery.Creator != to ||
		!slices.Contains(rc.Durable, *rc.Recovery) {
		return false
	}
	for _, ref := range g.Refs {
		if !slices.Contains(rc.Durable, ref) {
			return false
		}
	}
	return true
}

func receiptEvidence(rc Receipt) []Evidence {
	return []Evidence{
		{Class: ClassFrame, Digest: rc.Recovery.SHA256, Locator: encodeRef(*rc.Recovery)},
		{Class: ClassAcknowledge, Digest: receiptDigest(rc), Locator: launchBytes(rc.Holder)},
	}
}

func (m *Materialize) verifyWrite(ctx context.Context, r Request, ev []Evidence) (bool, error) {
	to, err := m.target(r)
	if err != nil || to == (record.Launch{}) {
		return false, err
	}
	g, err := m.cfg.Graphs.Graph(ctx, r.Attempt)
	if err != nil {
		return false, err
	}
	rc, ok, err := m.cfg.Nodes.Receipt(ctx, keyFor(r), to)
	if err != nil || !ok || !receiptCovers(rc, to, g) {
		return false, err
	}
	return sameEvidence(ev, receiptEvidence(rc)), nil
}

// view runs M4 at one member: its view digest at the boundary must equal the
// other member's recorded digest once that one completed.
func (m *Materialize) view(ctx context.Context, r Request) (Outcome, error) {
	p, err := recordedPair(m.cfg.Log)
	if err != nil {
		return Outcome{}, err
	}
	to, ok := memberLaunch(p, r.Instance)
	if !ok {
		return Outcome{}, fmt.Errorf("%w: M4 instance is not a member", ErrPlan)
	}
	d, err := m.cfg.Nodes.View(ctx, keyFor(r), to)
	if err != nil {
		return Outcome{}, err
	}
	ev := ViewEvidence(to, d)
	if !m.viewsAgree(p, to, d) {
		return Outcome{Hold: Quarantined, Reason: reasonView}, nil
	}
	return Outcome{Evidence: ev}, nil
}

func (m *Materialize) viewsAgree(p Pair, self record.Launch, d record.Hash) bool {
	other := p.A
	if self == p.A {
		other = p.B
	}
	for _, e := range completed(m.cfg.Log, codeM4)[other.Node] {
		if e.Digest != d {
			return false
		}
	}
	return true
}

func (m *Materialize) verifyView(r Request, ev []Evidence) (bool, error) {
	p, err := recordedPair(m.cfg.Log)
	if err != nil {
		return false, err
	}
	to, ok := memberLaunch(p, r.Instance)
	if !ok || len(ev) != 1 || !bytes.Equal(ev[0].Locator, launchBytes(to)) {
		return false, nil
	}
	return m.viewsAgree(p, to, ev[0].Digest), nil
}

func memberLaunch(p Pair, instance *record.UUID) (record.Launch, bool) {
	switch {
	case instance == nil:
		return record.Launch{}, false
	case *instance == p.A.Node:
		return p.A, true
	case *instance == p.B.Node:
		return p.B, true
	}
	return record.Launch{}, false
}

// PairEvidence is that of M1 for a controller that has the pair since D1.
func PairEvidence(p Pair) []Evidence { return pairEvidence(p) }

// ReceiptEvidence is that of M2 and M3.
func ReceiptEvidence(rc Receipt) []Evidence { return receiptEvidence(rc) }

// ViewEvidence is that of M4 at one member.
func ViewEvidence(at record.Launch, view record.Hash) []Evidence {
	return []Evidence{{Class: ClassAcknowledge, Digest: view, Locator: launchBytes(at)}}
}

// pairEvidence encodes M1's choice as two acknowledgements, one per member:
// the locator is the member's actual launch and the digest binds its role
// and the whole pair.
func pairEvidence(p Pair) []Evidence {
	return []Evidence{
		{Class: ClassAcknowledge, Digest: pairDigest('A', p), Locator: launchBytes(p.A)},
		{Class: ClassAcknowledge, Digest: pairDigest('B', p), Locator: launchBytes(p.B)},
	}
}

func pairDigest(role byte, p Pair) record.Hash {
	b := append([]byte("hfs-rc12-pair\x00"), role)
	return sha256.Sum256(append(append(b, launchBytes(p.A)...), launchBytes(p.B)...))
}

// decodePair recovers the pair from M1's evidence, in either sorted order.
func decodePair(ev []Evidence) (Pair, bool) {
	if len(ev) != 2 {
		return Pair{}, false
	}
	x, okX := launchOf(ev[0].Locator)
	y, okY := launchOf(ev[1].Locator)
	if !okX || !okY {
		return Pair{}, false
	}
	for _, p := range []Pair{{x, y}, {y, x}} {
		if sameEvidence(SortEvidence(ev), SortEvidence(pairEvidence(p))) {
			return p, true
		}
	}
	return Pair{}, false
}

func recordedPair(log Recorded) (Pair, error) {
	ev, ok := completed(log, codeM1)[record.UUID{}]
	if !ok {
		return Pair{}, fmt.Errorf("%w: M1", ErrPlan)
	}
	p, ok := decodePair(ev)
	if !ok {
		return Pair{}, fmt.Errorf("%w: M1 evidence", ErrPlan)
	}
	return p, nil
}

// completed returns the COMPLETE evidence of one step by instance (zero for a
// central step).
func completed(log Recorded, code uint16) map[record.UUID][]Evidence {
	out := map[record.UUID][]Evidence{}
	for _, r := range log.Records() {
		if r.Type != TypeComplete || r.Step != code {
			continue
		}
		var id record.UUID
		if r.Instance != nil {
			id = *r.Instance
		}
		out[id] = r.Evidence
	}
	return out
}

func sameEvidence(a, b []Evidence) bool {
	return slices.EqualFunc(a, b, func(x, y Evidence) bool { return compareEvidence(x, y) == 0 })
}

func launchBytes(l record.Launch) []byte { return append(l.Node[:], l.Incarnation[:]...) }

func launchOf(b []byte) (record.Launch, bool) {
	var l record.Launch
	if len(b) != 32 {
		return l, false
	}
	copy(l.Node[:], b[:16])
	copy(l.Incarnation[:], b[16:])
	return l, l.Node.Valid() && l.Incarnation.Valid()
}

// receiptDigest binds the holder and the sorted durable refs.
func receiptDigest(rc Receipt) record.Hash {
	refs := slices.Clone(rc.Durable)
	slices.SortFunc(refs, func(a, b record.NormalRef) int { return bytes.Compare(encodeRef(a), encodeRef(b)) })
	b := append([]byte("hfs-rc12-receipt\x00"), launchBytes(rc.Holder)...)
	for _, r := range refs {
		b = append(b, encodeRef(r)...)
	}
	return sha256.Sum256(b)
}

// encodeRef is the fixed 178-byte NormalRef layout of the wire format.
func encodeRef(r record.NormalRef) []byte {
	s := r.Stream
	b := make([]byte, 0, 178)
	for _, u := range []record.UUID{s.Cluster, s.Volume, s.Generation, s.Configuration} {
		b = append(b, u[:]...)
	}
	b = binary.BigEndian.AppendUint64(b, s.Epoch)
	b = append(append(b, s.Origin[:]...), s.Journal[:]...)
	b = binary.BigEndian.AppendUint64(b, r.Sequence)
	b = append(b, launchBytes(r.Creator)...)
	b = binary.BigEndian.AppendUint16(b, r.Kind)
	return append(b, r.SHA256[:]...)
}

func decodeRef(b []byte) (record.NormalRef, bool) {
	var r record.NormalRef
	if len(b) != 178 {
		return r, false
	}
	u := func(i int) (x record.UUID) { copy(x[:], b[i:i+16]); return x }
	r.Stream = record.OriginStream{Cluster: u(0), Volume: u(16), Generation: u(32), Configuration: u(48),
		Epoch: binary.BigEndian.Uint64(b[64:]), Origin: u(72), Journal: u(88)}
	r.Sequence = binary.BigEndian.Uint64(b[104:])
	r.Creator = record.Launch{Node: u(112), Incarnation: u(128)}
	r.Kind = binary.BigEndian.Uint16(b[144:])
	copy(r.SHA256[:], b[146:])
	return r, true
}
