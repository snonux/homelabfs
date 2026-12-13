package promotion

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// tailFixture: A's disk holds grant 1, fragment 2 and COMMIT 3; B's sealed
// RAM holds copies of 2 and 3 plus the result 4 A never synced, and its own
// two acceptances.
func tailFixture() TailInput {
	return TailInput{Owner: nodeA, Partner: nodeB, Sealed: true, Continuous: true,
		Disk:        []record.NormalRef{ref(nodeA, 1, record.NormalGrantKind), ref(nodeA, 2, record.NormalFragmentKind), ref(nodeA, 3, record.NormalChoiceKind)},
		Tail:        []record.NormalRef{ref(nodeA, 3, record.NormalChoiceKind), ref(nodeA, 2, record.NormalFragmentKind), ref(nodeA, 4, record.NormalResultKind)},
		Acceptances: []record.NormalRef{ref(nodeB, 2, record.NormalAcceptanceKind), ref(nodeB, 1, record.NormalAcceptanceKind)}}
}

func TestPlanTailUsesDiskAndTail(t *testing.T) {
	p := PlanTail(tailFixture())
	if p.Hold != transition.Running || !p.TailUsed {
		t.Fatalf("plan %+v", p)
	}
	want := []record.NormalRef{ref(nodeA, 1, record.NormalGrantKind), ref(nodeA, 2, record.NormalFragmentKind), ref(nodeA, 3, record.NormalChoiceKind),
		ref(nodeA, 4, record.NormalResultKind), ref(nodeB, 1, record.NormalAcceptanceKind), ref(nodeB, 2, record.NormalAcceptanceKind)}
	if !slices.Equal(p.Refs, want) {
		t.Fatalf("refs %v\nwant %v", p.Refs, want)
	}
	if !slices.Equal(p.FromTail, []record.NormalRef{ref(nodeA, 4, record.NormalResultKind)}) {
		t.Fatalf("from tail %v", p.FromTail)
	}
}

// An unsealed or discontinuous tail proves nothing; the disk stays a source
// and missing RAM never counts as absence (no hold).
func TestPlanTailIgnoresUnsealedTail(t *testing.T) {
	for name, spoil := range map[string]func(*TailInput){
		"unsealed":      func(in *TailInput) { in.Sealed = false },
		"discontinuous": func(in *TailInput) { in.Continuous = false },
	} {
		in := tailFixture()
		spoil(&in)
		p := PlanTail(in)
		if p.Hold != transition.Running || p.TailUsed || len(p.FromTail) != 0 || !slices.Equal(p.Refs, sortRefs(in.Disk)) {
			t.Fatalf("%s: %+v", name, p)
		}
	}
}

// B never holds a remote origin's operation, and acceptances are B's own.
func TestPlanTailRefusesForeignFrames(t *testing.T) {
	for name, spoil := range map[string]func(*TailInput){
		"W frame in tail": func(in *TailInput) { in.Tail = append(in.Tail, ref(nodeC, 1, record.NormalFragmentKind)) },
		"acceptance not by B": func(in *TailInput) {
			in.Acceptances = append(in.Acceptances, ref(nodeC, 1, record.NormalAcceptanceKind))
		},
		"non-acceptance from B": func(in *TailInput) { in.Acceptances = append(in.Acceptances, ref(nodeB, 3, record.NormalChoiceKind)) },
		"foreign disk frame":    func(in *TailInput) { in.Disk = append(in.Disk, ref(nodeC, 1, record.NormalChoiceKind)) },
	} {
		in := tailFixture()
		spoil(&in)
		if p := PlanTail(in); p.Hold != transition.Quarantined || p.Reason != ReasonTailForeign || p.Refs != nil {
			t.Fatalf("%s: %+v", name, p)
		}
	}
}

func TestPlanTailConflictQuarantines(t *testing.T) {
	in := tailFixture()
	in.Tail[0] = refSalt(nodeA, 3, record.NormalChoiceKind, "other bytes")
	if p := PlanTail(in); p.Hold != transition.Quarantined || p.Reason != ReasonTailConflict {
		t.Fatalf("plan %+v", p)
	}
}

func receipt(l record.Launch, refs []record.NormalRef) transition.Receipt {
	return transition.Receipt{Holder: l, Durable: slices.Clone(refs)}
}

// R01: MATERIALIZING may complete only when both A' and B' durably hold
// every plan frame, from receipts of exactly the chosen launches.
func TestTailPersisted(t *testing.T) {
	plan := PlanTail(tailFixture())
	pair := Pair{A: nodeB, B: nodeC}
	if !TailPersisted(plan, pair, receipt(nodeB, plan.Refs), receipt(nodeC, plan.Refs)) {
		t.Fatal("complete receipts refused")
	}
	short := plan.Refs[:len(plan.Refs)-1]
	for name, ok := range map[string]bool{
		"A' short":           TailPersisted(plan, pair, receipt(nodeB, short), receipt(nodeC, plan.Refs)),
		"B' short":           TailPersisted(plan, pair, receipt(nodeB, plan.Refs), receipt(nodeC, short)),
		"other incarnation":  TailPersisted(plan, pair, receipt(relaunch(nodeB), plan.Refs), receipt(nodeC, plan.Refs)),
		"swapped":            TailPersisted(plan, pair, receipt(nodeC, plan.Refs), receipt(nodeB, plan.Refs)),
		"same node":          TailPersisted(plan, Pair{A: nodeB, B: nodeB}, receipt(nodeB, plan.Refs), receipt(nodeB, plan.Refs)),
		"no pair":            TailPersisted(plan, Pair{Hold: transition.Waiting}, receipt(nodeB, plan.Refs), receipt(nodeC, plan.Refs)),
		"quarantined plan":   TailPersisted(TailPlan{Hold: transition.Quarantined}, pair, receipt(nodeB, nil), receipt(nodeC, nil)),
		"tail only, no disk": TailPersisted(plan, pair, receipt(nodeB, plan.FromTail), receipt(nodeC, plan.FromTail)),
	} {
		if ok {
			t.Errorf("%s: persisted", name)
		}
	}
}
