package promotion

import (
	"bytes"
	"cmp"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// Hold reasons of PlanTail.
const (
	ReasonTailForeign  = "tail-foreign"  // a frame the owner-origin tail cannot hold
	ReasonTailConflict = "tail-conflict" // two different bytes for one position
)

// TailInput is the R01 owner-origin evidence of a crashed A. Disk is what a
// recovery-only reporter read from A's intact disk after A's exclusion: A's
// own durable frames. Tail is B's sealed RAM copy of A's owner-origin frames
// and Acceptances are B's own acceptance frames, which exist only in B's
// RAM. Sealed means B sealed its ledger (it accepts nothing more under the
// predecessor); Continuous that B's RAM continuity is intact since it
// accepted. All refs are verified by the caller.
type TailInput struct {
	Owner, Partner          record.Launch
	Sealed, Continuous      bool
	Disk, Tail, Acceptances []record.NormalRef
}

// TailPlan lists the frames MATERIALIZING makes durable at A' and B' (Refs,
// sorted by stream and sequence) and the owner-origin frames whose only
// source is B's tail (FromTail). TailUsed is false when the tail proves
// nothing; the disk frames are still planned then.
type TailPlan struct {
	Refs, FromTail []record.NormalRef
	TailUsed       bool
	Hold           transition.Hold
	Reason         string
}

// PlanTail merges A's disk and B's sealed RAM tail (Takeover.md R01 row):
// both are sources, identical copies are one frame, differing bytes at one
// position quarantine. B holds only owner-origin frames: a frame of another
// creator in the tail (a remote W's operation), an acceptance B did not
// create, or a non-A frame on A's disk quarantines. An unsealed or
// discontinuous tail is not a source, and its absence is never evidence.
func PlanTail(in TailInput) TailPlan {
	ownedBy := func(l record.Launch) func(record.NormalRef) bool {
		return func(r record.NormalRef) bool { return r.Creator == l && r.Stream.Origin == l.Node }
	}
	acceptance := func(r record.NormalRef) bool { return ownedBy(in.Partner)(r) && r.Kind == record.NormalAcceptanceKind }
	if !all(in.Disk, ownedBy(in.Owner)) {
		return TailPlan{Hold: transition.Quarantined, Reason: ReasonTailForeign}
	}
	if !in.Sealed || !in.Continuous {
		return TailPlan{Refs: sortRefs(in.Disk)}
	}
	if !all(in.Tail, ownedBy(in.Owner)) || !all(in.Acceptances, acceptance) {
		return TailPlan{Hold: transition.Quarantined, Reason: ReasonTailForeign}
	}
	refs := sortRefs(slices.Concat(in.Disk, in.Tail, in.Acceptances))
	for i := 1; i < len(refs); i++ {
		if refs[i].Stream == refs[i-1].Stream && refs[i].Sequence == refs[i-1].Sequence {
			return TailPlan{Hold: transition.Quarantined, Reason: ReasonTailConflict}
		}
	}
	var fromTail []record.NormalRef
	for _, r := range sortRefs(in.Tail) {
		if !slices.Contains(in.Disk, r) {
			fromTail = append(fromTail, r)
		}
	}
	return TailPlan{Refs: refs, FromTail: fromTail, TailUsed: true}
}

// TailPersisted is the R01 MATERIALIZING condition: the plan is usable, the
// pair is distinct, and the durable receipts of exactly A' and B' each list
// every planned frame.
func TailPersisted(plan TailPlan, p Pair, a, b transition.Receipt) bool {
	if plan.Hold != transition.Running || !p.Ready() || p.A.Node == p.B.Node || a.Holder != p.A || b.Holder != p.B {
		return false
	}
	return holdsAll(a.Durable, plan.Refs) && holdsAll(b.Durable, plan.Refs)
}

func holdsAll(have, want []record.NormalRef) bool {
	for _, r := range want {
		if !slices.Contains(have, r) {
			return false
		}
	}
	return true
}

func all(refs []record.NormalRef, ok func(record.NormalRef) bool) bool {
	for _, r := range refs {
		if !ok(r) {
			return false
		}
	}
	return true
}

// sortRefs returns the distinct refs sorted by stream, sequence and bytes.
func sortRefs(refs []record.NormalRef) []record.NormalRef {
	out := slices.Clone(refs)
	slices.SortFunc(out, cmpRef)
	return slices.Compact(out)
}

func cmpRef(x, y record.NormalRef) int {
	return cmp.Or(cmpStream(x.Stream, y.Stream), cmp.Compare(x.Sequence, y.Sequence), bytes.Compare(x.SHA256[:], y.SHA256[:]),
		cmp.Compare(x.Kind, y.Kind), bytes.Compare(x.Creator.Node[:], y.Creator.Node[:]), bytes.Compare(x.Creator.Incarnation[:], y.Creator.Incarnation[:]))
}

func cmpStream(x, y record.OriginStream) int {
	return cmp.Or(bytes.Compare(x.Cluster[:], y.Cluster[:]), bytes.Compare(x.Volume[:], y.Volume[:]), bytes.Compare(x.Generation[:], y.Generation[:]),
		bytes.Compare(x.Configuration[:], y.Configuration[:]), cmp.Compare(x.Epoch, y.Epoch), bytes.Compare(x.Origin[:], y.Origin[:]),
		bytes.Compare(x.Journal[:], y.Journal[:]))
}
