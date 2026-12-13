package normalpublic

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// txnProofs adds fixture-only transaction assertions. Like testProofs it is
// interface wiring only, not a VerifyTxnGraph or protection implementation.
type txnProofs struct {
	*testProofs
	scopes   []Scope
	bound    Binding
	refs     []record.NormalRef
	frames   [][]byte
	outcome  []byte
	denyBind bool
	denyTxn  bool
	calls    int
}

var _ Transactions = (*txnProofs)(nil)

func (p *txnProofs) Lookup(_ context.Context, s Scope, a Anchor) error {
	for _, allowed := range p.scopes {
		if equal(s, allowed) && equal(a, p.binding.Claim.Anchor) {
			return nil
		}
	}
	return ErrBlocked
}

func (p *txnProofs) VerifyProtection(_ context.Context, b Binding, proof Protection) error {
	if p.denyProtection || !equal(b, p.bound) || !hmac.Equal(proof.Evidence, sign(proof.Graph)) {
		return ErrBlocked
	}
	return nil
}

func (p *txnProofs) VerifyBind(_ context.Context, b Binding) error {
	if p.denyBind || !equal(b, p.bound) {
		return ErrBlocked
	}
	return nil
}

func (p *txnProofs) VerifyTxnSources(_ context.Context, root Binding, result []byte, refs []record.NormalRef, frames [][]byte) error {
	p.calls++
	if p.denyTxn || !equal(root, p.bound) || !bytes.Equal(result, p.outcome) || !equal(refs, p.refs) || !equal(frames, p.frames) {
		return ErrBlocked
	}
	return nil
}

var crossVolumes = []record.UUID{id(0x11), id(0x12), id(0x13)}

func txnRef(volume record.UUID, sequence uint64, kind uint16, label string) record.NormalRef {
	return record.NormalRef{
		Stream:   record.OriginStream{Cluster: id(1), Volume: volume, Generation: id(0x22), Configuration: id(0x33), Epoch: 7, Origin: id(0x44), Journal: id(0xb1)},
		Sequence: sequence, Creator: record.Launch{Node: id(0x44), Incarnation: id(0x55)}, Kind: kind, SHA256: sha256.Sum256([]byte(label)),
	}
}

func sortSources(refs []record.NormalRef) {
	sort.Slice(refs, func(i, j int) bool { return bytes.Compare(refs[i].SHA256[:], refs[j].SHA256[:]) < 0 })
}

// crossFixture returns the reserved unbound binding, its bound 1.1 form and a
// 1.1 ledger configuration whose closure authority covers three volumes.
func crossFixture(t testing.TB) (Binding, Binding, *txnProofs, Config) {
	t.Helper()
	b, base, c := fixture(t)
	b.Authority.Volumes = nil
	for _, v := range crossVolumes {
		b.Authority.Volumes = append(b.Authority.Volumes, record.NormalVolume{Volume: v, Generation: id(0x22), Configuration: id(0x33), Epoch: 7, Replicas: []record.UUID{id(0x44), id(0x66), id(0x88)}})
	}
	hash, err := record.NormalAuthorityHash(b.Authority)
	if err != nil {
		t.Fatal(err)
	}
	b.Scope.Authority = hash
	base.binding = b
	bound := clone(b)
	claim := txnRef(id(0x11), 1, TxnClaimKind, "claim")
	bind := txnRef(id(0x11), 2, TxnBindKind, "bind")
	encoded, err := EncodeBindRef(bind)
	if err != nil {
		t.Fatal(err)
	}
	bound.Sources = []record.NormalRef{claim, bind}
	sortSources(bound.Sources)
	bound.Cross = &CrossVolume{Participants: []record.UUID{id(0x11), id(0x12)}, Coordinator: id(0x12), Closure: b.Authority.Closure, ManifestVersion: 1, Manifest: sha256.Sum256([]byte("affinity body")), Bind: encoded}
	other := b.Scope
	other.Export, other.ExporterIncarnation = id(0x21), id(0x23)
	p := &txnProofs{testProofs: base, scopes: []Scope{b.Scope, other}, bound: bound, outcome: []byte(`{"outcome":"COMMITTED"}`)}
	p.refs = []record.NormalRef{claim, bind, txnRef(id(0x11), 3, TxnResultKind, "result"), txnRef(id(0x12), 9, TxnCompleteKind, "complete")}
	sort.Slice(p.refs, func(i, j int) bool {
		return bytes.Compare(encodeRef(p.refs[i]), encodeRef(p.refs[j])) < 0
	})
	p.frames = [][]byte{[]byte("txn claim frame"), []byte("txn bind frame"), []byte("txn result frame"), []byte("txn complete frame")}
	c.Authentication, c.Admission, c.Retention, c.Transactions, c.Minor = p, p, p, p, MinorCross
	return b, bound, p, c
}

