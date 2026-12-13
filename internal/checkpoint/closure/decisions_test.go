package closure

import (
	"bytes"
	"cmp"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/simtest"
)

// txnCheckpoint runs one cross-volume rename in an SN23 world. With open,
// the view-barrier requests are held, so the transaction stops with both
// installs protected and every issued slot resolved. It returns the manifest
// of that cut, built from A's graph, and the typed graph.
func txnCheckpoint(t *testing.T, open bool) (record.ClosureCheckpoint, Inputs) {
	t.Helper()
	w := simtest.NewTxnWorld(t, 13, simtest.Rotate(0), simtest.NodeD, origintxn.BugNone)
	if open {
		w.Bus.Fault(func(m *simtest.Message) simtest.Action {
			if m.Label == "txn:domain" {
				return simtest.Hold
			}
			return simtest.Deliver
		})
	}
	w.Execute("rename", simtest.NodeD, 1, "rename", "d/f", "g")
	w.Run()
	recovery, frames, err := w.Seq.Graph()
	if err != nil || w.Seq.Err() != nil || recovery.Selected == nil {
		t.Fatalf("graph: %v %v", err, w.Seq.Err())
	}
	graph := &TxnGraph{Recovery: recovery, Frames: frames}
	m := graphManifest(t, w.Closure, *recovery.Selected, frames)
	if m.Decisions, err = Decisions(*graph, m.Cut); err != nil {
		t.Fatal(err)
	}
	return m, Inputs{Authority: w.Closure, Transactions: graph}
}

// graphManifest maps every slot of the chain through k from the frames.
func graphManifest(t *testing.T, a record.NormalAuthority, k record.SelectedRef, frames map[record.NormalRef][]byte) record.ClosureCheckpoint {
	t.Helper()
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	m := record.ClosureCheckpoint{Checkpoint: id(0x01), Cluster: a.Cluster, Closure: a.Closure, Authority: h, Cut: k, IssuedThrough: k.Slot.Serial,
		Baseline: artifact("baseline", 0xb0), Catalog: hash(0xc0), Payload: hash(0xd0), Ledgers: hash(0xe0)}
	for _, v := range a.Volumes {
		m.Volumes = append(m.Volumes, record.VolumeCut{Volume: v.Volume, Generation: v.Generation, Cut: k})
	}
	var last map[record.OriginStream]record.NormalRef
	m.Slots, last = graphSlots(t, frames)
	for stream, ref := range last {
		m.Sources = append(m.Sources, record.SourceCut{Stream: stream, Anchor: 1, Through: ref.Sequence, Last: &ref})
	}
	slices.SortFunc(m.Sources, func(x, y record.SourceCut) int { return bytes.Compare(streamKey(x.Stream), streamKey(y.Stream)) })
	return m
}

// graphSlots maps each grant of the frames to its selection, fragment,
// choice and result, in serial order, and returns each stream's last frame.
func graphSlots(t *testing.T, frames map[record.NormalRef][]byte) ([]record.SlotMapping, map[record.OriginStream]record.NormalRef) {
	t.Helper()
	slots := map[record.NormalRef]*record.SlotMapping{}
	slot := func(grant record.NormalRef) *record.SlotMapping {
		if slots[grant] == nil {
			slots[grant] = &record.SlotMapping{Grant: grant}
		}
		return slots[grant]
	}
	last := map[record.OriginStream]record.NormalRef{}
	for ref, raw := range frames {
		if ref.Sequence > last[ref.Stream].Sequence {
			last[ref.Stream] = ref
		}
		r, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		switch p := r.Payload.(type) {
		case record.SlotSelection:
			s := slot(p.Grant)
			s.Serial, s.Selection = p.Slot.Serial, ref
		case record.OriginFragment:
			grant, err := record.NormalReference(p.GrantBytes)
			if err != nil {
				t.Fatal(err)
			}
			slot(grant).Fragment = ref
		case record.OriginChoice:
			slot(p.Grant).Choice = ref
		case record.NormalResult:
			slot(p.Grant).Result = &ref
		}
	}
	var out []record.SlotMapping
	for _, s := range slots {
		out = append(out, *s)
	}
	slices.SortFunc(out, func(x, y record.SlotMapping) int { return cmp.Compare(x.Serial, y.Serial) })
	return out, last
}

