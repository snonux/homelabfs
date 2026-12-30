package record

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"sort"
	"strings"
	"testing"
)

// lifetimeFixture is the R17 re-seal worked example on normalFixture: node O
// (0xaa) with stream S = g.Origin, launch0 = g.OriginLaunch, and continuous A.
type lifetimeFixture struct {
	g                         NormalGrant
	launch0, launch1, launch2 Launch
	authority, other          Hash // other: same Sequencer, next ManifestVersion
	authorityBytes            []byte
	installed                 [][]byte
	frames                    map[NormalRef][]byte
	nodes                     map[NormalRef]RecoveryNode
}

func newLifetimeFixture(t testing.TB) *lifetimeFixture {
	t.Helper()
	g := normalFixture(t)
	h, err := NormalAuthorityHash(g.Authority)
	if err != nil {
		t.Fatal(err)
	}
	b, err := EncodeNormalAuthority(g.Authority)
	if err != nil {
		t.Fatal(err)
	}
	a2 := g.Authority
	a2.ManifestVersion++
	h2, err := NormalAuthorityHash(a2)
	if err != nil {
		t.Fatal(err)
	}
	b2, err := EncodeNormalAuthority(a2)
	if err != nil {
		t.Fatal(err)
	}
	return &lifetimeFixture{g: g, launch0: g.OriginLaunch, launch1: Launch{g.OriginLaunch.Node, fixtureUUID(0xc1)}, launch2: Launch{g.OriginLaunch.Node, fixtureUUID(0xc2)}, authority: h, other: h2, authorityBytes: b, installed: [][]byte{b, b2}, frames: map[NormalRef][]byte{}, nodes: map[NormalRef]RecoveryNode{}}
}

// requireMessage fails unless err is non-nil and names the expected rule.
func requireMessage(t testing.TB, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("want error %q, got %v", want, err)
	}
}

func sortedRefs(refs []NormalRef) []NormalRef {
	seen := map[NormalRef]bool{}
	out := []NormalRef{}
	for _, ref := range refs {
		if !seen[ref] {
			seen[ref] = true
			out = append(out, ref)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		x, _ := sortKey(out[i])
		y, _ := sortKey(out[j])
		return bytes.Compare(x, y) < 0
	})
	return out
}

// add encodes r, stores its bytes and records a graph node naming every typed
// dependency of the payload.
func (f *lifetimeFixture) add(t testing.TB, r NormalRecord) NormalRef {
	t.Helper()
	b, err := EncodeNormal(r)
	if err != nil {
		t.Fatalf("encode %T: %v", r.Payload, err)
	}
	ref, err := NormalReference(b)
	if err != nil {
		t.Fatal(err)
	}
	f.frames[ref] = b
	f.nodes[ref] = RecoveryNode{ref, sortedRefs(normalDependencies(r.Payload))}
	return ref
}

func (f *lifetimeFixture) origin(seq uint64, creator Launch, payload any) NormalRecord {
	return NormalRecord{Stream: f.g.Origin, Sequence: seq, Operation: f.g.Operation, Creator: creator, Payload: payload}
}

func (f *lifetimeFixture) report(old, successor Launch, attempt UUID, through uint64, last *NormalRef, fragments []NormalRef) LifetimeReport {
	return LifetimeReport{Authority: f.authority, Old: old, Successor: successor, Attempt: attempt, VerifiedThrough: through, Last: last, Fragments: sortedRefs(fragments), Choices: []NormalRef{}, Results: []NormalRef{}, Exclusion: sha256.Sum256([]byte("exclusion"))}
}

func (f *lifetimeFixture) seal(old, successor Launch, attempt UUID, state uint8, grants, unresolved, reports []NormalRef) LifetimeSeal {
	return LifetimeSeal{Authority: f.authority, Old: old, Successor: successor, Attempt: attempt, State: state, IssuedThrough: 1, Grants: sortedRefs(grants), Unresolved: sortedRefs(unresolved), Retained: []NormalRef{}, Reports: sortedRefs(reports), Torn: []TornTail{}, Exclusion: sha256.Sum256([]byte("exclusion"))}
}

func (f *lifetimeFixture) recovery() NormalRecovery {
	nodes := make([]RecoveryNode, 0, len(f.nodes))
	for _, n := range f.nodes {
		nodes = append(nodes, n)
	}
	sort.Slice(nodes, func(i, j int) bool {
		x, _ := sortKey(nodes[i])
		y, _ := sortKey(nodes[j])
		return bytes.Compare(x, y) < 0
	})
	return NormalRecovery{Authority: f.g.Authority, IssuedThrough: 1, Graph: nodes}
}

func (f *lifetimeFixture) verify() error {
	return VerifyNormalGraphAuthorities(f.recovery(), f.frames, f.installed)
}