// chain builds the O binding, O choice, A selection and O result frames of one
// claim at the given minor, returning the frames and the selection and result refs.
func chain(t testing.TB, b Binding, minor uint16, serial uint64, predecessor *Ref, result []byte) ([][]byte, Ref, Ref) {
	t.Helper()
	var frames [][]byte
	add := func(f Frame) Ref {
		data, err := EncodeMinor(f, minor)
		if err != nil {
			t.Fatal(err)
		}
		ref, err := ReferenceMinor(data, minor)
		if err != nil {
			t.Fatal(err)
		}
		frames = append(frames, data)
		return ref
	}
	f := Frame{Stream: b.Origin, Sequence: 1, Creator: b.OriginLaunch, Operation: b.Operation, Kind: BindingKind, Binding: &b}
	br := add(f)
	f = Frame{Stream: b.Origin, Sequence: 2, Creator: b.OriginLaunch, Operation: b.Operation, Kind: ChoiceKind, Choice: &Choice{Binding: br, Outcome: 1}}
	cr := add(f)
	selection := &Selection{Choice: cr, Slot: record.OrderedSlot{Authority: b.Scope.Authority, Sequencer: b.Authority.Sequencer, Serial: serial}, Predecessor: predecessor}
	if predecessor == nil {
		selection.Baseline = sha256.Sum256([]byte("verified baseline"))
	}
	stream := b.Origin
	stream.Origin, stream.Journal = b.Authority.Sequencer.Node, id(0xb0)
	sr := add(Frame{Stream: stream, Sequence: serial, Creator: b.Authority.Sequencer, Operation: b.Operation, Kind: SelectionKind, Selection: selection})
	rr := add(Frame{Stream: b.Origin, Sequence: 3, Creator: b.OriginLaunch, Operation: b.Operation, Kind: ResultKind, Result: &Result{Selection: sr, Bytes: result}})
	return frames, sr, rr
}

func crossProtection(t testing.TB, bound Binding, p *txnProofs) Protection {
	t.Helper()
	frames, _, root := chain(t, bound, MinorCross, 1, nil, p.outcome)
	var result, complete record.NormalRef
	for _, ref := range p.refs {
		switch ref.Kind {
		case TxnResultKind:
			result = ref
		case TxnCompleteKind:
			complete = ref
		}
	}
	g := Graph{Root: root, Frames: frames, Txn: &TxnSources{Result: &result, Complete: &complete, Frames: clone(p.frames)}}
	return Protection{Graph: g, Evidence: sign(g)}
}

