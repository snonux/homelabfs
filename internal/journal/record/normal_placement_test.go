package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"strings"
	"testing"
)

// Pinned independently of the encoder (EM20 golden vectors).
const (
	placementTransitionGoldenSHA256 = "97f33759344de3d747d52134084d47f25caeeae90a6920ed2d6753683495dca9"
	placementReadinessGoldenSHA256  = "f8c9b3fcf0d3e4789eeea4e9fed5a579eb314c330cee93a906b4cf799c844c08"
)

// placementWorld is the EM20 fixture: predecessor authority P with S = {A=0x44,
// B=0x66, X=0x88, D=0xaa} and R(V) = {A, B, X}; the move successor has
// R'(V) = {A, B, D}. The admit fixture starts from S without D.
type placementWorld struct {
	pred, succ         NormalAuthority
	predHash, succHash Hash
	a, b, d            Launch
	x                  UUID
	frames             map[NormalRef][]byte
	promises           []NormalRef
	readiness          NormalRef
	readinessFrame     []byte
	boundary           NormalCut
}

func plStream(origin byte) OriginStream {
	return OriginStream{Cluster: fixtureUUID(1), Volume: fixtureUUID(0x11), Generation: fixtureUUID(0x22), Configuration: fixtureUUID(0x34), Epoch: 8, Origin: fixtureUUID(origin), Journal: fixtureUUID(origin + 1)}
}

func plCut(predHash Hash, a Launch, volume UUID, serial uint64) NormalCut {
	cert := NormalRef{Stream: plStream(a.Node[0]), Sequence: serial + 100, Creator: a, Kind: NormalSelectionKind, SHA256: sha256.Sum256([]byte{byte(serial)})}
	return NormalCut{Volume: volume, Selected: SelectedRef{Slot: OrderedSlot{Authority: predHash, Sequencer: a, Serial: serial}, Certificate: cert}}
}

func newPlacementWorld(t testing.TB, profile uint8) placementWorld {
	t.Helper()
	w := placementWorld{frames: map[NormalRef][]byte{}}
	w.a, w.b, w.d = Launch{fixtureUUID(0x44), fixtureUUID(0x45)}, Launch{fixtureUUID(0x66), fixtureUUID(0x67)}, Launch{fixtureUUID(0xaa), fixtureUUID(0xab)}
	w.x = fixtureUUID(0x88)
	w.pred = NormalAuthority{Cluster: fixtureUUID(1), Registry: fixtureUUID(2), RegistryRevision: 3, RecoveryGeneration: fixtureUUID(0x22), Closure: fixtureUUID(4), ManifestVersion: 1,
		Admitted:  []UUID{w.a.Node, w.b.Node, w.x, w.d.Node},
		Volumes:   []NormalVolume{{Volume: fixtureUUID(0x11), Generation: fixtureUUID(0x22), Configuration: fixtureUUID(0x33), Epoch: 7, Replicas: []UUID{w.a.Node, w.b.Node, w.x}}},
		Sequencer: w.a, OwnerPartner: w.b, FenceLineage: []Hash{sha256.Sum256([]byte("fence"))}}
	if profile == PlacementAdmit {
		w.pred.Admitted = []UUID{w.a.Node, w.b.Node, w.x}
	}
	w.succ = w.pred
	w.succ.Admitted = append([]UUID(nil), w.pred.Admitted...)
	w.succ.ManifestVersion = 2
	w.succ.Volumes = []NormalVolume{w.pred.Volumes[0]}
	w.succ.Volumes[0].Configuration, w.succ.Volumes[0].Epoch = fixtureUUID(0x34), 8
	switch profile {
	case PlacementMove:
		w.succ.Volumes[0].Replicas = []UUID{w.a.Node, w.b.Node, w.d.Node}
	case PlacementAdmit:
		w.succ.Admitted = []UUID{w.a.Node, w.b.Node, w.x, w.d.Node}
	}
	w.rehash(t)
	w.boundary = plCut(w.predHash, w.a, fixtureUUID(0x11), 9)
	holders := []Launch{w.a, w.b}
	if profile != PlacementReinstall {
		holders = append(holders, w.d)
	}
	for _, h := range holders {
		w.promises = append(w.promises, w.promiseAt(t, h))
	}
	sortRefs(w.promises)
	if profile == PlacementMove {
		w.readinessFrame, w.readiness = w.readinessAt(t, w.readinessPayload())
	}
	return w
}

func (w *placementWorld) rehash(t testing.TB) {
	t.Helper()
	var err error
	if w.predHash, err = NormalAuthorityHash(w.pred); err != nil {
		t.Fatal(err)
	}
	if w.succHash, err = NormalAuthorityHash(w.succ); err != nil {
		t.Fatal(err)
	}
}