// workedExample builds steps 1-5 of the R17 re-seal example, compressed to
// S:1 fragment (launch0), S:2 R1, S:3 R2a, S:4 R2b and S:5 the DECLINE.
type workedExample struct {
	grant, fragment, r1, r2a, r2b NormalRef
	sigma1, sigma2a, sigma2b      NormalRef
	decline                       NormalRecord
}

func (f *lifetimeFixture) workedExample(t testing.TB) workedExample {
	t.Helper()
	var w workedExample
	g := f.g
	w.grant = f.add(t, normalRecord(g, false, 1, g))
	w.fragment = f.add(t, f.origin(1, f.launch0, OriginFragment{f.frames[w.grant]}))
	first, second := fixtureUUID(0xe1), fixtureUUID(0xe2)
	w.r1 = f.add(t, f.origin(2, f.launch1, f.report(f.launch0, f.launch1, first, 1, &w.fragment, []NormalRef{w.fragment})))
	w.sigma1 = f.add(t, normalRecord(g, false, 2, f.seal(f.launch0, f.launch1, first, 2, []NormalRef{w.grant}, []NormalRef{w.grant}, []NormalRef{w.r1})))
	w.r2a = f.add(t, f.origin(3, f.launch2, f.report(f.launch1, f.launch2, second, 2, &w.r1, nil)))
	w.r2b = f.add(t, f.origin(4, f.launch2, f.report(f.launch0, f.launch2, second, 3, &w.r2a, []NormalRef{w.fragment})))
	w.sigma2a = f.add(t, normalRecord(g, false, 3, f.seal(f.launch1, f.launch2, second, 1, nil, nil, []NormalRef{w.r2a})))
	w.sigma2b = f.add(t, normalRecord(g, false, 4, f.seal(f.launch0, f.launch2, second, 2, []NormalRef{w.grant}, []NormalRef{w.grant}, []NormalRef{w.r2b})))
	w.decline = f.origin(5, f.launch2, OriginChoice{Grant: w.grant, Slot: g.Slot, Choice: 2, Fragment: []NormalRef{w.fragment}})
	return w
}

