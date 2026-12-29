package placement

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// Participant errors. ErrUnreachable and ErrNotReady keep the step WAITING;
// ErrSuperseded (a higher promise or an adopted gate) ends the attempt.
var (
	ErrUnreachable = errors.New("placement: participant launch not reachable")
	ErrNotReady    = errors.New("placement: participant not ready")
	ErrSuperseded  = errors.New("placement: attempt superseded at the participant")
)

// Catchup is P1 at D: catch up V from a pinned closure checkpoint and follow
// the suffix under the predecessor.
type Catchup struct {
	Volume      record.UUID
	Predecessor record.Hash
}

// Receipt is D's durable receipt for the checkpoint and the suffix so far,
// from the incarnation Holder. Sources is the durable prefix of every copied
// stream.
type Receipt struct {
	Holder      record.Launch
	Volume      record.UUID
	Predecessor record.Hash
	Checkpoint  record.Hash
	Sources     []record.SourceCut
}

// Quiesce is I6 at A: stop grants of all origins for the attempt, whose
// reserved epoch orders it against other attempts.
type Quiesce struct {
	Attempt     record.UUID
	Epoch       uint64
	Predecessor record.Hash
}

// Quiesced is A's acknowledgement: its issued frontier, one selected cut per
// closure member (the boundary b once every old slot is published) and the
// origin of an unpublished outside-origin head slot, if any. It exists only
// once no slot of A's own is open: see settled.
type Quiesced struct {
	IssuedThrough uint64
	Boundary      []record.NormalCut
	Head          *record.UUID
}

// OriginClose is I7 at W, the origin of the unpublished head slot. The cuts of
// its answer reach IssuedThrough, the issued frontier of A's I6 answer.
type OriginClose struct {
	Attempt       record.UUID
	Origin        record.UUID
	IssuedThrough uint64
}

// ReadinessRequest is P2 at D: the kind-29 record through the boundary cut of
// V, holding at least Reserve bytes of capacity.
type ReadinessRequest struct {
	Attempt     record.UUID
	Volume      record.UUID
	Predecessor record.Hash
	Through     record.NormalCut
	Reserve     uint64
}

// PromiseRequest is I8: persist the attempt's promise over the predecessor.
type PromiseRequest struct {
	Predecessor record.NormalAuthority
	Promise     record.TransitionPromise
}

// Install is I3: the installation and the kind-28 graph that authorizes it.
type Install struct {
	Installation transition.Installation
	Manifest     record.PlacementTransition
	Graph        record.PlacementGraph
}

// Request is one participant request; exactly one field is set.
type Request struct {
	Catchup   *Catchup
	Quiesce   *Quiesce
	Close     *OriginClose
	Readiness *ReadinessRequest
	Promise   *PromiseRequest
	Manifest  *record.PlacementTransition
	Install   *Install
	Reverify  *record.Hash
	Serve     *record.NormalRef
}

// Answer is a participant's persisted answer to one idempotency key: the
// incarnation that answered, its acknowledgement digest, the frame it
// appended (P2, I8, I2) and the step's own content.
type Answer struct {
	Launch   record.Launch
	Digest   record.Hash
	Ref      *record.NormalRef
	Frame    []byte
	Quiesced *Quiesced
	Receipt  *Receipt
	Boundary []record.NormalCut
}

// Nodes is the participant side of P1, I6, I7, P2, I8, I2, I3, I5 and V1.
// Send is idempotent by key and addresses one exact launch; Answer reads the
// persisted answer of a key at a node without effect.
type Nodes interface {
	Send(ctx context.Context, k transition.Key, to record.Launch, r Request) (Answer, error)
	Answer(ctx context.Context, k transition.Key, node record.UUID) (Answer, bool, error)
}

// ackDigest binds a step code, the answering launch and the answer content.
func ackDigest(code uint16, l record.Launch, content any) record.Hash {
	body, err := json.Marshal(content)
	if err != nil {
		return record.Hash{}
	}
	b := binary.BigEndian.AppendUint16([]byte("hfs-em21-ack\x00"), code)
	b = append(append(b, l.Node[:]...), l.Incarnation[:]...)
	return sha256.Sum256(append(b, body...))
}

// operationFor derives the operation identity of the frame a key appends, so
// a resend after a lost answer names the same operation.
func operationFor(k transition.Key) record.UUID {
	b := binary.BigEndian.AppendUint16(append([]byte("hfs-em21-op\x00"), k.Attempt[:]...), k.Code)
	sum := sha256.Sum256(append(b, k.Instance[:]...))
	var u record.UUID
	copy(u[:], sum[:16])
	u[6], u[8] = u[6]&0x0f|0x40, u[8]&0x3f|0x80
	return u
}

// Gate is A's placement quiesce gate. I6 closes it for an attempt; only the
// V1 of the attempt holding it reopens it. An attempt with a higher reserved
// epoch adopts a closed gate (supersession); a lower or equal one is refused.
// Gate is in memory only and need not survive a restart of A: the authority
// names A's launch, so a restarted A grants nothing (Takeover, part 17).
type Gate struct {
	closed, served bool
	holder         record.UUID
	epoch          uint64
}

// Closed reports that grants of all origins are stopped.
func (g *Gate) Closed() bool { return g.closed }

// Quiesce closes the gate for attempt at its reserved epoch.
func (g *Gate) Quiesce(attempt record.UUID, epoch uint64) error {
	switch {
	case attempt == g.holder && epoch == g.epoch:
		return nil // resend; a gate its own V1 reopened stays open
	case epoch <= g.epoch:
		return ErrSuperseded
	}
	g.closed, g.served, g.holder, g.epoch = true, false, attempt, epoch
	return nil
}

// Open is V1: the holder reopens grants under its installed manifest.
func (g *Gate) Open(attempt record.UUID) error {
	switch {
	case attempt != g.holder || g.epoch == 0:
		if g.closed {
			return ErrSuperseded
		}
		return errors.New("placement: gate not held by this attempt")
	case g.served:
		return nil
	}
	g.closed, g.served = false, true
	return nil
}

// settled reports that A (node a) has no slot of its own open: the cuts reach
// the issued frontier, but for at most one head slot, which is then named with
// another origin and is I7's work.
func (q Quiesced) settled(a record.UUID) bool {
	top := highest(q.Boundary)
	if q.Head == nil {
		return top == q.IssuedThrough
	}
	return *q.Head != a && top <= q.IssuedThrough && q.IssuedThrough-top <= 1
}

// highest is the highest serial over the cuts of all member volumes.
func highest(cuts []record.NormalCut) uint64 {
	var out uint64
	for _, c := range cuts {
		out = max(out, c.Selected.Slot.Serial)
	}
	return out
}
