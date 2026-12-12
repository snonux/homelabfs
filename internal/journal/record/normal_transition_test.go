package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

// Pinned independently of the encoder (RC12 golden vectors).
const (
	forwardedGoldenSHA256 = "29424de664cff1110708f3c9bdaad91edc6cf37a017d3abef42e3b2a842ea0b3"
	manifestGoldenSHA256  = "efc63c33012d8cb070cf2b73b3db78754df77f6da756e9fd1a463dc26a2bc5a2"
)

// transitionWorld is the fixture of the kind 17/18 tests: predecessor
// authority P (A=0x44, B=0x66), successor S (A'=0x66, B'=0x88), and a remote
// origin W=0xaa whose close report the successor pair holds.
type transitionWorld struct {
	pred, succ         NormalAuthority
	predHash, succHash Hash
	promise            TransitionPromise
	report             OriginCloseReport
	reportFrame        []byte
	reportRef          NormalRef
	w, a, b            Launch
}

func trStream(origin byte) OriginStream {
	return OriginStream{Cluster: fixtureUUID(1), Volume: fixtureUUID(0x11), Generation: fixtureUUID(0x22), Configuration: fixtureUUID(0x34), Epoch: 8, Origin: fixtureUUID(origin), Journal: fixtureUUID(origin + 1)}
}

func newTransitionWorld(t testing.TB) transitionWorld {
	t.Helper()
	g := normalFixture(t)
	w := transitionWorld{pred: g.Authority, w: g.OriginLaunch}
	w.a, w.b = Launch{fixtureUUID(0x66), fixtureUUID(0x67)}, Launch{fixtureUUID(0x88), fixtureUUID(0x89)}
	w.succ = g.Authority
	w.succ.Volumes = []NormalVolume{{Volume: fixtureUUID(0x11), Generation: fixtureUUID(0x22), Configuration: fixtureUUID(0x34), Epoch: 8, Replicas: g.Authority.Volumes[0].Replicas}}
	w.succ.RegistryRevision, w.succ.Sequencer, w.succ.OwnerPartner = 2, w.a, w.b
	var err error
	if w.predHash, err = NormalAuthorityHash(w.pred); err != nil {
		t.Fatal(err)
	}
	if w.succHash, err = NormalAuthorityHash(w.succ); err != nil {
		t.Fatal(err)
	}
	excl := NormalRef{Stream: trStream(0x44), Sequence: 9, Creator: w.pred.Sequencer, Kind: NormalCloseKind, SHA256: sha256.Sum256([]byte("excl"))}
	excl.Stream.Origin, excl.Stream.Journal = fixtureUUID(0x44), fixtureUUID(0x45)
	w.promise = TransitionPromise{Transition: fixtureUUID(0xe0), PredecessorAuthority: w.predHash, RegistryRevision: 2, Epoch: 8, Term: 3, Exclusions: []NormalRef{excl}}
	w.report = OriginCloseReport{Origin: w.w, Reporter: w.w, Promise: w.promise, State: 2, IssuedThrough: 4}
	w.reportFrame, err = EncodeNormal(NormalRecord{Stream: trStream(0xaa), Sequence: 5, Operation: fixtureUUID(0xe1), Creator: w.w, Payload: w.report})
	if err != nil {
		t.Fatal(err)
	}
	if w.reportRef, err = NormalReference(w.reportFrame); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w transitionWorld) forwarded(t testing.TB, holder Launch, seq uint64) ([]byte, NormalRef) {
	t.Helper()
	b, err := EncodeNormal(NormalRecord{Stream: trStream(holder.Node[0]), Sequence: seq, Operation: fixtureUUID(0xe2), Creator: holder,
		Payload: ForwardedReport{Transition: w.promise.Transition, Original: w.reportRef, Frame: w.reportFrame}})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := NormalReference(b)
	if err != nil {
		t.Fatal(err)
	}
	return b, ref
}

func (w transitionWorld) recovery() NormalRecovery {
	return NormalRecovery{Authority: w.succ, Predecessors: []NormalAuthority{w.pred}, IssuedThrough: 4,
		Graph: []RecoveryNode{{Frame: w.promise.Exclusions[0]}}, Reports: []OriginCloseReport{w.report}}
}

func (w transitionWorld) recoveryAt(t testing.TB, holder Launch, seq uint64, r NormalRecovery) ([]byte, NormalRef) {
	t.Helper()
	b, err := EncodeNormal(NormalRecord{Stream: trStream(holder.Node[0]), Sequence: seq, Operation: fixtureUUID(0xe3), Creator: holder, Payload: r})
	if err != nil {
		t.Fatal(err)
	}
	ref, err := NormalReference(b)
	if err != nil {
		t.Fatal(err)
	}
	return b, ref
}

