package loss

import (
	"bytes"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func ns(gen byte, serial uint64) record.NormalNamespace {
	return record.NormalNamespace{Registry: registryID, Generation: record.UUID{0: gen, 15: 1}, Serial: serial}
}

func TestNamespaceSetAdmitAndMerge(t *testing.T) {
	fresh := InitialSet(clusterID)
	if err := fresh.Admit(RequestID{Tag: TagUntyped}); err != nil {
		t.Fatalf("closure without a loss refuses tag 1: %v", err)
	}
	if err := fresh.Admit(RequestID{Tag: TagTyped, Cluster: clusterID, Namespace: ns(1, 1)}); !errors.Is(err, ErrBarred) {
		t.Fatal("unknown namespace admitted")
	}
	lost := AfterLoss(clusterID, ns(1, 1))
	for _, id := range []RequestID{
		{Tag: TagUntyped},
		{Tag: TagTyped, Cluster: record.UUID{0: 9, 15: 9}, Namespace: ns(1, 1)},
		{Tag: TagTyped, Cluster: clusterID, Namespace: ns(1, 2)},
		{Tag: 3},
	} {
		if err := lost.Admit(id); !errors.Is(err, ErrBarred) {
			t.Fatalf("%+v admitted after the loss", id)
		}
	}
	// A merge unions the sets and bars tag 1 on the member that never had a
	// loss: its partner's lost history holds tag-1 IDs.
	m, err := Merge(fresh, lost)
	if err != nil || m.Tag1Allowed || m.Admit(RequestID{Tag: TagTyped, Cluster: clusterID, Namespace: ns(1, 1)}) != nil {
		t.Fatalf("merge %+v: %v", m, err)
	}
	big := InitialSet(clusterID)
	for i := range MaxNamespaces {
		big.Namespaces = append(big.Namespaces, ns(2, uint64(i+1)))
	}
	if _, err := Merge(big, lost); err == nil {
		t.Fatal("merge above the cap accepted")
	}
	if _, err := Merge(lost, InitialSet(record.UUID{0: 9, 15: 9})); err == nil {
		t.Fatal("merge across clusters accepted")
	}
}

func TestPlanRoundTrip(t *testing.T) {
	w := newR08(t)
	w.offer()
	b := w.plan(1, 7)
	p, err := DecodePlan(b)
	if err != nil {
		t.Fatal(err)
	}
	again, _, err := EncodePlan(p)
	if err != nil || !bytes.Equal(again, b) {
		t.Fatalf("plan roundtrip changed: %v", err)
	}
	if p.ObservedMaxSerial != 7 || len(p.Former) != 3 || len(p.Suffixes) != 1 || p.Suffixes[0] != w.suffix() || p.Cuts[0] != w.cut() {
		t.Fatalf("plan %+v", p)
	}
	// Without the offer the report cannot be planned against.
	w.survey.OfferLoss(nil)
	w.evaluate()
	if _, err := Preview(PreviewInput{Evidence: w.report, Transition: record.UUID{0: 1, 15: 1}, RegistryRevision: 4, PolicyRevision: 9,
		Cuts: []record.NormalCut{w.cut()}, Preserve: w.preserveList(), A: newLaunch(n0), B: newLaunch(n1)}); err == nil {
		t.Fatal("plan built without an ACCEPT_LOSS offer")
	}
}