func TestLifetimeRoundTripIsMinorOne(t *testing.T) {
	f := newLifetimeFixture(t)
	w := f.workedExample(t)
	for _, ref := range []NormalRef{w.r2b, w.sigma2b} {
		b := f.frames[ref]
		if !bytes.Equal(b[:8], []byte("HFSNREC\x00")) || binary.BigEndian.Uint16(b[8:]) != 3 || binary.BigEndian.Uint16(b[10:]) != 1 || binary.BigEndian.Uint16(b[12:]) != ref.Kind {
			t.Fatalf("kind %d: want HFSNREC 3.1 envelope, got %x", ref.Kind, b[:16])
		}
		back, err := DecodeNormal(b)
		if err != nil {
			t.Fatal(err)
		}
		again, err := EncodeNormal(back)
		if err != nil || !bytes.Equal(again, b) {
			t.Fatalf("kind %d noncanonical roundtrip: %v", ref.Kind, err)
		}
		// A 3.0 envelope cannot carry a 3.1 kind: a 3.0-only reader rejects it.
		_, err = DecodeNormal(withMinor(b, 0))
		requireError(t, err, Unsupported)
		_, err = DecodeNormal(withMinor(b, 2))
		requireError(t, err, Unsupported)
		if _, err := DecodeControl(b); err == nil {
			t.Fatal("control reader accepted a lifetime record")
		}
	}
	if NormalLifetimeReportKind != 14 || NormalLifetimeSealKind != 15 {
		t.Fatal("provisional R17 kind numbers changed")
	}
	// 3.0 kinds keep minor 0; a minor-1 envelope around them is not canonical.
	open := golden(t, "normal3_open")
	if binary.BigEndian.Uint16(open[10:]) != 0 {
		t.Fatal("3.0 golden minor changed")
	}
	_, err := DecodeNormal(withMinor(open, 1))
	requireError(t, err, Unsupported)
	ctl, err := EncodeControl(NormalControl{newControlFixture(t).oa, Cancel{Operation: f.g.Operation}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = DecodeControl(withMinor(ctl, 1))
	requireError(t, err, Unsupported)
}

// withMinor returns a copy of an envelope with another minor version and a
// recomputed CRC, so only the version rule can reject it.
func withMinor(b []byte, minor uint16) []byte {
	c := bytes.Clone(b)
	binary.BigEndian.PutUint16(c[10:], minor)
	fixCRC(c)
	return c
}

// lifetimeLiteral hand-assembles the report vector field by field, without the
// reflective wire encoder, so the golden is independent of the codec.
func lifetimeLiteral() []byte {
	u := func(b byte) []byte { return bytes.Repeat([]byte{b}, 16) }
	h := func(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }
	u64 := func(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }
	stream := bytes.Join([][]byte{u(1), u(2), u(3), u(4), u64(7), u(5), u(6)}, nil)
	old, successor := append(u(5), u(8)...), append(u(5), u(9)...)
	ref := func(seq uint64, kind uint16, sum byte) []byte {
		return bytes.Join([][]byte{stream, u64(seq), old, binary.BigEndian.AppendUint16(nil, kind), h(sum)}, nil)
	}
	count := func(n uint32) []byte { return binary.BigEndian.AppendUint32(nil, n) }
	body := bytes.Join([][]byte{
		stream, u64(4), u(7), successor, make([]byte, 12), // creator header
		h(0xa1), old, successor, u(10), u64(3), // Authority, Old, Successor, Attempt, VerifiedThrough
		{1}, ref(3, NormalChoiceKind, 0xf3), // Last
		{1}, stream, u64(4), u64(100), h(0xf4), // Torn
		count(1), ref(2, NormalFragmentKind, 0xf2), // Fragments
		count(1), ref(3, NormalChoiceKind, 0xf3), // Choices
		count(0), // Results
		h(0xe0),  // Exclusion
	}, nil)
	b := []byte("HFSNREC\x00\x00\x03\x00\x01\x00\x0e\x00\x00")
	b = binary.BigEndian.AppendUint32(b, uint32(28+len(body)))
	b = binary.BigEndian.AppendUint32(b, uint32(len(body)))
	b = append(b, body...)
	fixed := append(b, 0, 0, 0, 0)
	fixCRC(fixed)
	return fixed
}

func TestLifetimeIndependentLiteralReport(t *testing.T) {
	b := golden(t, "normal3_lifetime_report")
	sum := sha256.Sum256(b)
	if len(b) != 1052 || hex.EncodeToString(sum[:]) != lifetimeReportSHA256 {
		t.Fatalf("lifetime literal changed: %d %x", len(b), sum)
	}
	if !bytes.Equal(b, lifetimeLiteral()) {
		t.Fatal("literal file differs from the hand-assembled fields")
	}
	s := OriginStream{fixtureUUID(1), fixtureUUID(2), fixtureUUID(3), fixtureUUID(4), 7, fixtureUUID(5), fixtureUUID(6)}
	old, successor := Launch{fixtureUUID(5), fixtureUUID(8)}, Launch{fixtureUUID(5), fixtureUUID(9)}
	var authority, exclusion, choiceSum, fragmentSum, tornSum Hash
	for i := range authority {
		authority[i], exclusion[i], choiceSum[i], fragmentSum[i], tornSum[i] = 0xa1, 0xe0, 0xf3, 0xf2, 0xf4
	}
	choice := NormalRef{s, 3, old, NormalChoiceKind, choiceSum}
	report := LifetimeReport{Authority: authority, Old: old, Successor: successor, Attempt: fixtureUUID(10), VerifiedThrough: 3, Last: &choice, Torn: &TornTail{s, 4, 100, tornSum}, Fragments: []NormalRef{{s, 2, old, NormalFragmentKind, fragmentSum}}, Choices: []NormalRef{choice}, Results: []NormalRef{}, Exclusion: exclusion}
	got, err := EncodeNormal(NormalRecord{Stream: s, Sequence: 4, Operation: fixtureUUID(7), Creator: successor, Payload: report})
	if err != nil || !bytes.Equal(b, got) {
		t.Fatalf("independent lifetime literal disagrees: %v\n%x", err, got)
	}
	back, err := DecodeNormal(b)
	if err != nil {
		t.Fatal(err)
	}
	if got, err = EncodeNormal(back); err != nil || !bytes.Equal(b, got) {
		t.Fatalf("literal roundtrip changed: %v", err)
	}
}

const lifetimeReportSHA256 = "5a23c5b5e6d82580f03269a59e5d5c71fb11c9c8ecd807888162931274d94bd2"

func TestLifetimeReportValidation(t *testing.T) {
	f := newLifetimeFixture(t)
	w := f.workedExample(t)
	base := func() NormalRecord {
		return f.origin(4, f.launch2, f.report(f.launch0, f.launch2, fixtureUUID(0xe2), 3, &w.r2a, []NormalRef{w.fragment}))
	}
	if _, err := EncodeNormal(base()); err != nil {
		t.Fatal(err)
	}
	torn := TornTail{f.g.Origin, 4, 10, sha256.Sum256([]byte("torn"))}
	for _, test := range lifetimeReportCases(f, w, torn) {
		t.Run(test.name, func(t *testing.T) {
			r := base()
			p := r.Payload.(LifetimeReport)
			test.edit(&r, &p)
			r.Payload = p
			_, err := EncodeNormal(r)
			requireMessage(t, err, test.want)
		})
	}
	// The boundary that VerifiedThrough+1 must not wrap.
	r := base()
	p := r.Payload.(LifetimeReport)
	p.VerifiedThrough, p.Fragments = ^uint64(0), []NormalRef{}
	last := w.r2a
	last.Sequence = ^uint64(0)
	p.Last, r.Payload, r.Sequence = &last, p, 1
	if _, err := EncodeNormal(r); err == nil {
		t.Fatal("wrapped VerifiedThrough accepted")
	}
	// A torn report is valid in the worked-example position.
	r = base()
	p = r.Payload.(LifetimeReport)
	p.Torn, r.Payload = &torn, p
	if _, err := EncodeNormal(r); err != nil {
		t.Fatal(err)
	}
}

type reportCase struct {
	name, want string
	edit       func(*NormalRecord, *LifetimeReport)
}

const (
	errContext = "normal lifetime record creator/stream binding"
	errReport  = "normal lifetime report launch/prefix/ref invariant"
	errSeal    = "normal lifetime seal launch/state/ref invariant"
	errSorted  = "duplicate or unsorted set key"
)

func lifetimeReportCases(f *lifetimeFixture, w workedExample, torn TornTail) []reportCase {
	foreign := w.fragment
	foreign.Stream.Journal = fixtureUUID(0xee)
	future := w.fragment
	future.Sequence = 4
	return []reportCase{
		{"creator not successor", errContext, func(r *NormalRecord, p *LifetimeReport) { r.Creator = f.launch1 }},
		{"successor equals old", errReport, func(r *NormalRecord, p *LifetimeReport) { p.Old = f.launch2 }},
		{"successor other node", errReport, func(r *NormalRecord, p *LifetimeReport) { p.Old.Node = fixtureUUID(0x88) }},
		{"sequence not through+1", errContext, func(r *NormalRecord, p *LifetimeReport) { r.Sequence = 5 }},
		{"last absent", errReport, func(r *NormalRecord, p *LifetimeReport) { p.Last = nil }},
		{"last without frames", errReport, func(r *NormalRecord, p *LifetimeReport) {
			r.Sequence, p.VerifiedThrough, p.Fragments = 1, 0, []NormalRef{}
		}},
		{"last wrong sequence", errReport, func(r *NormalRecord, p *LifetimeReport) { p.Last = &w.r1 }},
		{"last other stream", errContext, func(r *NormalRecord, p *LifetimeReport) {
			l := *p.Last
			l.Stream.Journal = fixtureUUID(0xee)
			p.Last = &l
		}},
		{"torn wrong sequence", errReport, func(r *NormalRecord, p *LifetimeReport) { tt := torn; tt.Sequence = 5; p.Torn = &tt }},
		{"torn other stream", errContext, func(r *NormalRecord, p *LifetimeReport) {
			tt := torn
			tt.Stream.Journal = fixtureUUID(0xee)
			p.Torn = &tt
		}},
		{"torn zero sequence", "numeric bound", func(r *NormalRecord, p *LifetimeReport) { tt := torn; tt.Sequence = 0; p.Torn = &tt }},
		{"fragment kind", errReport, func(r *NormalRecord, p *LifetimeReport) { p.Fragments = []NormalRef{w.r1} }},
		{"choice kind", errReport, func(r *NormalRecord, p *LifetimeReport) { p.Choices = []NormalRef{w.fragment} }},
		{"result kind", errReport, func(r *NormalRecord, p *LifetimeReport) { p.Results = []NormalRef{w.fragment} }},
		{"fragment by successor", errReport, func(r *NormalRecord, p *LifetimeReport) { p.Old = f.launch1 }},
		{"fragment other stream", errContext, func(r *NormalRecord, p *LifetimeReport) { p.Fragments = []NormalRef{foreign} }},
		{"fragment past verified", errReport, func(r *NormalRecord, p *LifetimeReport) { p.Fragments = []NormalRef{future} }},
		{"duplicate fragments", errSorted, func(r *NormalRecord, p *LifetimeReport) { p.Fragments = []NormalRef{w.fragment, w.fragment} }},
	}
}

func TestLifetimeSealValidation(t *testing.T) {
	f := newLifetimeFixture(t)
	w := f.workedExample(t)
	base := func() NormalRecord {
		return normalRecord(f.g, false, 4, f.seal(f.launch0, f.launch2, fixtureUUID(0xe2), 2, []NormalRef{w.grant}, []NormalRef{w.grant}, []NormalRef{w.r2b}))
	}
	if _, err := EncodeNormal(base()); err != nil {
		t.Fatal(err)
	}
	torn := TornTail{f.g.Origin, w.r2b.Sequence, 10, sha256.Sum256([]byte("torn"))}
	for _, test := range lifetimeSealCases(f, w, torn) {
		t.Run(test.name, func(t *testing.T) {
			r := base()
			p := r.Payload.(LifetimeSeal)
			test.edit(&r, &p)
			r.Payload = p
			_, err := EncodeNormal(r)
			requireMessage(t, err, test.want)
		})
	}
	r := base()
	p := r.Payload.(LifetimeSeal)
	p.Torn, r.Payload = []TornTail{torn}, p
	if _, err := EncodeNormal(r); err != nil {
		t.Fatalf("torn seal: %v", err)
	}
	// EMPTY may still list reports and torn evidence.
	p.State, p.Grants, p.Unresolved = 1, []NormalRef{}, []NormalRef{}
	r.Payload = p
	if _, err := EncodeNormal(r); err != nil {
		t.Fatalf("empty seal: %v", err)
	}
}

type sealCase struct {
	name, want string
	edit       func(*NormalRecord, *LifetimeSeal)
}

func lifetimeSealCases(f *lifetimeFixture, w workedExample, torn TornTail) []sealCase {
	otherGrant := w.grant
	otherGrant.Sequence = 9
	return []sealCase{
		{"successor equals old", errSeal, func(r *NormalRecord, p *LifetimeSeal) { p.Old = f.launch2 }},
		{"successor other node", errSeal, func(r *NormalRecord, p *LifetimeSeal) { p.Old.Node = fixtureUUID(0x88) }},
		// Only the creator node changes: O itself writes the seal of its own
		// old launch. Old, Successor and the report stay valid.
		{"self seal", errContext, func(r *NormalRecord, p *LifetimeSeal) {
			r.Stream, r.Creator = f.g.Origin, Launch{f.launch0.Node, fixtureUUID(0xc9)}
		}},
		{"unknown state", "unknown enum", func(r *NormalRecord, p *LifetimeSeal) { p.State = 3 }},
		{"zero state", "unknown enum", func(r *NormalRecord, p *LifetimeSeal) { p.State = 0 }},
		{"unresolved not granted", errSeal, func(r *NormalRecord, p *LifetimeSeal) { p.Unresolved = []NormalRef{otherGrant} }},
		{"empty with grants", errSeal, func(r *NormalRecord, p *LifetimeSeal) { p.State = 1 }},
		{"empty with retained", errSeal, func(r *NormalRecord, p *LifetimeSeal) {
			accepted := w.grant
			accepted.Kind = NormalAcceptanceKind
			p.State, p.Grants, p.Unresolved, p.Retained = 1, []NormalRef{}, []NormalRef{}, []NormalRef{accepted}
		}},
		{"grant kind", errSeal, func(r *NormalRecord, p *LifetimeSeal) {
			p.Grants, p.Unresolved = []NormalRef{w.fragment}, []NormalRef{}
		}},
		{"retained kind", errSeal, func(r *NormalRecord, p *LifetimeSeal) { p.Retained = []NormalRef{w.grant} }},
		{"report kind", errSeal, func(r *NormalRecord, p *LifetimeSeal) { p.Reports = []NormalRef{w.fragment} }},
		{"report by other launch", errSeal, func(r *NormalRecord, p *LifetimeSeal) { p.Reports = []NormalRef{w.r1} }},
		{"two reports one stream", errSeal, func(r *NormalRecord, p *LifetimeSeal) { p.Reports = []NormalRef{w.r2a, w.r2b} }},
		{"torn without report", errSeal, func(r *NormalRecord, p *LifetimeSeal) {
			tt := torn
			tt.Stream.Journal = fixtureUUID(0xee)
			p.Torn = []TornTail{tt}
		}},
		{"torn other sequence", errSeal, func(r *NormalRecord, p *LifetimeSeal) { tt := torn; tt.Sequence = 3; p.Torn = []TornTail{tt} }},
		{"duplicate grants", errSorted, func(r *NormalRecord, p *LifetimeSeal) { p.Grants = []NormalRef{w.grant, w.grant} }},
	}
}

func TestLifetimeWorkedExampleGraph(t *testing.T) {
	f := newLifetimeFixture(t)
	w := f.workedExample(t)
	if err := f.verify(); err != nil {
		t.Fatalf("seals and reports: %v", err)
	}
	f.add(t, w.decline)
	if err := f.verify(); err != nil {
		t.Fatalf("successor DECLINE through sigma2b: %v", err)
	}
	const missing = "normal lifetime seal missing installed authority evidence"
	if err := VerifyNormalGraph(f.recovery(), f.frames); err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("seal without the installed authority input: %v", err)
	}
	other := f.g.Authority
	other.ManifestVersion++
	otherBytes, err := EncodeNormalAuthority(other)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyNormalGraphAuthorities(f.recovery(), f.frames, [][]byte{otherBytes}); err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("seal against a different authority: %v", err)
	}
	if err := VerifyNormalGraphAuthorities(f.recovery(), f.frames, [][]byte{f.frames[w.grant]}); err == nil || !strings.Contains(err.Error(), "normal magic") {
		t.Fatalf("non-object bytes as authority input: %v", err)
	}
	// Void seal: R2b never written, so the DECLINE has no present report.
	delete(f.frames, w.r2b)
	if err := f.verify(); err == nil {
		t.Fatal("seal with a missing report accepted")
	}
}