// An open transaction's selected phase grants are the checkpoint's
// Decisions; the manifest verifies only with the typed graph and survives
// the object codec.
func TestVerifyAcceptsDecisionsThroughTypedGraph(t *testing.T) {
	m, in := txnCheckpoint(t, true)
	kinds := map[uint16]int{}
	for _, d := range m.Decisions {
		kinds[d.Kind]++
	}
	want := map[uint16]int{record.TxnClaimKind: 1, record.TxnBindKind: 1, record.TxnBeginKind: 2, record.TxnPreparedKind: 2, record.TxnDecisionKind: 1, record.TxnInstallKind: 2}
	if len(kinds) != len(want) {
		t.Fatalf("decision kinds %v, want %v", kinds, want)
	}
	for k, n := range want {
		if kinds[k] != n {
			t.Fatalf("decision kinds %v, want %v", kinds, want)
		}
	}
	if err := Verify(m, in); err != nil {
		t.Fatal(err)
	}
	raw, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		t.Fatal(err)
	}
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := VerifyObject(raw, d, in)
	if err != nil || len(got.Decisions) != len(m.Decisions) {
		t.Fatalf("object: %v, %d decisions", err, len(got.Decisions))
	}
}

// A terminal transaction (protected TxnResult at or below K) lives in the
// baseline ledgers: it has no Decisions.
func TestDecisionsOmitTerminalTransaction(t *testing.T) {
	m, in := txnCheckpoint(t, false)
	if len(m.Decisions) != 0 {
		t.Fatalf("terminal transaction lists %d decisions", len(m.Decisions))
	}
	if err := Verify(m, in); err != nil {
		t.Fatal(err)
	}
}

// Negative: transaction refs without the typed graph are refused, whether
// they stand in Decisions or as a slot's phase grant.
func TestVerifyRefusesTransactionRefsWithoutTypedGraph(t *testing.T) {
	m, in := txnCheckpoint(t, true)
	in.Transactions = nil
	requireRule(t, Verify(m, in), RuleDecisions)
	m.Decisions = nil
	requireRule(t, Verify(m, in), RuleDecisions)

	// The ordinary fixture stays valid without a graph and refuses Decisions.
	o := manifest(t)
	o.Decisions = []record.NormalRef{ref(nodeA, 2, record.TxnDecisionKind)}
	requireRule(t, Verify(o, inputs()), RuleDecisions)
}

// Negative: Decisions must be exactly the open transactions' selected phase
// grants: a missing ref, an extra ref and a ref outside the graph are refused.
func TestVerifyRefusesInexactDecisions(t *testing.T) {
	m, in := txnCheckpoint(t, true)
	all := m.Decisions
	m.Decisions = all[1:]
	requireRule(t, Verify(m, in), RuleDecisions)

	m.Decisions = all
	forged := all[0]
	forged.SHA256[0] ^= 1
	m.Decisions = append(slices.Clone(all[1:]), forged)
	requireRule(t, Verify(m, in), RuleDecisions)

	// A terminal transaction must not be listed.
	m, in = txnCheckpoint(t, false)
	m.Decisions = []record.NormalRef{m.Slots[len(m.Slots)-1].Grant}
	requireRule(t, Verify(m, in), RuleDecisions)
}

// Negative: a graph that fails VerifyTxnGraph admits nothing.
func TestVerifyRefusesInvalidTypedGraph(t *testing.T) {
	m, in := txnCheckpoint(t, true)
	g := *in.Transactions
	g.Frames = map[record.NormalRef][]byte{}
	for ref, raw := range in.Transactions.Frames {
		if ref != m.Decisions[0] {
			g.Frames[ref] = raw
		}
	}
	in.Transactions = &g
	requireRule(t, Verify(m, in), RuleDecisions)
}

// Negative: the graph must be of the manifest's authority.
func TestVerifyRefusesGraphOfAnotherAuthority(t *testing.T) {
	m, in := txnCheckpoint(t, true)
	g := *in.Transactions
	g.Recovery.Authority.ManifestVersion++
	in.Transactions = &g
	requireRule(t, Verify(m, in), RuleDecisions)
}

// The record codec admits Decisions only as typed transaction refs: a kind
// 3 grant ref is still refused on encode.
func TestCodecRefusesUntypedDecision(t *testing.T) {
	m, _ := txnCheckpoint(t, true)
	m.Decisions = append(m.Decisions, m.Slots[0].Selection)
	if _, err := record.EncodeClosureCheckpoint(m); err == nil {
		t.Fatal("selection ref accepted as a decision")
	}
}