func (w transitionWorld) manifest(recoveries []NormalRef, reports []NormalRef) TransitionManifest {
	if bytes.Compare(recoveries[0].Stream.Origin[:], recoveries[1].Stream.Origin[:]) > 0 {
		recoveries = []NormalRef{recoveries[1], recoveries[0]}
	}
	return TransitionManifest{Transition: w.promise.Transition, Trigger: ManifestSequencer, Predecessors: []Hash{w.predHash}, Successor: w.succHash,
		Promise: w.promise, Reservation: sha256.Sum256([]byte("etcd attempt value")), ReservationRevision: 41, Sequencer: w.a, Partner: w.b,
		Recoveries: recoveries, Reports: reports, Fences: []Hash{}, Frontend: fixtureUUID(0xf0)}
}

func (w transitionWorld) manifestAt(t testing.TB, holder Launch, seq uint64, m TransitionManifest) []byte {
	t.Helper()
	b, err := EncodeNormal(NormalRecord{Stream: trStream(holder.Node[0]), Sequence: seq, Operation: fixtureUUID(0xe4), Creator: holder, Payload: m})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTransitionKindNumbersAndEnvelope(t *testing.T) {
	if NormalForwardedReportKind != 17 || NormalTransitionManifestKind != 18 {
		t.Fatal("RC02 kind numbers changed")
	}
	w := newTransitionWorld(t)
	b, _ := w.forwarded(t, w.a, 3)
	if binary.BigEndian.Uint16(b[10:]) != 1 || binary.BigEndian.Uint16(b[12:]) != 17 {
		t.Fatalf("want HFSNREC 3.1 kind 17 envelope, got %x", b[:16])
	}
	_, err := DecodeNormal(withMinor(b, 0))
	requireError(t, err, Unsupported)
	// Kind 16 stays a hole: an envelope of kind 16 is unsupported, and no
	// reference may name it.
	hole := bytes.Clone(b)
	binary.BigEndian.PutUint16(hole[12:], 16)
	fixCRC(hole)
	_, err = DecodeNormal(hole)
	requireError(t, err, Unsupported)
	ref := w.reportRef
	ref.Kind = 16
	if _, err := marshal(ref); err == nil {
		t.Fatal("reference named the reserved kind 16")
	}
	ref.Kind = 19
	if _, err := marshal(ref); err == nil {
		t.Fatal("reference named an undefined kind 19")
	}
}

// forwardedLiteral hand-assembles the kind-17 vector around the codec-built
// enclosed report frame (opaque bytes to the outer literal).
func forwardedLiteral(w transitionWorld) []byte {
	u := func(b byte) []byte { return bytes.Repeat([]byte{b}, 16) }
	u64 := func(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }
	stream := func(o byte) []byte {
		return bytes.Join([][]byte{u(1), u(0x11), u(0x22), u(0x34), u64(8), u(o), u(o + 1)}, nil)
	}
	original := bytes.Join([][]byte{stream(0xaa), u64(5), w.w.Node[:], w.w.Incarnation[:], {0, 12}, w.reportRef.SHA256[:]}, nil)
	body := bytes.Join([][]byte{
		stream(0x66), u64(3), u(0xe2), u(0x66), u(0x67), make([]byte, 12), // creator header
		u(0xe0), original, // Transition, Original
		binary.BigEndian.AppendUint32(nil, uint32(len(w.reportFrame))), w.reportFrame,
	}, nil)
	return envelopeLiteral(17, body)
}

func envelopeLiteral(kind uint16, body []byte) []byte {
	b := []byte("HFSNREC\x00\x00\x03\x00\x01")
	b = binary.BigEndian.AppendUint16(b, kind)
	b = append(b, 0, 0)
	b = binary.BigEndian.AppendUint32(b, uint32(28+len(body)))
	b = binary.BigEndian.AppendUint32(b, uint32(len(body)))
	b = append(append(b, body...), 0, 0, 0, 0)
	fixCRC(b)
	return b
}

// manifestLiteral hand-assembles the kind-18 vector field by field. Every
// hash is a fill byte; the codec checks shape only, never the graph.
func manifestLiteral() []byte {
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
		stream(0x66), u64(6), u(0xe4), u(0x66), u(0x67), make([]byte, 12), // creator header (A')
		u(0xe0), {1}, // Transition, Trigger SEQUENCER
		n(1), h(0xa0), // Predecessors
		h(0xa1),                                                                // Successor
		u(0xe0), h(0xa0), u64(2), u64(8), u64(3), n(1), ref(0x44, 9, 12, 0xc0), // Promise
		h(0xa2), u64(41), // Reservation, ReservationRevision
		u(0x66), u(0x67), u(0x88), u(0x89), // Sequencer, Partner
		n(2), ref(0x66, 5, 10, 0xb0), ref(0x88, 5, 10, 0xb0), // Recoveries
		n(1), ref(0x66, 4, 17, 0xb1), // Reports
		n(1), h(0xf1), // Fences
		u(0xf0), // Frontend
	}, nil)
	return envelopeLiteral(18, body)
}

