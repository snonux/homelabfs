package record

// The control bodies by which A and B keep one order for ordinary and phase grants
// (docs/spec/Transactions/06-one-order-joining.md, item 2; r15 slice 4d-2). The authority
// they speak of is the one of the control header.

// MaxOrderCertificates and MaxOrderControl bound an OrderCertificates: how many, and the
// bytes of its body after the header. With every envelope the message stays below 1 MiB,
// the most that a daemon's connection takes.
const (
	MaxOrderCertificates = 256
	MaxOrderControl      = 1<<20 - 4096
)

// OrderKnown is kind 47, B to A: B's word that both of its memory roles share the order
// Order, and its answer to OrderCertificates.
type OrderKnown struct {
	Order UUID
	// Last is the last slot whose certificate B has. Absent: none, or a slot is open now.
	Last *SelectedRef
	// Lost takes the word back. It names no slot.
	Lost bool
}

// OrderCertificates is kind 48, A to B: the exact SlotSelection records of consecutive
// slots, oldest first.
type OrderCertificates struct {
	Certificates [][]byte `wire:"min=1,max=256"`
}

// OrderStart is kind 58, A to every other node of the authority: A made the start of a recovery at slot Serial and
// keeps it (docs/spec/Transactions/12-a-checkpoint-while-a-runs.md, item 15). The node is to make
// it too, from its own frames. Base is the start that it was made from, absent for the first baseline. Agreed is the last
// start that A noted as kept by every node, absent for none; Base can be a later one, which a node that is away does not have.
type OrderStart struct {
	Serial uint64 `wire:"min=1"`
	Base   *Hash
	Digest Hash
	Agreed *Hash
}

// OrderStartProven is kind 59, the answer to A: the digest that the sender found for the start at slot Serial.
// If it is A's, the sender keeps that start durably.
type OrderStartProven struct {
	Serial uint64 `wire:"min=1"`
	Digest Hash
	// Below: the sender needs nothing of a slot before this one from A any more. Zero: it says nothing of that. From B: its memory
	// roles hold none of them. Under an authority that names its objects (NormalAuthority.NamesObjects), from each node: its origin awaits
	// no answer of one, and so A may drop its own (docs/spec/Transactions/23-no-end-of-the-ledger.md, item 5).
	Below uint64
	// Agreed is that of the question: the sender noted it too.
	Agreed *Hash
}

// OrderControl reports whether payload is one of kinds 47, 48, 58 and 59.
func OrderControl(payload any) bool {
	switch payload.(type) {
	case OrderKnown, OrderCertificates, OrderStart, OrderStartProven:
		return true
	}
	return false
}

func orderPayload(kind uint16) any {
	switch kind {
	case ControlOrderKnownKind:
		return OrderKnown{}
	case ControlOrderCertificatesKind:
		return OrderCertificates{}
	case ControlOrderStartKind:
		return OrderStart{}
	case ControlOrderStartProvenKind:
		return OrderStartProven{}
	}
	return nil
}

func orderControlKind(payload any) uint16 {
	switch payload.(type) {
	case OrderKnown:
		return ControlOrderKnownKind
	case OrderCertificates:
		return ControlOrderCertificatesKind
	case OrderStart:
		return ControlOrderStartKind
	case OrderStartProven:
		return ControlOrderStartProvenKind
	}
	return 0
}

// controlLimit is the largest body of kind after its header, or 0 if only the frame bounds it.
func controlLimit(kind uint16) (limit int, what string) {
	switch {
	case transactionControlKind(kind):
		return MaxTransactionControl, "transaction control size"
	case kind == ControlOrderKnownKind || kind == ControlOrderCertificatesKind || kind == ControlOrderStartKind || kind == ControlOrderStartProvenKind:
		return MaxOrderControl, "order control size"
	case kind >= ControlStepAskKind && kind <= ControlFenceSaidKind:
		return MaxStepControl, "step control size"
	}
	return 0, ""
}

// validOrderKnown binds the word to A, who gave out the slot that it names.
func validOrderKnown(h ControlHeader, p OrderKnown) bool {
	return p.Last == nil || !p.Lost && p.Last.Slot.Authority == h.Authority && p.Last.Slot.Sequencer == h.Receiver
}

// validOrderCertificates requires certificates of A itself, each naming the one before it.
func validOrderCertificates(h ControlHeader, p OrderCertificates) bool {
	var before *SelectedRef
	for _, raw := range p.Certificates {
		cut, predecessor, err := CertificateCut(raw)
		if err != nil || cut.Slot.Authority != h.Authority || cut.Slot.Sequencer != h.Sender {
			return false
		}
		if before != nil && (predecessor == nil || *predecessor != *before) {
			return false
		}
		before = &cut
	}
	return true
}

// CertificateCut is the slot whose certificate raw is, and the one that it names before it.
func CertificateCut(raw []byte) (cut SelectedRef, predecessor *SelectedRef, err error) {
	r, err := DecodeNormal(raw)
	if err != nil {
		return cut, nil, err
	}
	s, ok := r.Payload.(SlotSelection)
	if !ok {
		return cut, nil, failure("not a certificate")
	}
	ref, err := NormalReference(raw)
	return SelectedRef{Slot: s.Slot, Certificate: ref}, s.Predecessor, err
}

// SplitCertificates puts certificates into as few messages as the limits allow, in order.
// One that fits in no message is an error.
func SplitCertificates(certificates [][]byte) ([]OrderCertificates, error) {
	var out []OrderCertificates
	size, from := 4, 0
	for i, raw := range certificates {
		if 8+len(raw) > MaxOrderControl {
			return nil, failure("order certificate size")
		}
		if size+4+len(raw) > MaxOrderControl || i-from == MaxOrderCertificates {
			out = append(out, OrderCertificates{Certificates: certificates[from:i]})
			size, from = 4, i
		}
		size += 4 + len(raw)
	}
	if from < len(certificates) {
		out = append(out, OrderCertificates{Certificates: certificates[from:]})
	}
	return out, nil
}

// PhaseGrant returns the header of a phase grant of the transaction engine (kinds 40 to 53).
func PhaseGrant(payload any) (TxnSlot, bool) {
	p, ok := payload.(txnPhase)
	if !ok {
		return TxnSlot{}, false
	}
	return p.txnHeader(), true
}
