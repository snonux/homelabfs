package retention

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

var (
	nodeSeq = uid(0x70)
	lifeSeq = record.Launch{Node: nodeSeq, Incarnation: uid(0x71)}
	sA      = stream(nodeSeq) // the sequencer's stream of phase grants
	volHome = uid(0x11)       // a foreign home volume
)

func txnID(number uint64) record.TxnID {
	var id record.TxnID
	id.Request.Session.Anchor, id.Request.Number = volV, number
	return id
}

// phase is one phase grant at seq of A's stream, held durably by O's
// fragment at position at of sO.
func phase(kind uint16, seq, at uint64, payload any) TxnFrame {
	return TxnFrame{Grant: ref(sA, seq, lifeSeq, kind), Payload: payload, Holders: []record.NormalRef{ref(sO, at, lifeO, record.NormalFragmentKind)}}
}

// openTxn is transaction 1 PREPARED and undecided: claim at O:5, bind O:6,
// begin O:7, prepared O:9.
func openTxn() []TxnFrame {
	id := txnID(1)
	return []TxnFrame{
		phase(record.TxnClaimKind, 1, 5, record.TxnClaim{ID: id}),
		phase(record.TxnBindKind, 2, 6, record.TxnBind{ID: id}),
		phase(record.TxnBeginKind, 3, 7, record.TxnBegin{ID: id}),
		phase(record.TxnPreparedKind, 4, 9, record.TxnPrepared{ID: id}),
	}
}

func pinOf(t *testing.T, pins []Pin, cat Category, s record.OriginStream) Pin {
	t.Helper()
	for _, p := range pins {
		if p.Category == cat && p.Stream == s {
			return p
		}
	}
	t.Fatalf("no %v pin on stream of %x in %+v", cat, s.Origin[0], pins)
	return Pin{}
}

// An open transaction pins its claim and bind under RESULT and its begin
// and prepare under TRANSACTION, on the sequencer's stream and on the
// origin's stream that holds them, each from its first frame.
func TestTransactionPinsOpenTransaction(t *testing.T) {
	pins := TransactionPins(TxnPinInput{Frames: openTxn()})
	if got := pinOf(t, pins, CategoryResult, sO).From; got != 5 {
		t.Fatalf("result pin from %d, want 5", got)
	}
	if got := pinOf(t, pins, CategoryTransaction, sO).From; got != 7 {
		t.Fatalf("transaction pin from %d, want 7", got)
	}
	if pinOf(t, pins, CategoryResult, sA).From != 1 || pinOf(t, pins, CategoryTransaction, sA).From != 3 {
		t.Fatalf("sequencer stream pins %+v", pins)
	}
	if len(pins) != 4 || !slices.IsSortedFunc(pins, comparePin) {
		t.Fatalf("pins %+v", pins)
	}
	// The baseline never releases an open transaction.
	again := TransactionPins(TxnPinInput{Frames: openTxn(), Baseline: map[record.OriginStream]uint64{sO: 12, sA: 12}})
	if !slices.Equal(pins, again) {
		t.Fatalf("baseline released an open transaction: %+v", again)
	}
}

// The calculator keeps the origin's segments from the transaction's first
// pinned frame; without the pins the same input reclaims both closed
// segments.
func TestTransactionPinsHoldSegments(t *testing.T) {
	in := baseInput()
	if got := Calculate(in).Streams[0].ReclaimThrough; got != 8 {
		t.Fatalf("baseline reclaims through %d, want 8", got)
	}
	in.Pins = TransactionPins(TxnPinInput{Frames: openTxn()})
	r := Calculate(in)
	if r.Streams[0].Keep != 5 || r.Streams[0].ReclaimThrough != 4 || r.Streams[0].Blocked {
		t.Fatalf("stream %+v", r.Streams[0])
	}
}

// A terminal transaction is released only when the published baseline
// materializes every one of its frames.
func TestTransactionPinsTerminalNeedsBaseline(t *testing.T) {
	frames := append(openTxn(), phase(record.TxnResultKind, 5, 10, record.TxnResult{ID: txnID(1)}))
	if pins := TransactionPins(TxnPinInput{Frames: frames, Baseline: map[record.OriginStream]uint64{sO: 9, sA: 5}}); len(pins) != 4 {
		t.Fatalf("baseline below the result released pins: %+v", pins)
	}
	if pins := TransactionPins(TxnPinInput{Frames: frames, Baseline: map[record.OriginStream]uint64{sO: 10, sA: 5}}); len(pins) != 0 {
		t.Fatalf("materialized terminal transaction still pinned: %+v", pins)
	}
	// Another open transaction keeps its own pins.
	frames = append(frames, phase(record.TxnClaimKind, 6, 11, record.TxnClaim{ID: txnID(2)}))
	pins := TransactionPins(TxnPinInput{Frames: frames, Baseline: map[record.OriginStream]uint64{sO: 12, sA: 12}})
	if len(pins) != 2 || pinOf(t, pins, CategoryResult, sO).From != 11 {
		t.Fatalf("pins %+v", pins)
	}
}