func manifestLiteralValue() (NormalRecord, TransitionManifest) {
	h := func(b byte) (x Hash) {
		for i := range x {
			x[i] = b
		}
		return x
	}
	ref := func(o byte, seq uint64, kind uint16, sum byte) NormalRef {
		return NormalRef{Stream: trStream(o), Sequence: seq, Creator: Launch{fixtureUUID(o), fixtureUUID(o + 1)}, Kind: kind, SHA256: h(sum)}
	}
	a, b := Launch{fixtureUUID(0x66), fixtureUUID(0x67)}, Launch{fixtureUUID(0x88), fixtureUUID(0x89)}
	m := TransitionManifest{Transition: fixtureUUID(0xe0), Trigger: ManifestSequencer, Predecessors: []Hash{h(0xa0)}, Successor: h(0xa1),
		Promise:     TransitionPromise{Transition: fixtureUUID(0xe0), PredecessorAuthority: h(0xa0), RegistryRevision: 2, Epoch: 8, Term: 3, Exclusions: []NormalRef{ref(0x44, 9, 12, 0xc0)}},
		Reservation: h(0xa2), ReservationRevision: 41, Sequencer: a, Partner: b,
		Recoveries: []NormalRef{ref(0x66, 5, 10, 0xb0), ref(0x88, 5, 10, 0xb0)}, Reports: []NormalRef{ref(0x66, 4, 17, 0xb1)},
		Fences: []Hash{h(0xf1)}, Frontend: fixtureUUID(0xf0)}
	return NormalRecord{Stream: trStream(0x66), Sequence: 6, Operation: fixtureUUID(0xe4), Creator: a, Payload: m}, m
}

func checkGoldenFile(t *testing.T, name, sum string, literal []byte) {
	t.Helper()
	b := golden(t, name)
	got := sha256.Sum256(b)
	if hex.EncodeToString(got[:]) != sum {
		t.Fatalf("%s literal changed: %d %x", name, len(b), got)
	}
	if !bytes.Equal(b, literal) {
		t.Fatal("literal file differs from the hand-assembled fields")
	}
}

func TestForwardedReportGolden(t *testing.T) {
	w := newTransitionWorld(t)
	lit := forwardedLiteral(w)
	checkGoldenFile(t, "normal3_forwarded_report", forwardedGoldenSHA256, lit)
	got, _ := w.forwarded(t, w.a, 3)
	if !bytes.Equal(got, lit) {
		t.Fatalf("encoder disagrees with the literal\n%x", got)
	}
	back, err := DecodeNormal(lit)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := EncodeNormal(back); err != nil || !bytes.Equal(again, lit) {
		t.Fatalf("round trip changed: %v", err)
	}
	// The fixed overhead is 398 bytes, so Frame is at most 8,388,210.
	if len(lit)-len(w.reportFrame) != 398 || MaxForwardedFrame+398 != MaxFrame {
		t.Fatalf("overhead %d", len(lit)-len(w.reportFrame))
	}
}

func TestTransitionManifestGolden(t *testing.T) {
	lit := manifestLiteral()
	checkGoldenFile(t, "normal3_transition_manifest", manifestGoldenSHA256, lit)
	r, _ := manifestLiteralValue()
	got, err := EncodeNormal(r)
	if err != nil || !bytes.Equal(got, lit) {
		t.Fatalf("encoder disagrees with the literal: %v\n%x", err, got)
	}
	back, err := DecodeNormal(lit)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := EncodeNormal(back); err != nil || !bytes.Equal(again, lit) {
		t.Fatalf("round trip changed: %v", err)
	}
}

