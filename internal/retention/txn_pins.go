package retention

import (
	"cmp"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Transaction pins (task SN24; docs/spec/Checkpoints.md E4, tags 4 HOME,
// 5 TRANSACTION and 6 RESULT). TransactionPins derives the pins of the
// all-origin transaction records (normal3 kinds 40-53) from verified frames.
// It is pure, like Calculate, and its pins are ordinary Calculate input.

// TxnFrame is one verified transaction phase grant. Holders are the origin
// frames that hold it durably (the fragment that encloses it, the choice and
// the result). NoEffect marks a slot selected NO_EFFECT: it has no effect and
// no obligation. A frame that is merely unresolved still pins.
type TxnFrame struct {
	Grant    record.NormalRef
	Payload  any
	Holders  []record.NormalRef
	NoEffect bool
}

// TxnPinInput is the survey of one closure's transaction frames. Baseline
// is, per stream, the sequence through which the published checkpoint
// baseline materializes terminal transaction state (its claim, ID, home and
// handle ledgers). A stream without an entry is not materialized at all.
type TxnPinInput struct {
	Frames   []TxnFrame
	Baseline map[record.OriginStream]uint64
}

// txnPinKey groups frames into one pin per category, stream and holder ID.
type txnPinKey struct {
	category Category
	stream   record.OriginStream
	id       string
}

type txnPinSet struct {
	from    map[txnPinKey]uint64
	unknown map[txnPinKey]bool
}

func (s *txnPinSet) add(cat Category, id string, refs []record.NormalRef) {
	for _, r := range refs {
		k := txnPinKey{cat, r.Stream, id}
		if r.Sequence == 0 {
			s.unknown[k] = true
		}
		if old, ok := s.from[k]; !ok || r.Sequence < old {
			s.from[k] = r.Sequence
		}
	}
}

// TransactionPins returns the HOME, TRANSACTION and RESULT pins:
//
//   - a transaction is released only when its TxnResult exists and every
//     one of its frames lies at or below Baseline; until then its claim, bind
//     and result pin under RESULT, its begins, prepares, decisions, installs,
//     barriers and completes under TRANSACTION, and a prepare whose reference
//     ledger names a foreign home also under HOME;
//   - session and floor records pin under RESULT, home ledgers and object
//     lifetimes under HOME, each until Baseline covers it;
//   - an affinity manifest is a MEMBERSHIP obligation and gives no pin here.
//
// Each pin keeps its stream from the first frame of its group. A frame
// without a position gives From 0, which blocks the stream in Calculate.
func TransactionPins(in TxnPinInput) []Pin {
	set := &txnPinSet{from: map[txnPinKey]uint64{}, unknown: map[txnPinKey]bool{}}
	byTxn := map[record.RequestID][]TxnFrame{}
	for _, f := range in.Frames {
		if f.NoEffect {
			continue
		}
		if id, ok := txnRequest(f.Payload); ok {
			byTxn[id] = append(byTxn[id], f)
			continue
		}
		if cat, id, ok := standalonePin(f.Payload); ok && !in.materialized(f) {
			set.add(cat, id, f.refs())
		}
	}
	for id, frames := range byTxn {
		if in.released(frames) {
			continue
		}
		name := fmt.Sprintf("txn/%x/%x/%d", id.Session.Anchor[:], id.Session.Nonce[:], id.Number)
		for _, f := range frames {
			set.add(txnCategory(f.Grant.Kind), name, f.refs())
			if p, ok := f.Payload.(record.TxnPrepared); ok && foreignHome(p.Redo) {
				set.add(CategoryHome, name, f.refs())
			}
		}
	}
	return set.pins()
}

func (s *txnPinSet) pins() []Pin {
	out := make([]Pin, 0, len(s.from))
	for k, from := range s.from {
		if s.unknown[k] {
			from = 0
		}
		out = append(out, Pin{Category: k.category, Stream: k.stream, From: from, ID: k.id})
	}
	slices.SortFunc(out, comparePin)
	return out
}

func comparePin(a, b Pin) int {
	return cmp.Or(cmp.Compare(a.Category, b.Category), compareStream(a.Stream, b.Stream), cmp.Compare(a.From, b.From), cmp.Compare(a.ID, b.ID))
}

func (f TxnFrame) refs() []record.NormalRef {
	return append([]record.NormalRef{f.Grant}, f.Holders...)
}

// materialized reports that the baseline covers every position of f.
func (in TxnPinInput) materialized(f TxnFrame) bool {
	for _, r := range f.refs() {
		if through, ok := in.Baseline[r.Stream]; !ok || r.Sequence == 0 || r.Sequence > through {
			return false
		}
	}
	return true
}

// released reports a terminal transaction the baseline fully materializes.
func (in TxnPinInput) released(frames []TxnFrame) bool {
	terminal := false
	for _, f := range frames {
		terminal = terminal || f.Grant.Kind == record.TxnResultKind
		if !in.materialized(f) {
			return false
		}
	}
	return terminal
}

// txnCategory maps a per-transaction phase kind to its E4 category.
func txnCategory(kind uint16) Category {
	switch kind {
	case record.TxnClaimKind, record.TxnBindKind, record.TxnResultKind:
		return CategoryResult
	}
	return CategoryTransaction
}

// standalonePin maps the records that belong to no single transaction.
func standalonePin(payload any) (Category, string, bool) {
	switch p := payload.(type) {
	case record.TxnSession, record.TxnFloor:
		return CategoryResult, "session", true
	case record.TxnHome:
		return CategoryHome, "home", true
	case record.TxnLifetime:
		return CategoryHome, fmt.Sprintf("lifetime/%x/%x", p.Object.Home[:], p.Object.Allocation[:]), true
	}
	return 0, "", false
}

// foreignHome reports a reference ledger entry whose parent lives outside
// the object's home volume.
func foreignHome(redo record.Redo) bool {
	for _, l := range redo.Ledgers {
		for _, r := range slices.Concat(l.Add, l.Remove) {
			if r.Parent.Home != l.Object.Home {
				return true
			}
		}
	}
	return false
}

// txnRequest returns the request of a per-transaction phase (kinds 42-44
// and 48-53).
func txnRequest(payload any) (record.RequestID, bool) {
	switch p := payload.(type) {
	case record.TxnClaim:
		return p.ID.Request, true
	case record.TxnBind:
		return p.ID.Request, true
	case record.TxnResult:
		return p.ID.Request, true
	case record.TxnBegin:
		return p.ID.Request, true
	case record.TxnPrepared:
		return p.ID.Request, true
	case record.TxnDecision:
		return p.ID.Request, true
	case record.TxnInstall:
		return p.ID.Request, true
	case record.TxnViewBarrier:
		return p.ID.Request, true
	case record.TxnComplete:
		return p.ID.Request, true
	}
	return record.RequestID{}, false
}

// Wire returns the pin as a closure checkpoint RetentionPin through the E4
// tag mapping (category_map.go). Reference is the caller's digest of the
// pinned obligation. A category without a tag, or a pin without a position,
// has no wire form.
func (p Pin) Wire(reference record.Hash) (record.RetentionPin, error) {
	tag, err := p.Category.WireTag()
	if err != nil {
		return record.RetentionPin{}, err
	}
	if p.From == 0 {
		return record.RetentionPin{}, fmt.Errorf("retention: pin %q has no position", p.ID)
	}
	return record.RetentionPin{Category: tag, Stream: p.Stream, From: p.From, Reference: reference}, nil
}