func TestLifetimeGraphRejectsMismatchedEvidence(t *testing.T) {
	for _, test := range append(lifetimeGraphCases(), lifetimeDeclineCases()...) {
		t.Run(test.name, func(t *testing.T) {
			f := newLifetimeFixture(t)
			w := f.workedExample(t)
			test.build(t, f, w)
			requireMessage(t, f.verify(), test.want)
		})
	}
}

type graphCase struct {
	name, want string
	build      func(*testing.T, *lifetimeFixture, workedExample)
}

const (
	errSealReport = "normal lifetime seal report differs from seal"
	errChoice     = "normal choice origin/slot binding"
)

func lifetimeGraphCases() []graphCase {
	return []graphCase{
		{"report exclusion differs", errSealReport, func(t *testing.T, f *lifetimeFixture, w workedExample) {
			s := f.seal(f.launch0, f.launch2, fixtureUUID(0xe2), 2, []NormalRef{w.grant}, []NormalRef{w.grant}, []NormalRef{w.r2b})
			s.Exclusion = sha256.Sum256([]byte("other exclusion"))
			f.add(t, normalRecord(f.g, false, 5, s))
		}},
		{"report authority differs", errSealReport, func(t *testing.T, f *lifetimeFixture, w workedExample) {
			s := f.seal(f.launch0, f.launch2, fixtureUUID(0xe2), 2, []NormalRef{w.grant}, []NormalRef{w.grant}, []NormalRef{w.r2b})
			s.Authority = f.other
			f.add(t, normalRecord(f.g, false, 5, s))
		}},
		{"report attempt differs", errSealReport, func(t *testing.T, f *lifetimeFixture, w workedExample) {
			f.add(t, normalRecord(f.g, false, 5, f.seal(f.launch0, f.launch2, fixtureUUID(0xe9), 2, []NormalRef{w.grant}, []NormalRef{w.grant}, []NormalRef{w.r2b})))
		}},
		{"report old differs", errSealReport, func(t *testing.T, f *lifetimeFixture, w workedExample) {
			f.add(t, normalRecord(f.g, false, 5, f.seal(f.launch0, f.launch2, fixtureUUID(0xe2), 2, []NormalRef{w.grant}, []NormalRef{w.grant}, []NormalRef{w.r2a})))
		}},
		{"torn differs from report", "normal lifetime seal torn evidence differs from report", func(t *testing.T, f *lifetimeFixture, w workedExample) {
			s := f.seal(f.launch0, f.launch2, fixtureUUID(0xe2), 2, []NormalRef{w.grant}, []NormalRef{w.grant}, []NormalRef{w.r2b})
			s.Torn = []TornTail{{f.g.Origin, w.r2b.Sequence, 10, sha256.Sum256([]byte("torn"))}}
			f.add(t, normalRecord(f.g, false, 5, s))
		}},
		{"grant for another launch", "normal lifetime seal grant is not the old launch's", func(t *testing.T, f *lifetimeFixture, w workedExample) {
			f.add(t, normalRecord(f.g, false, 5, f.seal(f.launch1, f.launch2, fixtureUUID(0xe2), 2, []NormalRef{w.grant}, []NormalRef{}, []NormalRef{w.r2a})))
		}},
		{"seal not by sequencer", "normal lifetime seal creator is not the sequencer", func(t *testing.T, f *lifetimeFixture, w workedExample) {
			r := normalRecord(f.g, false, 1, f.seal(f.launch1, f.launch2, fixtureUUID(0xe2), 1, nil, nil, []NormalRef{w.r2a}))
			r.Stream.Origin, r.Stream.Journal, r.Creator = f.g.Authority.OwnerPartner.Node, fixtureUUID(0xb1), f.g.Authority.OwnerPartner
			f.add(t, r)
		}},
	}
}

