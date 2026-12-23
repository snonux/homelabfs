package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"testing"
)

// lossFixture builds an RC17 kind-19 record on normalFixture: the old
// authority is the fixture's, the new authority keeps the closure and
// placement but carries the fresh recovery generation and a new A launch.
type lossFixture struct {
	old, successor NormalAuthority
	oldHash        Hash
	gen            UUID
	stream         OriginStream
}

func newLossFixture(t testing.TB) lossFixture {
	t.Helper()
	g := normalFixture(t)
	f := lossFixture{old: g.Authority, gen: fixtureUUID(0xe9)}
	f.oldHash = g.Slot.Authority
	f.successor = g.Authority
	f.successor.RegistryRevision = 2
	f.successor.RecoveryGeneration = f.gen
	f.successor.Volumes = []NormalVolume{f.old.Volumes[0]}
	f.successor.Volumes[0].Generation = f.gen
	f.successor.Volumes[0].Epoch = 8
	f.successor.Sequencer = Launch{fixtureUUID(0x44), fixtureUUID(0x56)}
	f.successor.OwnerPartner = Launch{fixtureUUID(0x66), fixtureUUID(0x78)}
	f.stream = OriginStream{f.old.Cluster, fixtureUUID(0x11), f.gen, fixtureUUID(0x33), 8, fixtureUUID(0x44), fixtureUUID(0xb1)}
	return f
}

func (f lossFixture) oldStream(origin, journal byte) OriginStream {
	return OriginStream{f.old.Cluster, fixtureUUID(0x11), fixtureUUID(0x22), fixtureUUID(0x33), 7, fixtureUUID(origin), fixtureUUID(journal)}
}

func (f lossFixture) payload() NormalLossRecovery {
	seqStream := f.oldStream(0x44, 0xb0)
	cert := NormalRef{seqStream, 5, f.old.Sequencer, NormalSelectionKind, sha256.Sum256([]byte("K2 certificate"))}
	grant := NormalRef{seqStream, 6, f.old.Sequencer, NormalGrantKind, sha256.Sum256([]byte("K3 grant"))}
	last := NormalRef{seqStream, 5, f.old.Sequencer, NormalSelectionKind, cert.SHA256}
	return NormalLossRecovery{
		Transition: fixtureUUID(0xe1), Closure: f.old.Closure, NewGeneration: f.gen,
		Predecessors:    []Hash{f.oldHash},
		Cuts:            []NormalCut{{Volume: fixtureUUID(0x11), Selected: SelectedRef{OrderedSlot{f.oldHash, f.old.Sequencer, 2}, cert}}},
		Baselines:       []Hash{},
		Excluded:        []LossSuffix{{Stream: seqStream, After: 5}},
		Uncertain:       []NormalRef{grant},
		UnknownOutcomes: 1,
		Namespace:       NormalNamespace{Registry: f.old.Registry, Generation: f.gen, Serial: 1},
		Preserved:       []PreservedCopy{{Holder: Launch{fixtureUUID(0x88), fixtureUUID(0x89)}, Stream: seqStream, Through: 5, Last: &last, Manifest: sha256.Sum256([]byte("manifest"))}},
		Exclusions:      []Hash{sha256.Sum256([]byte("host-boot-succession"))},
		Evidence:        sha256.Sum256([]byte("evidence")), Plan: sha256.Sum256([]byte("plan")),
		Approval: sha256.Sum256([]byte("approval")), Reservation: sha256.Sum256([]byte("reservation")),
	}
}

func (f lossFixture) record(p NormalLossRecovery) NormalRecord {
	return NormalRecord{Stream: f.stream, Sequence: 2, Operation: fixtureUUID(0xe2), Creator: f.successor.Sequencer, Payload: p}
}

