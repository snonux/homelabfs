package emergency

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// graphWorld is a consistent 2.0 emergency graph: MUTATION(1) ->
// E_COMMIT(3) -> E_PROTECT(4), all by the designated launch of the golden
// EmergencyAuthority, plus the objects they name.
type graphWorld struct {
	mutation, commit, protect []byte
	mutationRef, commitRef    RecordRef
	authority, selection      []byte
	plan                      []byte
}

func encodeAt(t *testing.T, f Frame, seq uint64) ([]byte, RecordRef) {
	t.Helper()
	f.Header.Sequence = seq
	b, err := EncodeFrame(f)
	if err != nil {
		t.Fatalf("seq %d kind %d: %v", seq, f.Header.Kind, err)
	}
	g, err := DecodeFrame(b)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := FrameRecordRef(g, b)
	if err != nil {
		t.Fatal(err)
	}
	return b, ref
}

func mustObject(t *testing.T, kind Kind, payload string) []byte {
	t.Helper()
	b, err := EncodeObject(kind, []byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustRef(t *testing.T, object []byte) ObjectRef {
	t.Helper()
	r, err := RefOf(object)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func newGraphWorld(t *testing.T) graphWorld {
	w := graphWorld{authority: golden(t, "emergency_object"), selection: mustObject(t, KindSelection, "selection"), plan: mustObject(t, KindPlan, "plan")}
	w.mutation, w.mutationRef = encodeAt(t, inheritedFrame(t, RecordMutation, Minor20), 1)
	commit := emergencyFrame(t, RecordECommit, Minor20)
	commit.Body = ECommit{Mutation: w.mutationRef, Dependencies: fxPrefix(1), Selected: mustRef(t, w.selection)}
	w.commit, w.commitRef = encodeAt(t, commit, 3)
	w.protect, _ = encodeAt(t, w.protectFrame(t, w.commitRef, []RecordRef{w.mutationRef}), 4)
	return w
}

func (w graphWorld) protectFrame(t *testing.T, target RecordRef, deps []RecordRef) Frame {
	f := emergencyFrame(t, RecordEProtect, Minor20)
	f.Body = EProtect{Target: target, Prefix: fxPrefix(target.Frame.Position.Sequence), Dependencies: deps,
		Objects: []ObjectRef{mustRef(t, w.authority), mustRef(t, w.plan), mustRef(t, w.selection)}}
	return f
}

func (w graphWorld) objects() [][]byte { return [][]byte{w.authority, w.selection, w.plan} }

func (w graphWorld) input(frames ...[]byte) GraphInput {
	return GraphInput{Minor: Minor20, Frames: frames, Objects: w.objects()}
}

// TestGraphAccepts verifies the consistent world and resolves its nodes.
func TestGraphAccepts(t *testing.T) {
	w := newGraphWorld(t)
	g, err := VerifyEmergencyGraph(w.input(w.mutation, w.commit, w.protect))
	if err != nil {
		t.Fatal(err)
	}
	if n := g.Node(w.commitRef); n == nil || n.Frame.Header.Kind != RecordECommit {
		t.Fatal("E_COMMIT node not resolved")
	}
	relabelled := w.commitRef
	relabelled.Protection = ProtectionNormal
	if g.Node(relabelled) != nil {
		t.Fatal("node resolved under another protection")
	}
}

// TestGraphMissingDependency: a proof without its target, or a frame
// without a named object, makes the whole graph unusable.
func TestGraphMissingDependency(t *testing.T) {
	w := newGraphWorld(t)
	if _, err := VerifyEmergencyGraph(w.input(w.mutation, w.protect)); !errors.Is(err, ErrMissingDependency) {
		t.Fatalf("missing target: %v", err)
	}
	in := w.input(w.mutation, w.commit, w.protect)
	in.Objects = [][]byte{w.authority, w.plan}
	if _, err := VerifyEmergencyGraph(in); !errors.Is(err, ErrMissingDependency) {
		t.Fatalf("missing selection object: %v", err)
	}
	in.Objects = [][]byte{w.selection, w.plan}
	if _, err := VerifyEmergencyGraph(in); !errors.Is(err, ErrMissingDependency) {
		t.Fatalf("missing authority object: %v", err)
	}
}

// TestGraphNormalProofRelabelled: a 2.0 mode-NORMAL COMMIT referenced as
// EMERGENCY at its exact key is mode confusion, not a second record.
func TestGraphNormalProofRelabelled(t *testing.T) {
	w := newGraphWorld(t)
	v1 := mustV1Mutation(t)
	rec, err := record.Decode(v1)
	if err != nil {
		t.Fatal(err)
	}
	fr, err := record.ReferenceTo(rec, v1)
	if err != nil {
		t.Fatal(err)
	}
	commit := inheritedFrame(t, RecordCommit, Minor20)
	commit.Body.(*Inherited).Body.Slots[0].Record = RecordRef{Encoding: EncodingV1, Protection: ProtectionNormal, Frame: frameRefFromV1(fr)}
	normal, normalRef := encodeAt(t, commit, 2)
	if _, err := VerifyEmergencyGraph(w.input(v1, w.mutation, normal, w.commit, w.protect)); err != nil {
		t.Fatalf("graph with a normal COMMIT: %v", err)
	}
	relabelled := normalRef
	relabelled.Protection = ProtectionEmergency
	proof, _ := encodeAt(t, w.protectFrame(t, w.commitRef, []RecordRef{w.mutationRef, relabelled}), 4)
	_, err = VerifyEmergencyGraph(w.input(v1, w.mutation, normal, w.commit, proof))
	if !errors.Is(err, ErrModeConfusion) {
		t.Fatalf("relabelled normal proof: %v", err)
	}
}

// TestGraphAcceptOfEmergencyCandidate: an ACCEPT whose NORMAL candidate key
// resolves to a mode-E frame is mode confusion.
func TestGraphAcceptOfEmergencyCandidate(t *testing.T) {
	w := newGraphWorld(t)
	f := inheritedFrame(t, RecordAccept, Minor20)
	candidate := w.mutationRef
	candidate.Protection = ProtectionNormal
	f.Body.(*Inherited).Body.Slots[0].Record = candidate
	accept, _ := encodeAt(t, f, 2)
	if _, err := VerifyEmergencyGraph(w.input(w.mutation, accept)); !errors.Is(err, ErrModeConfusion) {
		t.Fatalf("ACCEPT of an emergency candidate: %v", err)
	}
}

// TestGraphAcceptReporterOwnerAndSelfPartner: bytes of an ACCEPT with
// reporter = owner, or of a NORMAL authority with partner = owner, are
// refused when the graph decodes them.
func TestGraphAcceptReporterOwnerAndSelfPartner(t *testing.T) {
	accept, _ := encodeAt(t, inheritedFrame(t, RecordAccept, Minor20), 2)
	owner, partner := uid(0x44), uid(0x55)
	reporterOwner := append([]byte(nil), accept...)
	at := bytes.LastIndex(reporterOwner, partner[:])
	copy(reporterOwner[at:], owner[:])
	fixCRC(reporterOwner)
	selfPartner := append([]byte(nil), accept...)
	at = bytes.Index(selfPartner[FrameHeaderSize:], partner[:]) + FrameHeaderSize
	copy(selfPartner[at:], owner[:])
	fixCRC(selfPartner)
	for name, b := range map[string][]byte{"reporter = owner": reporterOwner, "self partner": selfPartner} {
		if _, err := VerifyEmergencyGraph(GraphInput{Minor: Minor20, Frames: [][]byte{b}}); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// TestGraphForwardReference: a frame may not name itself or a later frame
// of its own stream.
func TestGraphForwardReference(t *testing.T) {
	w := newGraphWorld(t)
	early, _ := encodeAt(t, w.protectFrame(t, w.commitRef, []RecordRef{w.mutationRef}), 2)
	if _, err := VerifyEmergencyGraph(w.input(w.mutation, w.commit, early)); !errors.Is(err, ErrGraphCycle) {
		t.Fatalf("proof before its target: %v", err)
	}
}

// TestGraphHashMismatch: a ref with the right key and another hash fails.
func TestGraphHashMismatch(t *testing.T) {
	w := newGraphWorld(t)
	wrong := w.commitRef
	wrong.Frame.SHA256[0] ^= 1
	proof, _ := encodeAt(t, w.protectFrame(t, wrong, []RecordRef{w.mutationRef}), 4)
	if _, err := VerifyEmergencyGraph(w.input(w.mutation, w.commit, proof)); !errors.Is(err, ErrRefMismatch) {
		t.Fatalf("hash mismatch: %v", err)
	}
}

// TestGraphKindRules covers the E_COMMIT/E_PROTECT/E_IMPORT/MODE_INSTALL
// target rules.
func TestGraphKindRules(t *testing.T) {
	w := newGraphWorld(t)
	_, protectRef := encodeAt(t, w.protectFrame(t, w.commitRef, []RecordRef{w.mutationRef}), 4)
	proofOfProof, _ := encodeAt(t, w.protectFrame(t, protectRef, nil), 5)
	if _, err := VerifyEmergencyGraph(w.input(w.mutation, w.commit, w.protect, proofOfProof)); err == nil || !strings.Contains(err.Error(), "E_PROTECT target kind") {
		t.Errorf("E_PROTECT of an E_PROTECT: %v", err)
	}
	badCommit := emergencyFrame(t, RecordECommit, Minor20)
	badCommit.Body = ECommit{Mutation: w.commitRef, Dependencies: fxPrefix(1), Selected: mustRef(t, w.selection)}
	bc, _ := encodeAt(t, badCommit, 5)
	if _, err := VerifyEmergencyGraph(w.input(w.mutation, w.commit, bc)); err == nil || !strings.Contains(err.Error(), "not a MUTATION") {
		t.Errorf("E_COMMIT of a non-MUTATION: %v", err)
	}
	imp := emergencyFrame(t, RecordEImport, Minor20)
	imp.Body = EImport{Original: w.mutationRef, Selection: mustRef(t, w.selection), Dependencies: nil}
	if _, err := EncodeFrame(imp); err == nil {
		t.Error("E_IMPORT of an emergency frame encoded")
	}
	install := emergencyFrame(t, RecordModeInstall, Minor20)
	exit := mustObject(t, KindExitPrepare, "exit")
	install.Body = ModeInstall{Mode: NormalRequired, Exit: mustRef(t, exit), AuthorityVector: []AuthorityRef{fxNormalAuthority()}}
	mi, _ := encodeAt(t, install, 4)
	in := w.input(w.mutation, w.commit, mi)
	in.Objects = append(in.Objects, exit)
	if _, err := VerifyEmergencyGraph(in); err != nil {
		t.Fatalf("MODE_INSTALL last: %v", err)
	}
	early, _ := encodeAt(t, install, 2)
	in.Frames = [][]byte{w.mutation, early, w.commit, w.protect}
	if _, err := VerifyEmergencyGraph(in); err == nil || !strings.Contains(err.Error(), "after MODE_INSTALL") {
		t.Errorf("mode-E frame after MODE_INSTALL: %v", err)
	}
}

// TestGraphImport21 checks D5's normal3 import shape rules.
func TestGraphImport21(t *testing.T) {
	r3, err := DecodeRecordRef(golden(t, "v21/normal3_record_ref"), Minor21)
	if err != nil {
		t.Fatal(err)
	}
	g := &Graph{Minor: Minor21}
	if err := g.checkImport(EImport{Original: r3}); !errors.Is(err, ErrMissingDependency) {
		t.Fatalf("import without OriginFragment: %v", err)
	}
	fragment := r3
	fragment.Normal.Kind = 11
	fragment.Normal.Sequence = 3
	if err := g.checkImport(EImport{Original: r3, Dependencies: []RecordRef{fragment}}); err != nil {
		t.Fatalf("import with OriginFragment: %v", err)
	}
	wrongKind := r3
	wrongKind.Normal.Kind = 5
	if err := g.checkImport(EImport{Original: wrongKind, Dependencies: []RecordRef{fragment}}); err == nil {
		t.Fatal("import of normal3 kind 5 accepted")
	}
	if err := g.checkImport(EImport{Original: fxRef(EncodingV2, ProtectionEmergency, 1, 0xaa)}); err == nil {
		t.Fatal("import of an import-capable E2 frame accepted")
	}
}

// TestGraphAuthorityPrefix: the sender incarnation is the designated launch
// and the authority covers the header history.
func TestGraphAuthorityPrefix(t *testing.T) {
	w := newGraphWorld(t)
	other := inheritedFrame(t, RecordMutation, Minor20)
	other.Header.Incarnation = uid(0x78)
	b, _ := encodeAt(t, other, 1)
	if _, err := VerifyEmergencyGraph(w.input(b)); err == nil || !strings.Contains(err.Error(), "designated launch") {
		t.Errorf("frame by another incarnation: %v", err)
	}
	other = inheritedFrame(t, RecordMutation, Minor20)
	other.Header.Epoch = 9
	b, _ = encodeAt(t, other, 1)
	if _, err := VerifyEmergencyGraph(w.input(b)); err == nil || !strings.Contains(err.Error(), "header history") {
		t.Errorf("frame outside the authority histories: %v", err)
	}
}

// TestGraphCaps: vertex, byte and depth caps reject before use.
func TestGraphCaps(t *testing.T) {
	w := newGraphWorld(t)
	many := make([][]byte, MaxGraphVertices+1)
	for i := range many {
		many[i] = w.mutation
	}
	if _, err := VerifyEmergencyGraph(GraphInput{Minor: Minor20, Frames: many}); !errors.Is(err, ErrBound) {
		t.Fatalf("vertex cap: %v", err)
	}
	big := make([]byte, 4<<20)
	huge := make([][]byte, 17)
	for i := range huge {
		huge[i] = big
	}
	if _, err := VerifyEmergencyGraph(GraphInput{Minor: Minor20, Frames: huge}); !errors.Is(err, ErrBound) {
		t.Fatalf("byte cap: %v", err)
	}
	checkpoint := mustObject(t, KindCheckpoint, "checkpoint")
	frames := [][]byte{}
	var prev *RecordRef
	for seq := uint64(1); seq <= MaxGraphDepth+1; seq++ {
		f := emergencyFrame(t, RecordECheckpoint, Minor20)
		f.Body = ECheckpoint{Checkpoint: mustRef(t, checkpoint), Predecessor: prev}
		b, ref := encodeAt(t, f, seq)
		frames = append(frames, b)
		prev = &ref
	}
	in := GraphInput{Minor: Minor20, Frames: frames, Objects: [][]byte{w.authority, checkpoint}}
	if _, err := VerifyEmergencyGraph(in); !errors.Is(err, ErrBound) {
		t.Fatalf("depth cap: %v", err)
	}
	in.Frames = frames[:MaxGraphDepth]
	if _, err := VerifyEmergencyGraph(in); err != nil {
		t.Fatalf("depth %d: %v", MaxGraphDepth, err)
	}
}

// TestGraphDuplicateKey: two different frames at one stream key are
// corruption.
func TestGraphDuplicateKey(t *testing.T) {
	w := newGraphWorld(t)
	f := inheritedFrame(t, RecordMutation, Minor20)
	f.Header.Operation = uid(4)
	other, _ := encodeAt(t, f, 1)
	if _, err := VerifyEmergencyGraph(w.input(w.mutation, other)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("two frames at one key: %v", err)
	}
}

// TestGraphV1Frames: v1 frames are decoded by the unchanged v1 decoder in
// 2.0 graphs and refused in 2.1 graphs.
func TestGraphV1Frames(t *testing.T) {
	v1 := mustV1Mutation(t)
	if _, err := VerifyEmergencyGraph(GraphInput{Minor: Minor20, Frames: [][]byte{v1}}); err != nil {
		t.Fatalf("v1 in 2.0: %v", err)
	}
	if _, err := VerifyEmergencyGraph(GraphInput{Minor: Minor21, Frames: [][]byte{v1}}); !errors.Is(err, ErrUnsupportedTag) {
		t.Fatalf("v1 in 2.1: %v", err)
	}
	if _, err := record.Decode(v1); err != nil {
		t.Fatal(err)
	}
}