// lifetimeDeclineCases break the narrow successor-DECLINE exception.
func lifetimeDeclineCases() []graphCase {
	return []graphCase{
		{"decline not unresolved", errChoice, func(t *testing.T, f *lifetimeFixture, w workedExample) {
			delete(f.nodes, w.sigma2b)
			delete(f.frames, w.sigma2b)
			f.add(t, normalRecord(f.g, false, 4, f.seal(f.launch0, f.launch2, fixtureUUID(0xe2), 2, []NormalRef{w.grant}, []NormalRef{}, []NormalRef{w.r2b})))
			f.add(t, w.decline)
		}},
		{"decline by other successor", errChoice, func(t *testing.T, f *lifetimeFixture, w workedExample) {
			d := w.decline
			d.Creator = Launch{f.launch0.Node, fixtureUUID(0xc7)}
			f.add(t, d)
		}},
		{"successor commit", errChoice, func(t *testing.T, f *lifetimeFixture, w workedExample) {
			prepared := f.add(t, normalRecord(f.g, false, 5, MemoryAcceptance{Grant: w.grant, Slot: f.g.Slot, Origin: f.g.Origin, Recipient: f.g.Recipient, Phase: 1, Target: w.grant, Dependencies: []NormalRef{w.grant}}))
			d := w.decline
			p := d.Payload.(OriginChoice)
			p.Choice, p.Prepared = 1, &prepared
			d.Payload = p
			f.add(t, d)
		}},
	}
}