func (f lossFixture) open(t testing.TB) []byte {
	t.Helper()
	b, err := EncodeNormal(NormalRecord{Stream: f.stream, Sequence: 1, Operation: fixtureUUID(0xe3), Creator: f.successor.Sequencer, Payload: OriginOpen{Segment: fixtureUUID(0xe4), MaximumBytes: 1 << 20}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (f lossFixture) frame(t testing.TB, p NormalLossRecovery) []byte {
	t.Helper()
	b, err := EncodeNormal(f.record(p))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLossRecordRoundTripIsKind19MinorTwo(t *testing.T) {
	f := newLossFixture(t)
	b := f.frame(t, f.payload())
	if binary.BigEndian.Uint16(b[8:]) != 3 || binary.BigEndian.Uint16(b[10:]) != 2 || binary.BigEndian.Uint16(b[12:]) != NormalLossRecoveryKind {
		t.Fatalf("want HFSNREC 3.2 kind 19, got %x", b[:16])
	}
	back, err := DecodeNormal(b)
	if err != nil {
		t.Fatal(err)
	}
	again, err := EncodeNormal(back)
	if err != nil || !bytes.Equal(again, b) {
		t.Fatalf("noncanonical roundtrip: %v", err)
	}
	for _, minor := range []uint16{0, 1, 3} {
		_, err = DecodeNormal(withMinor(b, minor))
		requireError(t, err, Unsupported)
	}
	ref, err := NormalReference(b)
	if err != nil || ref.Kind != NormalLossRecoveryKind || !KnownNormalKind(19) {
		t.Fatalf("reference %+v: %v", ref, err)
	}
	if NormalLossRecoveryKind != 19 {
		t.Fatal("RC04 kind number changed")
	}
}

type lossMutation struct {
	name   string
	mutate func(*NormalRecord, *NormalLossRecovery)
}

func lossMutations(f lossFixture) []lossMutation {
	return []lossMutation{
		{"record stream of the old generation", func(r *NormalRecord, _ *NormalLossRecovery) { r.Stream.Generation = fixtureUUID(0x22) }},
		{"not directly after the first open", func(r *NormalRecord, _ *NormalLossRecovery) { r.Sequence = 3 }},
		{"namespace of another generation", func(_ *NormalRecord, p *NormalLossRecovery) { p.Namespace.Generation = fixtureUUID(0x22) }},
		{"namespace serial zero", func(_ *NormalRecord, p *NormalLossRecovery) { p.Namespace.Serial = 0 }},
		{"unknown outcomes not asserted", func(_ *NormalRecord, p *NormalLossRecovery) { p.UnknownOutcomes = 0 }},
		{"excluded suffix of the new generation", func(_ *NormalRecord, p *NormalLossRecovery) { p.Excluded[0].Stream.Generation = f.gen }},
		{"uncertain ref not a grant", func(_ *NormalRecord, p *NormalLossRecovery) { p.Uncertain[0].Kind = NormalChoiceKind }},
		{"uncertain grant of the new generation", func(_ *NormalRecord, p *NormalLossRecovery) { p.Uncertain[0].Stream.Generation = f.gen }},
		{"preserved copy of the new generation", func(_ *NormalRecord, p *NormalLossRecovery) {
			p.Preserved[0].Stream.Generation = f.gen
			p.Preserved[0].Last = nil
			p.Preserved[0].Through = 0
		}},
		{"preserved last without prefix", func(_ *NormalRecord, p *NormalLossRecovery) { p.Preserved[0].Through = 0 }},
		{"preserved prefix without last", func(_ *NormalRecord, p *NormalLossRecovery) { p.Preserved[0].Last = nil }},
		{"preserved last at another sequence", func(_ *NormalRecord, p *NormalLossRecovery) { p.Preserved[0].Through = 4 }},
		{"preserved last in another stream", func(_ *NormalRecord, p *NormalLossRecovery) {
			l := *p.Preserved[0].Last
			l.Stream.Journal = fixtureUUID(0xbf)
			p.Preserved[0].Last = &l
		}},
		{"duplicate cut volume", func(_ *NormalRecord, p *NormalLossRecovery) { p.Cuts = append(p.Cuts, p.Cuts[0]) }},
		{"no predecessor", func(_ *NormalRecord, p *NormalLossRecovery) { p.Predecessors = nil }},
		{"no exclusion attestation", func(_ *NormalRecord, p *NormalLossRecovery) { p.Exclusions = nil }},
		{"nothing preserved", func(_ *NormalRecord, p *NormalLossRecovery) { p.Preserved = nil }},
	}
}

func TestLossRecordValidation(t *testing.T) {
	f := newLossFixture(t)
	for _, test := range lossMutations(f) {
		t.Run(test.name, func(t *testing.T) {
			p := f.payload()
			r := f.record(p)
			test.mutate(&r, &p)
			r.Payload = p
			_, err := EncodeNormal(r)
			if err == nil {
				t.Fatal("invalid loss record encoded")
			}
		})
	}
	// An empty preserved copy (nothing durable) is valid without Last.
	p := f.payload()
	p.Preserved[0].Through, p.Preserved[0].Last = 0, nil
	if _, err := EncodeNormal(f.record(p)); err != nil {
		t.Fatalf("empty preserved copy: %v", err)
	}
}

func TestVerifyNormalLossGraphRules(t *testing.T) {
	f := newLossFixture(t)
	open, frame := f.open(t), f.frame(t, f.payload())
	got, err := VerifyNormalLoss(open, frame, f.successor, []NormalAuthority{f.old})
	if err != nil {
		t.Fatal(err)
	}
	if got.NewGeneration != f.gen {
		t.Fatalf("decoded %+v", got)
	}
	for _, test := range lossGraphViolations(f) {
		t.Run(test.name, func(t *testing.T) {
			o, s, preds, p := open, f.successor, []NormalAuthority{f.old}, f.payload()
			if test.open != nil {
				o = test.open()
			}
			if test.successor != nil {
				s = test.successor(s)
			}
			if test.predecessors != nil {
				preds = test.predecessors
			}
			if test.payload != nil {
				test.payload(&p)
			}
			b := frame
			if test.payload != nil {
				b = f.frame(t, p)
			}
			if _, err := VerifyNormalLoss(o, b, s, preds); err == nil {
				t.Fatal("graph rule violation accepted")
			}
		})
	}
}

func TestLossExcludedSuffixRefusedInNewLineage(t *testing.T) {
	f := newLossFixture(t)
	p := f.payload()
	s := p.Excluded[0].Stream
	inside := NormalRef{s, 6, f.old.Sequencer, NormalGrantKind, Hash{6}}
	kept := NormalRef{s, 5, f.old.Sequencer, NormalSelectionKind, Hash{5}}
	other := NormalRef{f.oldStream(0x88, 0xb8), 9, Launch{fixtureUUID(0x88), fixtureUUID(0x89)}, NormalChoiceKind, Hash{7}}
	if !LossExcludes(p, inside) || LossExcludes(p, kept) || LossExcludes(p, other) {
		t.Fatal("suffix membership wrong")
	}
	if err := VerifyLossLineage(p, []NormalRef{kept, other}); err != nil {
		t.Fatal(err)
	}
	if err := VerifyLossLineage(p, []NormalRef{kept, inside}); err == nil {
		t.Fatal("frame from an excluded suffix imported into the new lineage")
	}
}

type lossGraphViolation struct {
	name         string
	open         func() []byte
	successor    func(NormalAuthority) NormalAuthority
	predecessors []NormalAuthority
	payload      func(*NormalLossRecovery)
}

func lossGraphViolations(f lossFixture) []lossGraphViolation {
	other := f.old
	other.RegistryRevision = 9
	newGen := f.old
	newGen.RegistryRevision, newGen.RecoveryGeneration = 3, f.gen
	newGenHash, _ := NormalAuthorityHash(newGen)
	return []lossGraphViolation{
		{name: "creator is not the new sequencer", successor: func(a NormalAuthority) NormalAuthority {
			a.Sequencer, a.OwnerPartner = a.OwnerPartner, a.Sequencer
			return a
		}},
		{name: "new authority keeps the old generation", successor: func(a NormalAuthority) NormalAuthority { a.RecoveryGeneration = f.old.RecoveryGeneration; return a }},
		{name: "new volume keeps the old generation", successor: func(a NormalAuthority) NormalAuthority {
			a.Volumes = []NormalVolume{f.old.Volumes[0]}
			return a
		}},
		{name: "new volume keeps the old epoch", successor: func(a NormalAuthority) NormalAuthority {
			a.Volumes = []NormalVolume{a.Volumes[0]}
			a.Volumes[0].Epoch = f.old.Volumes[0].Epoch
			return a
		}},
		{name: "another closure", successor: func(a NormalAuthority) NormalAuthority { a.Closure = fixtureUUID(0xcc); return a }},
		{name: "predecessor not supplied", predecessors: []NormalAuthority{other}},
		{name: "predecessor not supplied, successor offered", predecessors: []NormalAuthority{f.successor}},
		{name: "predecessor of the new generation", predecessors: []NormalAuthority{f.old, newGen}, payload: func(p *NormalLossRecovery) {
			p.Predecessors = append(p.Predecessors, newGenHash)
			slices.SortFunc(p.Predecessors, func(a, b Hash) int { return slices.Compare(a[:], b[:]) })
		}},
		{name: "open by another launch of the origin", open: func() []byte { // same node, another boot
			b, _ := EncodeNormal(NormalRecord{Stream: f.stream, Sequence: 1, Operation: fixtureUUID(0xe3), Creator: Launch{f.successor.Sequencer.Node, fixtureUUID(0x57)}, Payload: OriginOpen{Segment: fixtureUUID(0xe4), MaximumBytes: 1 << 20}})
			return b
		}},
		{name: "cut names a non-predecessor authority", payload: func(p *NormalLossRecovery) { p.Cuts[0].Selected.Slot.Authority = Hash{9} }},
		{name: "open of another stream", open: func() []byte {
			o := f.stream
			o.Journal = fixtureUUID(0xbe)
			b, _ := EncodeNormal(NormalRecord{Stream: o, Sequence: 1, Operation: fixtureUUID(0xe3), Creator: f.successor.Sequencer, Payload: OriginOpen{Segment: fixtureUUID(0xe4), MaximumBytes: 1 << 20}})
			return b
		}},
		{name: "first frame is not an open", open: func() []byte {
			b, _ := EncodeNormal(f.record(f.payload())) // the loss frame itself, valid but not an open
			return b
		}},
	}
}