func TestPublic10BytesUnchanged(t *testing.T) {
	b, _, _ := fixture(t)
	h := sha256.New()
	for _, data := range protection(t, b, 1).Graph.Frames {
		h.Write(data)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != "c129fdf2316d3609473592986858204df41b76162d505e14f8c906e761070fb3" {
		t.Fatalf("1.0 frame bytes changed: %s", got)
	}
}

func TestPublic10JournalBytesUnchanged(t *testing.T) {
	b, _, c := fixture(t)
	path := filepath.Join(runDir(t), "claims")
	l := openFixture(t, path, c)
	allocate(t, l, b, 1)
	reserve(t, l, b)
	if _, err := l.Protect(context.Background(), b.Scope, b.Claim, protection(t, b, 1)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := sha256.Sum256(data); hex.EncodeToString(got[:]) != "27ed1583dbd774fc799c2c38b9098861d5f1445307686f5ed5c3259e178b2b0b" {
		t.Fatalf("1.0 journal bytes changed: %x", got)
	}
}

func TestNegotiateMinors(t *testing.T) {
	if err := Negotiate(Major, MinorCross); err != nil {
		t.Fatal(err)
	}
	if err := Negotiate(Major, 2); err == nil {
		t.Fatal("unknown minor negotiated")
	}
}

func TestCrossCodecVersions(t *testing.T) {
	b, bound, _, _ := crossFixture(t)
	single := Frame{Stream: b.Origin, Sequence: 1, Creator: b.OriginLaunch, Operation: b.Operation, Kind: BindingKind, Binding: &b}
	cross := single
	cross.Binding = &bound
	if _, err := Encode(cross); err == nil {
		t.Fatal("1.0 encoder wrote a cross-volume binding")
	}
	data10, err := Encode(single)
	if err != nil {
		t.Fatal(err)
	}
	data11, err := EncodeMinor(single, MinorCross)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data11, []byte(`,"Cross":null}`)) || bytes.Contains(data10, []byte(`"Cross"`)) {
		t.Fatal("1.1 must spell a null Cross last; 1.0 must not mention it")
	}
	if _, err := Decode(data11); err == nil {
		t.Fatal("1.0 reader accepted a 1.1 frame")
	}
	if _, err := DecodeMinor(data10, MinorCross); err == nil {
		t.Fatal("1.1 reader accepted a 1.0 frame")
	}
	if got, err := DecodeMinor(data11, MinorCross); err != nil || !equal(got, single) {
		t.Fatal("1.1 single-volume round trip", err)
	}
	crossData, err := EncodeMinor(cross, MinorCross)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(crossData, []byte(`,"Cross":{"Participants":[`)) {
		t.Fatal("Cross is not the last binding field")
	}
	got, err := DecodeMinor(crossData, MinorCross)
	if err != nil || !equal(got, cross) || got.Binding.Cross == nil {
		t.Fatal("1.1 cross round trip", err)
	}
	ref, err := ReferenceMinor(crossData, MinorCross)
	if err != nil || ref.Hash != sha256.Sum256(crossData) {
		t.Fatal("1.1 reference", err)
	}
	checkWrongMinorShapes(t, data11, crossData)
}

// checkWrongMinorShapes rejects a 1.1 binding without Cross and a 1.0 one with it.
func checkWrongMinorShapes(t *testing.T, data11, crossData []byte) {
	t.Helper()
	body := crossData[16 : len(crossData)-32]
	for name, changed := range map[string][]byte{
		"1.1 without Cross":  rawEnvelopeMinor(bytes.Replace(data11[16:len(data11)-32], []byte(`,"Cross":null`), nil, 1), MinorCross),
		"1.0 carrying Cross": rawEnvelopeMinor(body, Minor),
	} {
		if _, err := DecodeMinor(changed, binary.BigEndian.Uint16(changed[10:])); err == nil {
			t.Fatal(name, "accepted")
		}
	}
}

func rawEnvelopeMinor(body []byte, minor uint16) []byte {
	data := rawEnvelope(body)
	binary.BigEndian.PutUint16(data[10:], minor)
	hash := sha256.Sum256(data[:len(data)-32])
	copy(data[len(data)-32:], hash[:])
	return data
}

func TestBindRefMatchesNormal3Encoding(t *testing.T) {
	ref := txnRef(id(0x11), 5, record.NormalGrantKind, "grant")
	want, err := record.EncodeNormalRef(ref)
	if err != nil {
		t.Fatal(err)
	}
	got := encodeRef(ref)
	if !bytes.Equal(got, want) || len(got) != record.NormalRefSize {
		t.Fatalf("local 178-byte ref layout differs from normal3:\n%x\n%x", got, want)
	}
	bind := txnRef(id(0x11), 2, TxnBindKind, "bind")
	data, err := EncodeBindRef(bind)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := DecodeBindRef(data); err != nil || back != bind {
		t.Fatal("bind ref round trip", err)
	}
	if _, err := EncodeBindRef(ref); err == nil {
		t.Fatal("bind ref accepted a kind other than 43")
	}
	if _, err := DecodeBindRef(data[:177]); err == nil {
		t.Fatal("short bind ref accepted")
	}
}

func TestCrossBindingRefusals(t *testing.T) {
	_, bound, _, _ := crossFixture(t)
	if err := validateBinding(bound, MinorCross); err != nil {
		t.Fatal(err)
	}
	if err := validateBinding(bound, Minor); err == nil {
		t.Fatal("1.0 accepted Cross")
	}
	for _, tc := range crossRefusalCases(bound) {
		t.Run(tc.name, func(t *testing.T) {
			b := clone(bound)
			tc.mutate(&b)
			if err := validateBinding(b, MinorCross); err == nil {
				t.Fatal("invalid cross binding accepted")
			}
		})
	}
	b := clone(bound)
	b.Dependencies = []Ref{depRef(bound, id(0x12))}
	if err := validateBinding(b, MinorCross); err != nil {
		t.Fatal("participant dependency refused", err)
	}
	single := clone(bound)
	single.Cross, single.Sources = nil, nil
	single.Dependencies = []Ref{depRef(bound, id(0x12))}
	if err := validateBinding(single, MinorCross); err == nil {
		t.Fatal("single-volume 1.1 binding widened its dependencies")
	}
	single.Dependencies, single.Sources = nil, bound.Sources
	if err := validateBinding(single, MinorCross); err == nil {
		t.Fatal("single-volume binding named transaction sources")
	}
}

func TestCrossGraphVerifierBoundary(t *testing.T) {
	ctx := context.Background()
	_, bound, p, _ := crossFixture(t)
	proof := crossProtection(t, bound, p)
	got, result, err := VerifyCrossGraph(ctx, proof.Graph, 32, p)
	if err != nil || !equal(got, bound) || !bytes.Equal(result, p.outcome) || p.calls != 1 {
		t.Fatal("cross graph", err, p.calls)
	}
	if _, _, err := VerifyCrossGraph(ctx, proof.Graph, 32, nil); !errors.Is(err, ErrBlocked) {
		t.Fatal("nil transaction verifier defaulted", err)
	}
	p.denyTxn = true
	if _, _, err := VerifyCrossGraph(ctx, proof.Graph, 32, p); err == nil {
		t.Fatal("transaction verifier denial ignored")
	}
	p.denyTxn = false
}

func TestCrossGraphTransactionSources(t *testing.T) {
	ctx := context.Background()
	_, bound, p, _ := crossFixture(t)
	proof := crossProtection(t, bound, p)
	if _, _, err := VerifyGraph(proof.Graph, 32); !errors.Is(err, ErrBlocked) {
		t.Fatal("transaction sources verified without a verifier", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*Graph)
	}{
		{"missing txn sources", func(g *Graph) { g.Txn = nil }},
		{"missing complete", func(g *Graph) { g.Txn.Complete = nil }},
		{"missing result", func(g *Graph) { g.Txn.Result = nil }},
		{"result wrong kind", func(g *Graph) { g.Txn.Result.Kind = TxnClaimKind }},
		{"result outside anchor", func(g *Graph) { g.Txn.Result.Stream.Volume = id(0x12) }},
		{"complete outside coordinator", func(g *Graph) { g.Txn.Complete.Stream.Volume = id(0x11) }},
		{"no txn bytes", func(g *Graph) { g.Txn.Frames = nil }},
		{"duplicate txn bytes", func(g *Graph) { g.Txn.Frames = append(g.Txn.Frames, g.Txn.Frames[0]) }},
		{"mixed minor frames", func(g *Graph) {
			b, _, _ := fixture(t)
			g.Frames = append(g.Frames, protection(t, b, 1).Graph.Frames[0])
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := clone(proof.Graph)
			tc.mutate(&g)
			// Only the package's own checks may refuse these graphs.
			if _, _, err := VerifyCrossGraph(ctx, g, 32, acceptTxn{}); err == nil {
				t.Fatal("invalid cross graph accepted")
			}
		})
	}
	changed := clone(proof.Graph)
	changed.Txn.Frames[0] = []byte("forged")
	if _, _, err := VerifyCrossGraph(ctx, changed, 32, p); err == nil {
		t.Fatal("verifier did not see the exact transaction bytes")
	}
	if _, _, err := VerifyCrossGraph(ctx, proof.Graph, 7, p); err == nil {
		t.Fatal("transaction frames escaped the frame bound")
	}
}

// acceptTxn accepts every transaction source. It isolates the package's own
// structural checks in refusal tests; it is never a usable provider.
type acceptTxn struct{}

func (acceptTxn) VerifyBind(context.Context, Binding) error { return nil }
func (acceptTxn) VerifyTxnSources(context.Context, Binding, []byte, []record.NormalRef, [][]byte) error {
	return nil
}

// TestCrossGraphUnboundRootComplete refuses a TxnComplete on a root that was
// never bound: only a REJECTED TxnResult may precede the bind.
func TestCrossGraphUnboundRootComplete(t *testing.T) {
	b, _, p, _ := crossFixture(t)
	frames, _, root := chain(t, b, MinorCross, 1, nil, []byte(`{"outcome":"REJECTED"}`))
	result := txnRef(id(0x11), 3, TxnResultKind, "result")
	complete := txnRef(id(0x12), 9, TxnCompleteKind, "complete")
	g := Graph{Root: root, Frames: frames, Txn: &TxnSources{Result: &result, Frames: clone(p.frames)}}
	if _, _, err := VerifyCrossGraph(context.Background(), g, 32, acceptTxn{}); err != nil {
		t.Fatal("REJECTED before bind refused", err)
	}
	g.Txn.Complete = &complete
	if _, _, err := VerifyCrossGraph(context.Background(), g, 32, acceptTxn{}); err == nil {
		t.Fatal("unbound root named a TxnComplete")
	}
}

func TestCrossGraphParticipantDependency(t *testing.T) {
	ctx := context.Background()
	b, bound, p, _ := crossFixture(t)
	dep := clone(b)
	dep.Origin.Volume = id(0x12)
	dep.Operation = id(0x41)
	dep.Claim.Number = 2
	dep.Intent = []byte(`{"opcode":"MKDIR"}`)
	dep.Claim.Original = sha256.Sum256(dep.Intent)
	depFrames, depSelection, depResult := chain(t, dep, MinorCross, 1, nil, []byte(`{"code":"OK"}`))
	build := func(root Binding) Graph {
		root.Dependencies = []Ref{depResult}
		frames, _, rr := chain(t, root, MinorCross, 2, &depSelection, p.outcome)
		g := crossProtection(t, bound, p).Graph
		g.Root, g.Frames = rr, append(append([][]byte(nil), depFrames...), frames...)
		return g
	}
	p.bound.Dependencies = []Ref{depResult}
	if _, _, err := VerifyCrossGraph(ctx, build(bound), 32, p); err != nil {
		t.Fatal("participant dependency graph refused", err)
	}
	narrow := clone(bound)
	narrow.Cross.Participants = []record.UUID{id(0x11), id(0x13)}
	narrow.Cross.Coordinator = id(0x13)
	narrow.Dependencies = []Ref{depResult}
	f := Frame{Stream: narrow.Origin, Sequence: 1, Creator: narrow.OriginLaunch, Operation: narrow.Operation, Kind: BindingKind, Binding: &narrow}
	if _, err := EncodeMinor(f, MinorCross); err == nil {
		t.Fatal("dependency outside the participant vector encoded")
	}
}

func TestCrossLedgerBindProtectAndSameIDRetry(t *testing.T) {
	ctx := context.Background()
	b, bound, p, c := crossFixture(t)
	path := filepath.Join(runDir(t), "claims")
	l := openFixture(t, path, c)
	allocate(t, l, b, 1)
	reserve(t, l, b)
	proof := crossProtection(t, bound, p)
	if _, err := l.Protect(ctx, b.Scope, b.Claim, proof); !errors.Is(err, ErrConflict) {
		t.Fatal("cross result protected before the bind", err)
	}
	p.denyBind = true
	if _, err := l.Bind(ctx, bound); !errors.Is(err, ErrBlocked) {
		t.Fatal("unprotected TxnBind accepted", err)
	}
	p.denyBind = false
	entry, err := l.Bind(ctx, bound)
	if err != nil || entry.Status != Pending || !equal(entry.Binding, &bound) {
		t.Fatal("bind", entry.Status, err)
	}
	if again, err := l.Bind(ctx, bound); err != nil || !equal(again, entry) {
		t.Fatal("identical bind retry", err)
	}
	checkRebindConflicts(t, l, bound)
	if _, err := l.Reserve(ctx, b); !errors.Is(err, ErrConflict) {
		t.Fatal("retry without the stored Cross accepted", err)
	}
	terminal, err := l.Protect(ctx, b.Scope, b.Claim, proof)
	if err != nil || terminal.Status != Terminal || !bytes.Equal(terminal.Result, p.outcome) {
		t.Fatal("protect", terminal.Status, err)
	}
	checkSameIDRetry(t, l, b, bound, p, proof, terminal)
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	refuseOpenAsMinor(t, path, c, Minor)
	reopened := openFixture(t, path, c)
	checkSameIDRetry(t, reopened, b, bound, p, proof, terminal)
	if err := reopened.Retire(ctx, b.Scope, b.Claim.Anchor, 1, []byte("protected permanent floor")); err != nil {
		t.Fatal("floor over a protected cross result", err)
	}
	if got, err := reopened.Resolve(ctx, b.Scope, b.Claim); !errors.Is(err, ErrRetired) || got.Status != Retired {
		t.Fatal("retired cross claim", got.Status, err)
	}
}

func TestCrossLedger10Refusals(t *testing.T) {
	ctx := context.Background()
	b, bound, p, c := crossFixture(t)
	c10 := c
	c10.Minor = Minor
	path10 := filepath.Join(runDir(t), "v10")
	l10 := openFixture(t, path10, c10)
	allocate(t, l10, b, 1)
	reserve(t, l10, b)
	if _, err := l10.Bind(ctx, bound); err == nil {
		t.Fatal("1.0 ledger bound a cross claim")
	}
	if _, err := l10.Protect(ctx, b.Scope, b.Claim, crossProtection(t, bound, p)); err == nil {
		t.Fatal("1.0 ledger protected a 1.1 graph")
	}
	p.bound = b
	if entry, err := l10.Protect(ctx, b.Scope, b.Claim, protection(t, b, 1)); err != nil || entry.Status != Terminal {
		t.Fatal("1.0 ledger lost its single-volume path", err)
	}
	if err := l10.Close(); err != nil {
		t.Fatal(err)
	}
	refuseOpenAsMinor(t, path10, c, MinorCross)
	bad := c
	bad.Minor = 2
	if opened, err := Open(ctx, filepath.Join(runDir(t), "bad"), bad); err == nil {
		_ = opened.Close()
		t.Fatal("unknown ledger minor accepted")
	}
}

func TestCrossLedgerWithoutVerifierRefusals(t *testing.T) {
	ctx := context.Background()
	b, bound, p, c := crossFixture(t)
	noTxn := c
	noTxn.Transactions = nil
	l := openFixture(t, filepath.Join(runDir(t), "notxn"), noTxn)
	allocate(t, l, b, 2)
	early := clone(bound)
	early.Claim.Number = 2
	p.binding = early // admission would accept it: only the ledger guard refuses
	if _, err := l.Reserve(ctx, early); err == nil {
		t.Fatal("Cross written before the claim was reserved")
	}
	p.binding = b
	reserve(t, l, b)
	if _, err := l.Bind(ctx, bound); !errors.Is(err, ErrBlocked) {
		t.Fatal("bind without a transaction verifier", err)
	}
	p.bound = b // retention would accept it: only the minor check refuses
	if _, err := l.Protect(ctx, b.Scope, b.Claim, protection(t, b, 1)); err == nil {
		t.Fatal("1.1 ledger protected a 1.0 graph")
	}
	frames, _, root := chain(t, b, MinorCross, 1, nil, []byte(`{"code":"OK"}`))
	single := Graph{Root: root, Frames: frames}
	if entry, err := l.Protect(ctx, b.Scope, b.Claim, Protection{Graph: single, Evidence: sign(single)}); err != nil || entry.Status != Terminal {
		t.Fatal("1.1 single-volume protection", err)
	}
	if _, err := l.Bind(ctx, bound); !errors.Is(err, ErrConflict) {
		t.Fatal("terminal single-volume claim later bound", err)
	}
}

// TestCrossLedgerProtectNeedsTxnVerifier denies the transaction sources of a
// bound claim, then reopens without a verifier: Protect fails closed both times.
func TestCrossLedgerProtectNeedsTxnVerifier(t *testing.T) {
	ctx := context.Background()
	b, bound, p, c := crossFixture(t)
	path := filepath.Join(runDir(t), "claims")
	l := openFixture(t, path, c)
	allocate(t, l, b, 1)
	reserve(t, l, b)
	if _, err := l.Bind(ctx, bound); err != nil {
		t.Fatal(err)
	}
	proof := crossProtection(t, bound, p)
	p.denyTxn = true
	if _, err := l.Protect(ctx, b.Scope, b.Claim, proof); !errors.Is(err, ErrBlocked) {
		t.Fatal("denied transaction sources protected", err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	p.denyTxn = false
	noTxn := c
	noTxn.Transactions = nil
	reopened := openFixture(t, path, noTxn)
	if _, err := reopened.Protect(ctx, b.Scope, b.Claim, proof); !errors.Is(err, ErrBlocked) {
		t.Fatal("protected without a transaction verifier", err)
	}
	if got, err := reopened.Resolve(ctx, b.Scope, b.Claim); err != nil || got.Status != Pending || !equal(got.Binding, &bound) {
		t.Fatal("refused protection changed state", got.Status, err)
	}
}

// checkRebindConflicts asserts that no rebind or retry changes the stored Cross.
func checkRebindConflicts(t *testing.T, l *Ledger, bound Binding) {
	t.Helper()
	ctx := context.Background()
	for name, mutate := range map[string]func(*Binding){
		"coordinator":  func(x *Binding) { x.Cross.Coordinator = id(0x11) },
		"participants": func(x *Binding) { x.Cross.Participants = []record.UUID{id(0x11), id(0x12), id(0x13)} },
		"manifest":     func(x *Binding) { x.Cross.ManifestVersion = 2 },
	} {
		changed := clone(bound)
		mutate(&changed)
		if _, err := l.Bind(ctx, changed); !errors.Is(err, ErrConflict) {
			t.Fatal("rebind changed", name, err)
		}
		if _, err := l.Reserve(ctx, changed); !errors.Is(err, ErrConflict) {
			t.Fatal("retry with changed", name, err)
		}
	}
}

// checkSameIDRetry retries the terminal claim through another exporter scope
// and another O; the stored binding and result stay byte-identical.
func checkSameIDRetry(t *testing.T, l *Ledger, b, bound Binding, p *txnProofs, proof Protection, terminal Entry) {
	ctx := context.Background()
	t.Helper()
	other := p.scopes[1]
	resolved, err := l.Resolve(ctx, other, b.Claim)
	if err != nil || !equal(resolved, terminal) {
		t.Fatal("cross-origin resolve", resolved.Status, err)
	}
	retried, err := l.Reserve(ctx, *resolved.Binding)
	if err != nil || !equal(retried, terminal) {
		t.Fatal("same-ID retry changed the result", retried.Status, err)
	}
	forwarded := clone(bound)
	forwarded.Origin.Origin, forwarded.Origin.Journal = id(0x88), id(0x89)
	forwarded.OriginLaunch = record.Launch{Node: id(0x88), Incarnation: id(0x8a)}
	if _, err := l.Reserve(ctx, forwarded); !errors.Is(err, ErrConflict) {
		t.Fatal("retry through another O replaced the original", err)
	}
	if again, err := l.Protect(ctx, b.Scope, b.Claim, proof); err != nil || !equal(again, terminal) {
		t.Fatal("identical protection retry", err)
	}
	changed := proof
	changed.Graph = clone(proof.Graph)
	changed.Graph.Txn.Frames[0] = []byte("other claim frame")
	changed.Evidence = sign(changed.Graph)
	p.frames = changed.Graph.Txn.Frames
	if _, err := l.Protect(ctx, b.Scope, b.Claim, changed); !errors.Is(err, ErrConflict) {
		t.Fatal("different terminal graph accepted", err)
	}
	p.frames = proof.Graph.Txn.Frames
}

type crossCase struct {
	name   string
	mutate func(*Binding)
}

// crossRefusalCases lists invalid mutations of a bound cross-volume binding.
func crossRefusalCases(bound Binding) []crossCase {
	many := make([]record.UUID, 65)
	for i := range many {
		many[i] = record.UUID{0: 0x11, 1: byte(i), 15: 1}
	}
	return []crossCase{
		{"one participant", func(b *Binding) { b.Cross.Participants = []record.UUID{id(0x11)}; b.Cross.Coordinator = id(0x11) }},
		{"too many participants", func(b *Binding) { b.Cross.Participants = many }},
		{"unsorted participants", func(b *Binding) { b.Cross.Participants = []record.UUID{id(0x12), id(0x11)} }},
		{"duplicate participants", func(b *Binding) { b.Cross.Participants = []record.UUID{id(0x11), id(0x11), id(0x12)} }},
		{"anchor not participant", func(b *Binding) { b.Cross.Participants = []record.UUID{id(0x12), id(0x13)} }},
		{"coordinator not participant", func(b *Binding) { b.Cross.Coordinator = id(0x13) }},
		{"participant outside authority", func(b *Binding) { b.Cross.Participants = []record.UUID{id(0x11), id(0x12), id(0x14)} }},
		{"closure mismatch", func(b *Binding) { b.Cross.Closure = id(0x99) }},
		{"manifest version zero", func(b *Binding) { b.Cross.ManifestVersion = 0 }},
		{"zero manifest digest", func(b *Binding) { b.Cross.Manifest = record.Hash{} }},
		{"short bind ref", func(b *Binding) { b.Cross.Bind = b.Cross.Bind[:100] }},
		{"bind ref not in sources", func(b *Binding) {
			b.Cross.Bind, _ = EncodeBindRef(txnRef(id(0x11), 7, TxnBindKind, "other bind"))
		}},
		{"missing claim source", func(b *Binding) {
			b.Sources = []record.NormalRef{txnRef(id(0x11), 2, TxnBindKind, "bind")}
		}},
		{"two bind sources", func(b *Binding) {
			b.Sources = append(b.Sources, txnRef(id(0x11), 8, TxnBindKind, "second bind"))
			sortSources(b.Sources)
		}},
		{"txn source in other volume", func(b *Binding) {
			b.Sources = []record.NormalRef{txnRef(id(0x12), 1, TxnClaimKind, "claim"), txnRef(id(0x11), 2, TxnBindKind, "bind")}
			sortSources(b.Sources)
		}},
		{"unsupported txn kind source", func(b *Binding) {
			b.Sources = append(b.Sources, txnRef(id(0x11), 9, TxnResultKind, "a result is terminal evidence"))
			sortSources(b.Sources)
		}},
		{"dependency outside participants", func(b *Binding) { b.Dependencies = []Ref{depRef(bound, id(0x13))} }},
	}
}

// depRef names a public result in another volume of bound's history.
func depRef(bound Binding, volume record.UUID) Ref {
	s := bound.Origin
	s.Volume = volume
	return Ref{Stream: s, Sequence: 4, Creator: bound.OriginLaunch, Kind: ResultKind, Hash: sha256.Sum256([]byte("dep"))}
}

// refuseOpenAsMinor asserts that a ledger file never opens under another minor.
func refuseOpenAsMinor(t *testing.T, path string, c Config, minor uint16) {
	t.Helper()
	c.Minor = minor
	if opened, err := Open(context.Background(), path, c); err == nil {
		_ = opened.Close()
		t.Fatalf("ledger opened as minor %d", minor)
	}
}

// TestCrossBindAfterEmptySources binds a claim reserved with an empty,
// non-nil Sources ("[]"), which both minors accept as canonical.
func TestCrossBindAfterEmptySources(t *testing.T) {
	ctx := context.Background()
	b, bound, p, c := crossFixture(t)
	b.Sources = []record.NormalRef{}
	p.binding = b
	l := openFixture(t, filepath.Join(runDir(t), "claims"), c)
	allocate(t, l, b, 1)
	reserve(t, l, b)
	if entry, err := l.Bind(ctx, bound); err != nil || !equal(entry.Binding, &bound) {
		t.Fatal("bind after an empty Sources reservation", err)
	}
}