// A prepare whose reference ledger names a foreign home, a home ledger and
// an object lifetime pin under HOME.
func TestTransactionPinsHome(t *testing.T) {
	id := txnID(1)
	object := record.ObjectID{Home: volV}
	foreign := record.Redo{Ledgers: []record.LedgerEdit{{Object: object, Add: []record.Reference{{Parent: record.ObjectID{Home: volHome}, Name: "n", EntryRevision: 1}}}}}
	local := record.Redo{Ledgers: []record.LedgerEdit{{Object: object, Add: []record.Reference{{Parent: record.ObjectID{Home: volV}, Name: "n", EntryRevision: 1}}}}}
	pins := TransactionPins(TxnPinInput{Frames: []TxnFrame{
		phase(record.TxnClaimKind, 1, 5, record.TxnClaim{ID: id}),
		phase(record.TxnPreparedKind, 2, 6, record.TxnPrepared{ID: id, Redo: local}),
		phase(record.TxnPreparedKind, 3, 8, record.TxnPrepared{ID: id, Redo: foreign}),
	}})
	if got := pinOf(t, pins, CategoryHome, sO).From; got != 8 {
		t.Fatalf("home pin from %d, want 8 (the foreign prepare only)", got)
	}
	// Home and lifetime records pin until the baseline materializes them.
	homes := []TxnFrame{phase(record.TxnHomeKind, 4, 3, record.TxnHome{}), phase(record.TxnLifetimeKind, 5, 4, record.TxnLifetime{Object: object})}
	pins = TransactionPins(TxnPinInput{Frames: homes, Baseline: map[record.OriginStream]uint64{sO: 3, sA: 4}})
	if len(pins) != 2 || pinOf(t, pins, CategoryHome, sO).From != 4 || pinOf(t, pins, CategoryHome, sA).From != 5 {
		t.Fatalf("home pins %+v", pins)
	}
}

// Negative: a NO_EFFECT phase has no obligation; a frame without a position
// gives a pin without a position, which blocks the stream.
func TestTransactionPinsNoEffectAndUnknownPosition(t *testing.T) {
	frames := openTxn()
	for i := range frames {
		frames[i].NoEffect = true
	}
	if pins := TransactionPins(TxnPinInput{Frames: frames}); len(pins) != 0 {
		t.Fatalf("NO_EFFECT phases pinned: %+v", pins)
	}
	frames = openTxn()
	frames[3].Holders[0].Sequence = 0
	in := baseInput()
	in.Pins = TransactionPins(TxnPinInput{Frames: frames})
	if r := Calculate(in); !r.Streams[0].Blocked || len(r.Streams[0].Reclaimable) != 0 {
		t.Fatalf("unknown position did not block: %+v", r.Streams[0])
	}
}

// The derived pins reach the closure checkpoint through the X01 mapping:
// HOME is tag 4, TRANSACTION tag 5 and RESULT tag 6; a category without a
// tag is refused.
func TestPinWire(t *testing.T) {
	want := map[Category]uint16{CategoryHome: 4, CategoryTransaction: 5, CategoryResult: 6}
	var reference record.Hash
	reference[0] = 0x44
	for cat, tag := range want {
		w, err := Pin{Category: cat, Stream: sO, From: 7, ID: "x"}.Wire(reference)
		if err != nil || w.Category != tag || w.Stream != sO || w.From != 7 || w.Reference != reference || w.Holder != nil {
			t.Fatalf("%v: %+v %v", cat, w, err)
		}
	}
	if _, err := (Pin{Category: CategoryWindow, Stream: sO, From: 7}).Wire(reference); err == nil {
		t.Fatal("window pin has a wire form")
	}
	if _, err := (Pin{Category: CategoryHome, Stream: sO}).Wire(reference); err == nil {
		t.Fatal("pin without a position has a wire form")
	}
}