func sortRefs(refs []NormalRef) {
	for i := range refs {
		for j := i + 1; j < len(refs); j++ {
			bi, _ := marshal(refs[i])
			bj, _ := marshal(refs[j])
			if bytes.Compare(bi, bj) > 0 {
				refs[i], refs[j] = refs[j], refs[i]
			}
		}
	}
}

func (w *placementWorld) promiseAt(t testing.TB, holder Launch) NormalRef {
	t.Helper()
	return w.promiseWith(t, holder, func(*TransitionPromise) {})
}

// promiseWith builds holder's promise frame, lets mutate change it, and
// registers the bytes.
func (w *placementWorld) promiseWith(t testing.TB, holder Launch, mutate func(*TransitionPromise)) NormalRef {
	t.Helper()
	excl := NormalRef{Stream: plStream(0x44), Sequence: 1, Creator: w.a, Kind: NormalOpen, SHA256: sha256.Sum256([]byte("anchor"))}
	p := TransitionPromise{Transition: fixtureUUID(0xe0), PredecessorAuthority: w.predHash, RegistryRevision: 3, Epoch: w.succ.Volumes[0].Epoch, Term: 4, Exclusions: []NormalRef{excl}}
	mutate(&p)
	b, err := EncodeNormal(NormalRecord{Stream: plStream(holder.Node[0]), Sequence: 20, Operation: fixtureUUID(0xe1), Creator: holder, Payload: p})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := NormalReference(b)
	if err != nil {
		t.Fatal(err)
	}
	w.frames[ref] = b
	return ref
}

func (w *placementWorld) readinessPayload() PlacementReadiness {
	return PlacementReadiness{Transition: fixtureUUID(0xe0), Volume: fixtureUUID(0x11), Predecessor: w.predHash, Checkpoint: sha256.Sum256([]byte("checkpoint c0")),
		Base: plCut(w.predHash, w.a, fixtureUUID(0x11), 5), Through: w.boundary, Replay: sha256.Sum256([]byte("replay")), Reserve: 1 << 30}
}

func (w *placementWorld) readinessAt(t testing.TB, p PlacementReadiness) ([]byte, NormalRef) {
	t.Helper()
	b, err := EncodeNormal(NormalRecord{Stream: plStream(w.d.Node[0]), Sequence: 21, Operation: fixtureUUID(0xe2), Creator: w.d, Payload: p})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := NormalReference(b)
	if err != nil {
		t.Fatal(err)
	}
	w.frames[ref] = b
	return b, ref
}

func (w *placementWorld) transition(profile uint8) PlacementTransition {
	p := PlacementTransition{Transition: fixtureUUID(0xe0), Profile: profile, Predecessor: w.predHash, Successor: w.succHash,
		Reservation: sha256.Sum256([]byte("etcd attempt")), ReservationRevision: 51, Sequencer: w.a, Partner: w.b,
		Supersedes: []UUID{}, Boundary: []NormalCut{w.boundary}, IssuedThrough: 9, Promises: w.promises, Frontend: fixtureUUID(0xf0)}
	switch profile {
	case PlacementMove:
		d, r := w.d, w.readiness
		p.Target, p.Move, p.Readiness = &d, &PlacementMoveSpec{Volume: fixtureUUID(0x11), Leaving: w.x}, &r
	case PlacementAdmit:
		d := w.d
		p.Target = &d
	case PlacementReinstall:
		p.Supersedes = []UUID{fixtureUUID(0xdd)}
	}
	return p
}