// declineGraph builds a successor (launch1) DECLINE of g1 at S:3 after a seal
// under sealAuthority and its report. The report is at S:2, or, when
// otherStream is set, at sequence 1 of another continued stream of node O.
func declineGraph(t *testing.T, sealAuthority Hash, otherStream bool) error {
	f := newLifetimeFixture(t)
	g := f.g
	grant := f.add(t, normalRecord(g, false, 1, g))
	fragment := f.add(t, f.origin(1, f.launch0, OriginFragment{f.frames[grant]}))
	report := f.report(f.launch0, f.launch1, fixtureUUID(0xe1), 1, &fragment, []NormalRef{fragment})
	r := f.origin(2, f.launch1, report)
	if otherStream {
		report.VerifiedThrough, report.Last, report.Fragments = 0, nil, []NormalRef{}
		r = f.origin(1, f.launch1, report)
		r.Stream.Journal = fixtureUUID(0xee)
	}
	report.Authority = sealAuthority
	r.Payload = report
	reportRef := f.add(t, r)
	seal := f.seal(f.launch0, f.launch1, fixtureUUID(0xe1), 2, []NormalRef{grant}, []NormalRef{grant}, []NormalRef{reportRef})
	seal.Authority = sealAuthority
	f.add(t, normalRecord(g, false, 2, seal))
	f.add(t, f.origin(3, f.launch1, OriginChoice{Grant: grant, Slot: g.Slot, Choice: 2, Fragment: []NormalRef{fragment}}))
	return f.verify()
}