func TestForwardedReportRefusals(t *testing.T) {
	w := newTransitionWorld(t)
	good, goodRef := w.forwarded(t, w.a, 3)
	encode := func(f ForwardedReport) error {
		_, err := EncodeNormal(NormalRecord{Stream: trStream(0x66), Sequence: 3, Operation: fixtureUUID(0xe2), Creator: w.a, Payload: f})
		return err
	}
	base := ForwardedReport{Transition: w.promise.Transition, Original: w.reportRef, Frame: w.reportFrame}
	for name, mutate := range map[string]func(*ForwardedReport){
		"nested forwarded report": func(f *ForwardedReport) { f.Original, f.Frame = goodRef, good },
		"original of kind 10":     func(f *ForwardedReport) { f.Original.Kind = NormalRecoveryKind },
		"hash differs":            func(f *ForwardedReport) { f.Original.SHA256[0] ^= 1 },
		"creator differs":         func(f *ForwardedReport) { f.Original.Creator.Incarnation[0] ^= 1 },
		"sequence differs":        func(f *ForwardedReport) { f.Original.Sequence++ },
		"truncated frame":         func(f *ForwardedReport) { f.Frame = f.Frame[:len(f.Frame)-1] },
		"over the size bound":     func(f *ForwardedReport) { f.Frame = make([]byte, MaxForwardedFrame+1) },
	} {
		t.Run(name, func(t *testing.T) {
			f := base
			f.Frame = bytes.Clone(base.Frame)
			mutate(&f)
			if err := encode(f); err == nil {
				t.Fatal("refusal expected")
			}
		})
	}
	if err := encode(base); err != nil {
		t.Fatal(err)
	}
}

func TestTransitionManifestRefusals(t *testing.T) {
	for name, mutate := range map[string]func(*TransitionManifest){
		"sequencer and partner on one node": func(m *TransitionManifest) { m.Partner.Node = m.Sequencer.Node },
		"successor among predecessors":      func(m *TransitionManifest) { m.Successor = m.Predecessors[0] },
		"promise of another transition":     func(m *TransitionManifest) { m.Promise.Transition[0] ^= 1 },
		"recovery of another kind":          func(m *TransitionManifest) { m.Recoveries[1].Kind = NormalCloseKind },
		"both recoveries at A": func(m *TransitionManifest) {
			r := m.Recoveries[0]
			r.Sequence++
			m.Recoveries[1] = r
		},
		"report of kind 10":  func(m *TransitionManifest) { m.Reports[0].Kind = NormalRecoveryKind },
		"no predecessor":     func(m *TransitionManifest) { m.Predecessors = nil },
		"trigger out of set": func(m *TransitionManifest) { m.Trigger = 4 },
	} {
		t.Run(name, func(t *testing.T) {
			r, m := manifestLiteralValue()
			mutate(&m)
			r.Payload = m
			if _, err := EncodeNormal(r); err == nil {
				t.Fatal("refusal expected")
			}
		})
	}
	r, _ := manifestLiteralValue()
	r.Creator, r.Stream = Launch{fixtureUUID(0xaa), fixtureUUID(0xab)}, trStream(0xaa)
	if _, err := EncodeNormal(r); err == nil {
		t.Fatal("manifest by a node other than sequencer or partner")
	}
}

// manifestCase is one complete kind-18 graph: A' holds its recovery and a
// forwarded copy of W's report, B' its recovery and the same forwarded copy.
type manifestCase struct {
	w      transitionWorld
	graph  ManifestGraph
	frames map[NormalRef][]byte
}

func newManifestCase(t testing.TB) manifestCase {
	w := newTransitionWorld(t)
	frames := map[NormalRef][]byte{}
	fa, fref := w.forwarded(t, w.a, 4)
	frames[fref] = fa
	ra, refA := w.recoveryAt(t, w.a, 5, w.recovery())
	rb, refB := w.recoveryAt(t, w.b, 5, w.recovery())
	frames[refA], frames[refB] = ra, rb
	m := w.manifest([]NormalRef{refA, refB}, []NormalRef{fref})
	return manifestCase{w: w, frames: frames, graph: ManifestGraph{A: w.manifestAt(t, w.a, 6, m), B: w.manifestAt(t, w.b, 6, m),
		Successor: w.succ, Predecessors: []NormalAuthority{w.pred}, Frames: frames}}
}

func TestVerifyTransitionManifest(t *testing.T) {
	if err := VerifyTransitionManifest(newManifestCase(t).graph); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range manifestMutations() {
		t.Run(name, func(t *testing.T) {
			c := newManifestCase(t)
			mutate(t, &c)
			if err := VerifyTransitionManifest(c.graph); err == nil {
				t.Fatal("refusal expected")
			}
		})
	}
}