func (w *placementWorld) transitionAt(t testing.TB, holder Launch, p PlacementTransition) []byte {
	t.Helper()
	b, err := EncodeNormal(NormalRecord{Stream: plStream(holder.Node[0]), Sequence: 22, Operation: fixtureUUID(0xe3), Creator: holder, Payload: p})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (w *placementWorld) graph(t testing.TB, p PlacementTransition) PlacementGraph {
	t.Helper()
	return PlacementGraph{A: w.transitionAt(t, w.a, p), B: w.transitionAt(t, w.b, p), Successor: w.succ, Predecessor: w.pred, Frames: w.frames}
}

func TestPlacementKindNumbersAndEnvelope(t *testing.T) {
	if NormalPlacementTransitionKind != 28 || NormalPlacementReadinessKind != 29 {
		t.Fatal("EM20 kind numbers left the X01 range 28-29")
	}
	if !KnownNormalKind(28) || !KnownNormalKind(29) || KnownNormalKind(30) || KnownNormalKind(27) {
		t.Fatal("kind registry does not hold exactly 28 and 29 for nr3")
	}
	w := newPlacementWorld(t, PlacementMove)
	b := w.transitionAt(t, w.a, w.transition(PlacementMove))
	if binary.BigEndian.Uint16(b[10:]) != 3 || binary.BigEndian.Uint16(b[12:]) != 28 {
		t.Fatalf("want HFSNREC 3.3 kind 28 envelope, got %x", b[:16])
	}
	// An older reader (minor 0..2) rejects the new kind: the minor gates it.
	for _, minor := range []uint16{0, 1, 2} {
		_, err := DecodeNormal(withMinor(b, minor))
		requireError(t, err, Unsupported)
	}
	if binary.BigEndian.Uint16(w.readinessFrame[10:]) != 3 || binary.BigEndian.Uint16(w.readinessFrame[12:]) != 29 {
		t.Fatalf("want HFSNREC 3.3 kind 29 envelope, got %x", w.readinessFrame[:16])
	}
	// The kind-18 manifest keeps its closed trigger enum: no placement cast.
	m := TransitionManifest{Trigger: 4}
	if _, err := marshal(m); err == nil {
		t.Fatal("kind 18 accepted a placement trigger")
	}
}

func placementLiteral() []byte {
	u := func(b byte) []byte { return bytes.Repeat([]byte{b}, 16) }
	h := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
	u64 := func(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }
	n := func(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
	stream := func(o byte) []byte {
		return bytes.Join([][]byte{u(1), u(0x11), u(0x22), u(0x34), u64(8), u(o), u(o + 1)}, nil)
	}
	ref := func(o byte, seq uint64, kind uint16, sum byte) []byte {
		return bytes.Join([][]byte{stream(o), u64(seq), u(o), u(o + 1), binary.BigEndian.AppendUint16(nil, kind), h(sum)}, nil)
	}
	body := bytes.Join([][]byte{
		stream(0x44), u64(22), u(0xe3), u(0x44), u(0x45), make([]byte, 12), // creator header (A)
		u(0xe0), {1}, // Transition, Profile MOVE
		h(0xa0), h(0xa1), // Predecessor, Successor
		h(0xa2), u64(51), // Reservation, ReservationRevision
		u(0x44), u(0x45), u(0x66), u(0x67), // Sequencer, Partner
		{1}, u(0xaa), u(0xab), // Target D
		{1}, u(0x11), u(0x88), // Move: Volume V, Leaving X
		n(0),                                                                      // Supersedes
		n(1), u(0x11), h(0xa0), u(0x44), u(0x45), u64(9), ref(0x44, 109, 6, 0xb9), // Boundary
		u64(9),                                                                          // IssuedThrough
		n(3), ref(0x44, 20, 13, 0xc4), ref(0x66, 20, 13, 0xc6), ref(0xaa, 20, 13, 0xca), // Promises
		{1}, ref(0xaa, 21, 29, 0xd0), // Readiness
		u(0xf0), // Frontend
	}, nil)
	return placementEnvelopeLiteral(28, body)
}

func placementLiteralValue() NormalRecord {
	hh := fixtureUUIDHash
	ref := func(o byte, seq uint64, kind uint16, sum byte) NormalRef {
		return NormalRef{Stream: plStream(o), Sequence: seq, Creator: Launch{fixtureUUID(o), fixtureUUID(o + 1)}, Kind: kind, SHA256: hh(sum)}
	}
	a, b, d := Launch{fixtureUUID(0x44), fixtureUUID(0x45)}, Launch{fixtureUUID(0x66), fixtureUUID(0x67)}, Launch{fixtureUUID(0xaa), fixtureUUID(0xab)}
	r := ref(0xaa, 21, 29, 0xd0)
	p := PlacementTransition{Transition: fixtureUUID(0xe0), Profile: PlacementMove, Predecessor: hh(0xa0), Successor: hh(0xa1), Reservation: hh(0xa2), ReservationRevision: 51,
		Sequencer: a, Partner: b, Target: &d, Move: &PlacementMoveSpec{Volume: fixtureUUID(0x11), Leaving: fixtureUUID(0x88)}, Supersedes: []UUID{},
		Boundary:      []NormalCut{{Volume: fixtureUUID(0x11), Selected: SelectedRef{Slot: OrderedSlot{Authority: hh(0xa0), Sequencer: a, Serial: 9}, Certificate: ref(0x44, 109, NormalSelectionKind, 0xb9)}}},
		IssuedThrough: 9, Promises: []NormalRef{ref(0x44, 20, NormalPromiseKind, 0xc4), ref(0x66, 20, NormalPromiseKind, 0xc6), ref(0xaa, 20, NormalPromiseKind, 0xca)},
		Readiness: &r, Frontend: fixtureUUID(0xf0)}
	return NormalRecord{Stream: plStream(0x44), Sequence: 22, Operation: fixtureUUID(0xe3), Creator: a, Payload: p}
}

func readinessLiteral() []byte {
	u := func(b byte) []byte { return bytes.Repeat([]byte{b}, 16) }
	h := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
	u64 := func(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }
	stream := func(o byte) []byte {
		return bytes.Join([][]byte{u(1), u(0x11), u(0x22), u(0x34), u64(8), u(o), u(o + 1)}, nil)
	}
	cut := func(serial uint64, sum byte) []byte {
		cert := bytes.Join([][]byte{stream(0x44), u64(serial + 100), u(0x44), u(0x45), {0, 6}, h(sum)}, nil)
		return bytes.Join([][]byte{u(0x11), h(0xa0), u(0x44), u(0x45), u64(serial), cert}, nil)
	}
	body := bytes.Join([][]byte{
		stream(0xaa), u64(21), u(0xe2), u(0xaa), u(0xab), make([]byte, 12), // creator header (D)
		u(0xe0), u(0x11), h(0xa0), h(0xa3), // Transition, Volume, Predecessor, Checkpoint
		cut(5, 0xb5), cut(9, 0xb9), // Base c0, Through b
		h(0xa4), u64(1 << 30), // Replay, Reserve
	}, nil)
	return placementEnvelopeLiteral(29, body)
}

func readinessLiteralValue() NormalRecord {
	hh := fixtureUUIDHash
	a := Launch{fixtureUUID(0x44), fixtureUUID(0x45)}
	cut := func(serial uint64, sum byte) NormalCut {
		cert := NormalRef{Stream: plStream(0x44), Sequence: serial + 100, Creator: a, Kind: NormalSelectionKind, SHA256: hh(sum)}
		return NormalCut{Volume: fixtureUUID(0x11), Selected: SelectedRef{Slot: OrderedSlot{Authority: hh(0xa0), Sequencer: a, Serial: serial}, Certificate: cert}}
	}
	p := PlacementReadiness{Transition: fixtureUUID(0xe0), Volume: fixtureUUID(0x11), Predecessor: hh(0xa0), Checkpoint: hh(0xa3), Base: cut(5, 0xb5), Through: cut(9, 0xb9), Replay: hh(0xa4), Reserve: 1 << 30}
	return NormalRecord{Stream: plStream(0xaa), Sequence: 21, Operation: fixtureUUID(0xe2), Creator: Launch{fixtureUUID(0xaa), fixtureUUID(0xab)}, Payload: p}
}

func placementEnvelopeLiteral(kind uint16, body []byte) []byte {
	b := []byte("HFSNREC\x00\x00\x03\x00\x03")
	b = binary.BigEndian.AppendUint16(b, kind)
	b = append(b, 0, 0)
	b = binary.BigEndian.AppendUint32(b, uint32(28+len(body)))
	b = binary.BigEndian.AppendUint32(b, uint32(len(body)))
	b = append(append(b, body...), 0, 0, 0, 0)
	fixCRC(b)
	return b
}

func checkPlacementGolden(t *testing.T, name, sum string, literal []byte, value NormalRecord) {
	t.Helper()
	checkGoldenFile(t, name, sum, literal)
	got, err := EncodeNormal(value)
	if err != nil || !bytes.Equal(got, literal) {
		t.Fatalf("encoder disagrees with the literal: %v\n%x", err, got)
	}
	back, err := DecodeNormal(literal)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := EncodeNormal(back); err != nil || !bytes.Equal(again, literal) {
		t.Fatalf("round trip changed: %v", err)
	}
}

func TestPlacementTransitionGolden(t *testing.T) {
	checkPlacementGolden(t, "normal3_placement_transition", placementTransitionGoldenSHA256, placementLiteral(), placementLiteralValue())
}

func TestPlacementReadinessGolden(t *testing.T) {
	checkPlacementGolden(t, "normal3_placement_readiness", placementReadinessGoldenSHA256, readinessLiteral(), readinessLiteralValue())
}

func encodePlacement(p PlacementTransition, creator Launch) error {
	_, err := EncodeNormal(NormalRecord{Stream: plStream(creator.Node[0]), Sequence: 22, Operation: fixtureUUID(0xe3), Creator: creator, Payload: p})
	return err
}

// TestPlacementTransitionRefusals covers the context-free kind-28 move rules.
func TestPlacementTransitionRefusals(t *testing.T) {
	w := newPlacementWorld(t, PlacementMove)
	encode := encodePlacement
	if err := encode(w.transition(PlacementMove), w.a); err != nil {
		t.Fatalf("valid move refused: %v", err)
	}
	if err := encode(w.transition(PlacementMove), w.d); err == nil {
		t.Fatal("a target-created placement transition was accepted")
	}
	runMoveRefusals(t, w, map[string]func(*PlacementTransition){
		"profile 0":                func(p *PlacementTransition) { p.Profile = 0 },
		"profile 4":                func(p *PlacementTransition) { p.Profile = 4 },
		"same pair node":           func(p *PlacementTransition) { p.Partner = Launch{w.a.Node, fixtureUUID(0x99)} },
		"successor is predecessor": func(p *PlacementTransition) { p.Successor = p.Predecessor },
		"move without target":      func(p *PlacementTransition) { p.Target = nil },
		"move without move spec":   func(p *PlacementTransition) { p.Move = nil },
		"move without readiness":   func(p *PlacementTransition) { p.Readiness = nil },
		"target is A":              func(p *PlacementTransition) { p.Target = &w.a },
		"target is B":              func(p *PlacementTransition) { p.Target = &w.b },
		"leaving is A": func(p *PlacementTransition) {
			p.Move = &PlacementMoveSpec{Volume: fixtureUUID(0x11), Leaving: w.a.Node}
		},
		"leaving is B": func(p *PlacementTransition) {
			p.Move = &PlacementMoveSpec{Volume: fixtureUUID(0x11), Leaving: w.b.Node}
		},
		"leaving is target": func(p *PlacementTransition) {
			p.Move = &PlacementMoveSpec{Volume: fixtureUUID(0x11), Leaving: w.d.Node}
		},
		"move volume not in b": func(p *PlacementTransition) { p.Move = &PlacementMoveSpec{Volume: fixtureUUID(0x12), Leaving: w.x} },
	})
}

// TestPlacementMoveRefRefusals covers the boundary, promise and readiness refs.
func TestPlacementMoveRefRefusals(t *testing.T) {
	w := newPlacementWorld(t, PlacementMove)
	x := Launch{w.x, fixtureUUID(0x89)}
	runMoveRefusals(t, w, map[string]func(*PlacementTransition){
		"33 boundary cuts": func(p *PlacementTransition) {
			p.Boundary = []NormalCut{w.boundary}
			for b := byte(0x80); b < 0xa0; b++ {
				p.Boundary = append(p.Boundary, plCut(w.predHash, w.a, fixtureUUID(b), 9))
			}
		},
		"cut of another authority": func(p *PlacementTransition) { p.Boundary = []NormalCut{plCut(w.succHash, w.a, fixtureUUID(0x11), 9)} },
		"cut of another sequencer": func(p *PlacementTransition) { p.Boundary = []NormalCut{plCut(w.predHash, w.b, fixtureUUID(0x11), 9)} },
		"cut past issued frontier": func(p *PlacementTransition) { p.IssuedThrough = 8 },
		"promise of another kind": func(p *PlacementTransition) {
			r := p.Promises[0]
			r.Kind = NormalCloseKind
			p.Promises = []NormalRef{r, p.Promises[1], p.Promises[2]}
		},
		"promise by X": func(p *PlacementTransition) {
			p.Promises = []NormalRef{p.Promises[0], p.Promises[1], w.promiseAt(t, x)}
		},
		"promise of D missing":      func(p *PlacementTransition) { p.Promises = p.Promises[:2] },
		"readiness of another kind": func(p *PlacementTransition) { r := *p.Readiness; r.Kind = NormalResultKind; p.Readiness = &r },
		"readiness by A": func(p *PlacementTransition) {
			r := *p.Readiness
			r.Stream, r.Creator = plStream(0x44), w.a
			p.Readiness = &r
		},
		"move superseding": func(p *PlacementTransition) { p.Supersedes = []UUID{fixtureUUID(0xdd)} },
	})
}

func runMoveRefusals(t *testing.T, w placementWorld, cases map[string]func(*PlacementTransition)) {
	t.Helper()
	for name, mutate := range cases {
		p := w.transition(PlacementMove)
		mutate(&p)
		err := encodePlacement(p, w.a)
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
		t.Logf("%s: %v", name, err)
	}
}

// TestPlacementAdmitReinstallRefusals covers the ADMIT and REINSTALL shapes.
func TestPlacementAdmitReinstallRefusals(t *testing.T) {
	w := newPlacementWorld(t, PlacementMove)
	encode := encodePlacement
	admit := newPlacementWorld(t, PlacementAdmit)
	for name, mutate := range map[string]func(*PlacementTransition){
		"admit with move spec": func(p *PlacementTransition) { p.Move = &PlacementMoveSpec{Volume: fixtureUUID(0x11), Leaving: w.x} },
		"admit with readiness": func(p *PlacementTransition) { r := w.readiness; p.Readiness = &r },
		"admit without target": func(p *PlacementTransition) { p.Target = nil },
	} {
		p := admit.transition(PlacementAdmit)
		mutate(&p)
		if err := encode(p, admit.a); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	re := newPlacementWorld(t, PlacementReinstall)
	for name, mutate := range map[string]func(*PlacementTransition){
		"reinstall with target":       func(p *PlacementTransition) { p.Target = &w.d },
		"reinstall without supersede": func(p *PlacementTransition) { p.Supersedes = []UUID{} },
		"reinstall with D promise":    func(p *PlacementTransition) { p.Promises = w.promises },
	} {
		p := re.transition(PlacementReinstall)
		mutate(&p)
		if err := encode(p, re.b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestPlacementReadinessRefusals(t *testing.T) {
	w := newPlacementWorld(t, PlacementMove)
	for name, mutate := range map[string]func(*PlacementReadiness){
		"base of another volume":    func(p *PlacementReadiness) { p.Base = plCut(w.predHash, w.a, fixtureUUID(0x12), 5) },
		"through of another volume": func(p *PlacementReadiness) { p.Through = plCut(w.predHash, w.a, fixtureUUID(0x12), 9) },
		"base after through":        func(p *PlacementReadiness) { p.Base = plCut(w.predHash, w.a, fixtureUUID(0x11), 10) },
		"through of successor":      func(p *PlacementReadiness) { p.Through = plCut(w.succHash, w.a, fixtureUUID(0x11), 9) },
		"sequencers differ":         func(p *PlacementReadiness) { p.Base = plCut(w.predHash, w.b, fixtureUUID(0x11), 5) },
		"zero reserve":              func(p *PlacementReadiness) { p.Reserve = 0 },
	} {
		p := w.readinessPayload()
		mutate(&p)
		if _, err := EncodeNormal(NormalRecord{Stream: plStream(0xaa), Sequence: 21, Operation: fixtureUUID(0xe2), Creator: w.d, Payload: p}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestVerifyPlacementTransitionProfiles(t *testing.T) {
	for name, profile := range map[string]uint8{"move": PlacementMove, "admit": PlacementAdmit, "reinstall": PlacementReinstall} {
		w := newPlacementWorld(t, profile)
		if _, err := VerifyPlacementTransition(w.graph(t, w.transition(profile))); err != nil {
			t.Errorf("%s: valid graph refused: %v", name, err)
		}
	}
}

// placementNegative starts from a valid world of profile and breaks one
// graph rule.
type placementNegative struct {
	profile uint8
	mutate  func(t *testing.T, w *placementWorld, g *PlacementGraph)
}

// placementWant pins the refusal text of cases an earlier rule could
// otherwise refuse in place of the rule they are named for.
var placementWant = map[string]string{
	"epoch does not grow": "closure, pair, volume or epoch binding",
}

func runPlacementNegatives(t *testing.T, cases map[string]placementNegative) {
	t.Helper()
	for name, c := range cases {
		w := newPlacementWorld(t, c.profile)
		g := w.graph(t, w.transition(c.profile))
		c.mutate(t, &w, &g)
		_, err := VerifyPlacementTransition(g)
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if want := placementWant[name]; want != "" && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: refused for another reason: %v", name, err)
		}
		t.Logf("%s: %v", name, err)
	}
}

// TestVerifyPlacementPairNegatives covers the copy and authority binding rules.
func TestVerifyPlacementPairNegatives(t *testing.T) {
	runPlacementNegatives(t, map[string]placementNegative{
		"copies differ": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			p := w.transition(PlacementMove)
			p.Frontend = fixtureUUID(0xf1)
			g.B = w.transitionAt(t, w.b, p)
		}},
		"same creator twice": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) { g.B = g.A }},
		"predecessor missing": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			g.Predecessor.ManifestVersion = 9
		}},
		"successor missing": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			g.Successor.ManifestVersion = 9
		}},
	})
}