// stageGraph is a graph in which launch0 never had the grant: launch1 writes its report,
// then the fragment by stager and its DECLINE. sealed false leaves the grant resolved.
func stageGraph(t *testing.T, stager func(f *lifetimeFixture) Launch, sealed bool) error {
	f := newLifetimeFixture(t)
	g := f.g
	grant := f.add(t, normalRecord(g, false, 1, g))
	reportRef := f.add(t, f.origin(1, f.launch1, f.report(f.launch0, f.launch1, fixtureUUID(0xe1), 0, nil, nil)))
	unresolved := []NormalRef{}
	if sealed {
		unresolved = append(unresolved, grant)
	}
	f.add(t, normalRecord(g, false, 2, f.seal(f.launch0, f.launch1, fixtureUUID(0xe1), 2, []NormalRef{grant}, unresolved, []NormalRef{reportRef})))
	fragment := f.add(t, f.origin(2, stager(f), OriginFragment{f.frames[grant]}))
	if sealed {
		f.add(t, f.origin(3, f.launch1, OriginChoice{Grant: grant, Slot: g.Slot, Choice: 2, Fragment: []NormalRef{fragment}}))
	}
	return f.verify()
}

// A successor stages a grant of the earlier launch only under the seal that has it as
// unresolved, and no launch of another node ever does.
func TestLifetimeStageNeedsTheSeal(t *testing.T) {
	const errStage = "normal fragment origin binding"
	launch1 := func(f *lifetimeFixture) Launch { return f.launch1 }
	if err := stageGraph(t, launch1, true); err != nil {
		t.Fatalf("control: %v", err)
	}
	requireMessage(t, stageGraph(t, launch1, false), errStage)
	requireMessage(t, stageGraph(t, func(f *lifetimeFixture) Launch { return f.launch2 }, true), errStage)
	f := newLifetimeFixture(t)
	grant := f.add(t, normalRecord(f.g, false, 1, f.g))
	r := f.origin(1, Launch{fixtureUUID(0x99), f.launch1.Incarnation}, OriginFragment{f.frames[grant]})
	if _, err := EncodeNormal(r); err == nil {
		t.Fatal("a fragment of another node encodes")
	}
}