// manifestMutations each break one kind-18 graph rule.
func manifestMutations() map[string]func(*testing.T, *manifestCase) {
	return map[string]func(*testing.T, *manifestCase){
		"successor input missing": func(_ *testing.T, c *manifestCase) { c.graph.Successor = c.w.pred },
		"predecessor input missing": func(_ *testing.T, c *manifestCase) {
			c.graph.Predecessors = nil
		},
		"extra predecessor input": func(_ *testing.T, c *manifestCase) {
			c.graph.Predecessors = append(c.graph.Predecessors, c.w.succ)
		},
		"copies differ": func(t *testing.T, c *manifestCase) {
			m := c.w.manifest(c.recoveries(), []NormalRef{})
			c.graph.B = c.w.manifestAt(t, c.w.b, 6, m)
		},
		"both copies at A": func(_ *testing.T, c *manifestCase) { c.graph.B = c.graph.A },
		"recovery bytes missing": func(_ *testing.T, c *manifestCase) {
			delete(c.frames, c.recoveries()[1])
		},
		"report bytes missing": func(_ *testing.T, c *manifestCase) {
			for ref := range c.frames {
				if ref.Kind == NormalForwardedReportKind {
					delete(c.frames, ref)
				}
			}
		},
		"recovery copies differ": func(t *testing.T, c *manifestCase) {
			r := c.w.recovery()
			r.IssuedThrough++
			rb, refB := c.w.recoveryAt(t, c.w.b, 5, r)
			delete(c.frames, c.recoveries()[1])
			c.frames[refB] = rb
			m := c.w.manifest([]NormalRef{c.recoveries()[0], refB}, c.reports())
			c.graph.A, c.graph.B = c.w.manifestAt(t, c.w.a, 6, m), c.w.manifestAt(t, c.w.b, 6, m)
		},
		"recovery report not listed in the manifest": func(t *testing.T, c *manifestCase) {
			m := c.w.manifest(c.recoveries(), []NormalRef{})
			c.graph.A, c.graph.B = c.w.manifestAt(t, c.w.a, 6, m), c.w.manifestAt(t, c.w.b, 6, m)
		},
		// Successor, predecessor and promise share one epoch: only the
		// "exceeds the predecessor" rule can refuse it (review round 1).
		"epoch does not exceed predecessor": func(t *testing.T, c *manifestCase) {
			c.w.succ.Volumes[0].Epoch = c.w.pred.Volumes[0].Epoch
			c.w.promise.Epoch = c.w.pred.Volumes[0].Epoch
			c.rebuild(t)
		},
	}
}

func (c *manifestCase) recoveries() []NormalRef {
	var out []NormalRef
	for ref := range c.frames {
		if ref.Kind == NormalRecoveryKind {
			out = append(out, ref)
		}
	}
	if len(out) == 2 && bytes.Compare(out[0].Stream.Origin[:], out[1].Stream.Origin[:]) > 0 {
		out[0], out[1] = out[1], out[0]
	}
	return out
}

func (c *manifestCase) reports() []NormalRef {
	var out []NormalRef
	for ref := range c.frames {
		if ref.Kind == NormalForwardedReportKind {
			out = append(out, ref)
		}
	}
	return out
}

// rebuild re-encodes the recoveries and manifests after a change to the
// successor authority.
func (c *manifestCase) rebuild(t *testing.T) {
	var err error
	if c.w.succHash, err = NormalAuthorityHash(c.w.succ); err != nil {
		t.Fatal(err)
	}
	for _, ref := range c.recoveries() {
		delete(c.frames, ref)
	}
	ra, refA := c.w.recoveryAt(t, c.w.a, 5, c.w.recovery())
	rb, refB := c.w.recoveryAt(t, c.w.b, 5, c.w.recovery())
	c.frames[refA], c.frames[refB] = ra, rb
	m := c.w.manifest([]NormalRef{refA, refB}, c.reports())
	c.graph.A, c.graph.B, c.graph.Successor = c.w.manifestAt(t, c.w.a, 6, m), c.w.manifestAt(t, c.w.b, 6, m), c.w.succ
}

func TestResolveForwardedStandsForOriginal(t *testing.T) {
	w := newTransitionWorld(t)
	fa, fref := w.forwarded(t, w.a, 4)
	out, err := ResolveForwarded(map[NormalRef][]byte{fref: fa})
	if err != nil || !bytes.Equal(out[w.reportRef], w.reportFrame) || !bytes.Equal(out[fref], fa) {
		t.Fatalf("original not resolved through forwarded bytes: %v", err)
	}
	// The enclosed creator is kept: the original ref names W, not A'.
	if w.reportRef.Creator != w.w {
		t.Fatal("forwarder became the report creator")
	}
	bad := bytes.Clone(w.reportFrame)
	bad[len(bad)-5] ^= 1
	if _, err := ResolveForwarded(map[NormalRef][]byte{fref: fa, w.reportRef: bad}); err == nil {
		t.Fatal("conflicting held original accepted")
	}
}