// TestVerifyPlacementMoveNegatives covers the MOVE S/R and authority rules.
func TestVerifyPlacementMoveNegatives(t *testing.T) {
	runPlacementNegatives(t, map[string]placementNegative{
		"R grows instead of replacing": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.succ.Volumes[0].Replicas = []UUID{w.a.Node, w.b.Node, w.x, w.d.Node}
			w.regraph(t, g, PlacementMove)
		}},
		"X stays, other replica leaves": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.pred.Admitted = []UUID{w.a.Node, w.b.Node, w.x, fixtureUUID(0x99), w.d.Node}
			w.pred.Volumes[0].Replicas = []UUID{w.a.Node, w.b.Node, w.x, fixtureUUID(0x99)}
			w.succ.Admitted = w.pred.Admitted
			w.succ.Volumes[0].Replicas = []UUID{w.a.Node, w.b.Node, w.x, w.d.Node}
			w.regraph(t, g, PlacementMove)
		}},
		"D already in R": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.pred.Volumes[0].Replicas = []UUID{w.a.Node, w.b.Node, w.x, w.d.Node}
			w.succ.Volumes[0].Replicas = []UUID{w.a.Node, w.b.Node, w.d.Node}
			w.regraph(t, g, PlacementMove)
		}},
		"D not yet in S (move before admit)": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.pred.Admitted = []UUID{w.a.Node, w.b.Node, w.x}
			w.regraph(t, g, PlacementMove)
		}},
		"move shrinks S": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.succ.Admitted = []UUID{w.a.Node, w.b.Node, w.d.Node}
			w.regraph(t, g, PlacementMove)
		}},
		"pair changes": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.succ.OwnerPartner = Launch{w.d.Node, w.d.Incarnation}
			w.regraph(t, g, PlacementMove)
		}},
		// Promises follow the successor epoch (promiseWith), so only the
		// epoch-growth rule can refuse this case.
		"epoch does not grow": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.succ.Volumes[0].Epoch = 7
			w.regraph(t, g, PlacementMove)
		}},
		"closure changes": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.succ.Closure = fixtureUUID(5)
			w.regraph(t, g, PlacementMove)
		}},
		"volume set changes": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			v := w.succ.Volumes[0]
			v.Volume = fixtureUUID(0x12)
			w.succ.Volumes = []NormalVolume{w.succ.Volumes[0], v}
			w.regraph(t, g, PlacementMove)
		}},
	})
}