// TestLifetimeDeclineBindsSealAuthorityAndStream: the DECLINE exception needs
// a seal under the grant's own authority and a report in the choice's stream,
// even when another installed authority has the same Sequencer.
func TestLifetimeDeclineBindsSealAuthorityAndStream(t *testing.T) {
	f := newLifetimeFixture(t)
	if err := declineGraph(t, f.authority, false); err != nil {
		t.Fatalf("control: %v", err)
	}
	requireMessage(t, declineGraph(t, f.other, false), errChoice)
	requireMessage(t, declineGraph(t, f.authority, true), errChoice)
}

// retainedGraph lists one acceptance in a COMPLETE seal of old. The grant and
// its acceptance come from A launch 0x44/0x5f under authority a3. The seal is
// created by a3's Sequencer when sealUnderA3, else by the fixture Sequencer
// (0x44/0x55), which then differs from the acceptance's creator.
func retainedGraph(t *testing.T, sealUnderA3 bool, old Launch) error {
	f := newLifetimeFixture(t)
	g := normalFixture(t)
	g.Authority.Sequencer.Incarnation = fixtureUUID(0x5f)
	h3, err := NormalAuthorityHash(g.Authority)
	if err != nil {
		t.Fatal(err)
	}
	b3, err := EncodeNormalAuthority(g.Authority)
	if err != nil {
		t.Fatal(err)
	}
	f.installed = append(f.installed, b3)
	g.Slot, g.Recipient = OrderedSlot{h3, g.Authority.Sequencer, 1}, g.Authority.Sequencer
	grant := f.add(t, normalRecord(g, false, 1, g))
	accepted := f.add(t, normalRecord(g, false, 2, MemoryAcceptance{Grant: grant, Slot: g.Slot, Origin: g.Origin, Recipient: g.Recipient, Phase: 1, Target: grant, Dependencies: []NormalRef{grant}}))
	sealer, authority := f.g, f.authority
	if sealUnderA3 {
		sealer, authority = g, h3
	}
	report := f.report(old, f.launch2, fixtureUUID(0xe1), 0, nil, nil)
	report.Authority = authority
	reportRef := f.add(t, f.origin(1, f.launch2, report))
	seal := f.seal(old, f.launch2, fixtureUUID(0xe1), 2, nil, nil, []NormalRef{reportRef})
	seal.Authority, seal.Retained = authority, []NormalRef{accepted}
	f.add(t, normalRecord(sealer, false, 3, seal))
	return f.verify()
}

// TestLifetimeSealRetainedAcceptances: a retained acceptance is the seal
// creator's own, for a grant of the Old launch.
func TestLifetimeSealRetainedAcceptances(t *testing.T) {
	f := newLifetimeFixture(t)
	if err := retainedGraph(t, true, f.launch0); err != nil {
		t.Fatalf("control: %v", err)
	}
	requireMessage(t, retainedGraph(t, false, f.launch0), "normal lifetime seal acceptance is not the seal creator's")
	requireMessage(t, retainedGraph(t, true, f.launch1), "normal lifetime seal acceptance is not for the old launch")
}

// TestLifetimeDeclineNeedsEarlierReport: the seal's report must precede the
// successor's DECLINE in the continued stream.
func TestLifetimeDeclineNeedsEarlierReport(t *testing.T) {
	f := newLifetimeFixture(t)
	g := f.g
	grant := f.add(t, normalRecord(g, false, 1, g))
	fragment := f.add(t, f.origin(1, f.launch0, OriginFragment{f.frames[grant]}))
	decline := f.add(t, f.origin(2, f.launch1, OriginChoice{Grant: grant, Slot: g.Slot, Choice: 2, Fragment: []NormalRef{fragment}}))
	report := f.add(t, f.origin(3, f.launch1, f.report(f.launch0, f.launch1, fixtureUUID(0xe1), 2, &decline, []NormalRef{fragment})))
	f.add(t, normalRecord(g, false, 2, f.seal(f.launch0, f.launch1, fixtureUUID(0xe1), 2, []NormalRef{grant}, []NormalRef{grant}, []NormalRef{report})))
	requireMessage(t, f.verify(), errChoice)
}

func FuzzDecodeNormalLifetime(f *testing.F) {
	fixture := newLifetimeFixture(f)
	fixture.workedExample(f)
	for _, b := range fixture.frames {
		f.Add(b)
	}
	f.Add(lifetimeLiteral())
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, candidate := range [][]byte{data, fixedCRC(data)} {
			r, err := DecodeNormal(candidate)
			if err != nil {
				continue
			}
			again, err := EncodeNormal(r)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(again, candidate) {
				t.Fatal("noncanonical normal roundtrip")
			}
			if _, err := DecodeControl(candidate); err == nil {
				t.Fatal("bytes valid in both namespaces")
			}
		}
	})
}

func fixedCRC(data []byte) []byte {
	if len(data) < 28 || len(data) > MaxFrame {
		return data
	}
	b := bytes.Clone(data)
	fixCRC(b)
	return b
}