// TestVerifyPlacementRefNegatives covers the promise and readiness refs and
// the ADMIT and REINSTALL S/R rules.
func TestVerifyPlacementRefNegatives(t *testing.T) {
	runPlacementNegatives(t, map[string]placementNegative{
		"readiness bytes missing": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			delete(g.Frames, w.readiness)
		}},
		"readiness through is not b": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			r := w.readinessPayload()
			r.Through = plCut(w.predHash, w.a, fixtureUUID(0x11), 8)
			_, w.readiness = w.readinessAt(t, r)
			*g = w.graph(t, w.transition(PlacementMove))
		}},
		"promise bytes missing": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			delete(g.Frames, w.promises[0])
		}},
		"admit with D already in S": {PlacementAdmit, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.pred.Admitted = w.succ.Admitted
			w.regraph(t, g, PlacementAdmit)
		}},
		"admit changes R": {PlacementAdmit, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.succ.Volumes[0].Replicas = []UUID{w.a.Node, w.b.Node, w.d.Node}
			w.regraph(t, g, PlacementAdmit)
		}},
		"admit adds two nodes": {PlacementAdmit, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.succ.Admitted = []UUID{w.a.Node, w.b.Node, w.x, fixtureUUID(0x99), w.d.Node}
			w.regraph(t, g, PlacementAdmit)
		}},
		"reinstall changes S": {PlacementReinstall, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.succ.Admitted = []UUID{w.a.Node, w.b.Node, w.x}
			w.regraph(t, g, PlacementReinstall)
		}},
	})
}

// TestPlacementSuccessorRMemberOutsideS pins "S without R members": an
// authority whose R names a node outside S does not even hash.
func TestPlacementSuccessorRMemberOutsideS(t *testing.T) {
	w := newPlacementWorld(t, PlacementMove)
	w.succ.Admitted = []UUID{w.a.Node, w.b.Node, w.x}
	if _, err := NormalAuthorityHash(w.succ); err == nil {
		t.Fatal("authority with an R member outside S was accepted")
	}
}

// regraph re-hashes both authorities and rebuilds the promises, readiness and
// both copies, so a test breaks exactly the authority rule it names.
func (w *placementWorld) regraph(t *testing.T, g *PlacementGraph, profile uint8) {
	t.Helper()
	w.rehash(t)
	w.frames, w.promises = map[NormalRef][]byte{}, nil
	w.boundary = plCut(w.predHash, w.a, fixtureUUID(0x11), 9)
	holders := []Launch{w.a, w.b}
	if profile != PlacementReinstall {
		holders = append(holders, w.d)
	}
	for _, h := range holders {
		w.promises = append(w.promises, w.promiseAt(t, h))
	}
	sortRefs(w.promises)
	if profile == PlacementMove {
		w.readinessFrame, w.readiness = w.readinessAt(t, w.readinessPayload())
	}
	*g = w.graph(t, w.transition(profile))
}

// replaceDPromise swaps D's promise for one that mutate changed and rebuilds
// both copies.
func (w *placementWorld) replaceDPromise(t *testing.T, g *PlacementGraph, mutate func(*TransitionPromise)) {
	t.Helper()
	for i, r := range w.promises {
		if r.Creator == w.d {
			w.promises[i] = w.promiseWith(t, w.d, mutate)
		}
	}
	sortRefs(w.promises)
	*g = w.graph(t, w.transition(PlacementMove))
}

// twoVolumes turns the move world into a two-member closure: volume 0x12
// (R = {A, B, X}, unchanged) joins V = 0x11, and the boundary holds one cut
// per member. extra changes the readiness payload before it is written.
func (w *placementWorld) twoVolumes(t *testing.T, g *PlacementGraph, extra func(*PlacementReadiness)) {
	t.Helper()
	second := w.pred.Volumes[0]
	second.Volume, second.Configuration = fixtureUUID(0x12), fixtureUUID(0x35)
	w.pred.Volumes = append(w.pred.Volumes, second)
	second.Configuration, second.Epoch = fixtureUUID(0x36), 8
	w.succ.Volumes = append(w.succ.Volumes, second)
	w.regraph(t, g, PlacementMove)
	r := w.readinessPayload()
	extra(&r)
	_, w.readiness = w.readinessAt(t, r)
	p := w.transition(PlacementMove)
	p.Boundary = []NormalCut{w.boundary, plCut(w.predHash, w.a, fixtureUUID(0x12), 9)}
	*g = w.graph(t, p)
}

// TestVerifyPlacementBindingNegatives breaks one promise, readiness or
// authority binding at a time (review round 1, mutants m2, m3, m4, m9, m10,
// m11, m13-m16).
func TestVerifyPlacementBindingNegatives(t *testing.T) {
	runPlacementNegatives(t, map[string]placementNegative{
		"promise of another attempt": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.replaceDPromise(t, g, func(p *TransitionPromise) { p.Transition = fixtureUUID(0xe9) })
		}},
		"promise over another predecessor": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.replaceDPromise(t, g, func(p *TransitionPromise) { p.PredecessorAuthority = w.succHash })
		}},
		"promise at another epoch": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.replaceDPromise(t, g, func(p *TransitionPromise) { p.Epoch = 9 })
		}},
		"readiness of another attempt": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			r := w.readinessPayload()
			r.Transition = fixtureUUID(0xe9)
			_, w.readiness = w.readinessAt(t, r)
			*g = w.graph(t, w.transition(PlacementMove))
		}},
		"readiness for the non-moving member": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.twoVolumes(t, g, func(r *PlacementReadiness) {
				r.Volume = fixtureUUID(0x12)
				r.Base = plCut(w.predHash, w.a, fixtureUUID(0x12), 5)
				r.Through = plCut(w.predHash, w.a, fixtureUUID(0x12), 9)
			})
		}},
		"boundary with an extra cut": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			p := w.transition(PlacementMove)
			p.Boundary = []NormalCut{w.boundary, plCut(w.predHash, w.a, fixtureUUID(0x12), 9)}
			*g = w.graph(t, p)
		}},
		"successor registry revision lower": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.succ.RegistryRevision = 2
			w.regraph(t, g, PlacementMove)
		}},
		"successor of another registry": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.succ.Registry = fixtureUUID(9)
			w.regraph(t, g, PlacementMove)
		}},
		"successor of another recovery generation": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.succ.RecoveryGeneration = fixtureUUID(0x23)
			w.regraph(t, g, PlacementMove)
		}},
		"successor member of another generation": {PlacementMove, func(t *testing.T, w *placementWorld, g *PlacementGraph) {
			w.succ.Volumes[0].Generation = fixtureUUID(0x23)
			w.regraph(t, g, PlacementMove)
		}},
	})
}

// TestVerifyPlacementTwoVolumeMove is the positive control of the two-member
// fixture: moving V's replica while the other member keeps its R passes.
func TestVerifyPlacementTwoVolumeMove(t *testing.T) {
	w := newPlacementWorld(t, PlacementMove)
	var g PlacementGraph
	w.twoVolumes(t, &g, func(*PlacementReadiness) {})
	if _, err := VerifyPlacementTransition(g); err != nil {
		t.Fatalf("valid two-member move refused: %v", err)
	}
}
