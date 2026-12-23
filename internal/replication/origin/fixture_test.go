package origin

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func uid(b byte) record.UUID {
	var id record.UUID
	for i := range id {
		id[i] = b
	}
	return id
}

func object() record.ObjectID {
	return record.ObjectID{Home: uid(0x11), Allocation: record.UUID{0x77, 0x77, 0x77, 0x77, 0x77, 0x77, 0x47, 0x77, 0x87, 0x77, 0x77, 0x77, 0x77, 0x77, 0x77, 0x77}}
}

func metadata() record.Metadata {
	tm := record.Time{Seconds: -1, Nanoseconds: 123456789}
	return record.Metadata{Revision: 4, Type: 1, UID: 1000, GID: 1000, Mode: 0644, Size: 5, Nlink: 1, Atime: tm, Mtime: tm, Ctime: tm}
}

func writeMutation() record.Mutation {
	chosen := []record.ObjectEdit{{Object: object(), ExpectedRevision: 3, After: metadata()}}
	creds := record.Credentials{UID: 1000, GID: 1000, Groups: []uint32{1000}}
	return record.Mutation{
		Intent:         record.Intent{Kind: 8, Arguments: record.Write{Object: object(), Offset: 2, Data: []byte{0, 255, 65}}, SelectedMetadata: chosen},
		Redo:           record.Redo{Objects: chosen},
		Authorizations: []record.Authorization{{Object: object(), ObjectRevision: 3, View: uid(0x88), PolicyRevision: 1, Credentials: creds}},
	}
}

func grantDocument(op byte) record.RequestDocument {
	id := record.RequestID{Session: fsapi.SessionID{Principal: record.Principal{Realm: uid(0x11), Subject: "u"}, Anchor: uid(0x22), Nonce: uid(op)}, Number: 1}
	v := record.InternalRequest{Version: 1, ID: id, NamespaceVolume: uid(0x11), View: uid(0x55), Intent: writeMutation().Intent}
	return record.RequestDocument{Class: 2, Internal: &v}
}

// world is one consistent closure: A=0x44 sequences, B=0x66 is the owner
// partner and O=0xaa is a remote origin, so M=A.
type world struct {
	t         testing.TB
	authority record.NormalAuthority
	hash      record.Hash
	origin    record.OriginStream
	launch    record.Launch
	aStream   record.OriginStream
	aNext     uint64
	source    *memorySource
	peer      *recordingPeer
	o         *Origin
	previous  *record.SelectedRef // the slot that complete finished last
}

func newWorld(t testing.TB) *world {
	t.Helper()
	a := record.NormalAuthority{Cluster: uid(1), Registry: uid(2), RegistryRevision: 1, RecoveryGeneration: uid(3), Closure: uid(4), ManifestVersion: 1,
		Admitted:     []record.UUID{uid(0x44), uid(0x66), uid(0x88), uid(0xaa)},
		Volumes:      []record.NormalVolume{{Volume: uid(0x11), Generation: uid(0x22), Configuration: uid(0x33), Epoch: 7, Replicas: []record.UUID{uid(0x44), uid(0x66), uid(0x88)}}},
		Sequencer:    record.Launch{Node: uid(0x44), Incarnation: uid(0x55)},
		OwnerPartner: record.Launch{Node: uid(0x66), Incarnation: uid(0x77)},
		FenceLineage: []record.Hash{sha256.Sum256([]byte("positive fence lineage"))}}
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, authority: a, hash: h, aNext: 1, source: &memorySource{}, peer: &recordingPeer{}}
	w.origin = record.OriginStream{Cluster: a.Cluster, Volume: uid(0x11), Generation: uid(0x22), Configuration: uid(0x33), Epoch: 7, Origin: uid(0xaa), Journal: uid(0xab)}
	w.launch = record.Launch{Node: uid(0xaa), Incarnation: uid(0xac)}
	w.aStream = w.origin
	w.aStream.Origin, w.aStream.Journal = a.Sequencer.Node, uid(0xb0)
	w.o = w.newOrigin(w.source, 1)
	return w
}

func (w *world) newOrigin(s Source, next uint64) *Origin {
	w.t.Helper()
	o, err := New(Config{Authority: w.authority, Stream: w.origin, Launch: w.launch, Session: uid(0xc0), Next: next, Source: s, Peer: w.peer,
		Now: func() record.Time { return record.Time{Seconds: 1} }})
	if err != nil {
		w.t.Fatal(err)
	}
	return o
}

func (w *world) request(op byte) record.Request {
	d := grantDocument(op)
	internal := *d.Internal
	internal.Intent.SelectedMetadata = nil
	d.Internal = &internal
	return record.Request{Operation: uid(op), Origin: w.origin, Document: d, Credentials: record.Credentials{UID: 1000, GID: 1000, Groups: []uint32{1000}}}
}

// grant builds A's exact grant for op at serial; edit may perturb it.
func (w *world) grant(op byte, serial uint64, edit func(*record.NormalGrant)) ([]byte, record.NormalRef) {
	w.t.Helper()
	g := record.NormalGrant{Authority: w.authority, Slot: record.OrderedSlot{Authority: w.hash, Sequencer: w.authority.Sequencer, Serial: serial},
		Baseline: sha256.Sum256([]byte("verified baseline")), Origin: w.origin, OriginLaunch: w.launch, Recipient: w.authority.Sequencer,
		Operation: uid(op), Document: grantDocument(op), Credentials: record.Credentials{UID: 1000, GID: 1000, Groups: []uint32{1000}},
		Mutation: writeMutation(), Result: record.GrantResult{AcceptedBytes: 3}, NoEffectResult: record.GrantResult{Code: 1}}
	if serial > 1 {
		g.Predecessor = w.previous
	}
	if edit != nil {
		edit(&g)
	}
	return w.aFrame(uid(op), g)
}

func (w *world) aFrame(op record.UUID, payload any) ([]byte, record.NormalRef) {
	w.t.Helper()
	b, err := record.EncodeNormal(record.NormalRecord{Stream: w.aStream, Sequence: w.aNext, Operation: op, Creator: w.authority.Sequencer, Payload: payload})
	if err != nil {
		w.t.Fatal(err)
	}
	w.aNext++
	ref, err := record.NormalReference(b)
	if err != nil {
		w.t.Fatal(err)
	}
	return b, ref
}

func (w *world) slot(serial uint64) record.OrderedSlot {
	return record.OrderedSlot{Authority: w.hash, Sequencer: w.authority.Sequencer, Serial: serial}
}

// accept builds M's acceptance; through is O's durable prefix it covers.
func (w *world) accept(op byte, serial uint64, grant record.NormalRef, phase uint8, target record.NormalRef, through uint64) ([]byte, record.NormalRef) {
	return w.aFrame(uid(op), record.MemoryAcceptance{Grant: grant, Slot: w.slot(serial), Origin: w.origin, Recipient: w.authority.Sequencer, Phase: phase, Target: target, DurableThrough: through, Dependencies: []record.NormalRef{target}})
}

func (w *world) selection(op byte, serial uint64, grant, choice, acceptance record.NormalRef, outcome uint8) ([]byte, record.NormalRef) {
	s := record.SlotSelection{Grant: grant, Slot: w.slot(serial), Outcome: outcome, Choice: choice, Acceptance: acceptance, Volumes: []record.UUID{w.origin.Volume}}
	if serial > 1 {
		s.Predecessor = w.previous
	}
	return w.aFrame(uid(op), s)
}

func (w *world) published(grant, result record.NormalRef, selected record.SelectedRef) record.NormalControl {
	return record.NormalControl{Header: record.ControlHeader{Authority: w.hash, Closure: w.authority.Closure, Sender: w.authority.Sequencer, Receiver: w.launch, Session: uid(0xc0)},
		Payload: record.Published{Grant: grant, Selected: selected, Result: result, Visible: selected, Generation: 1}}
}

// memorySource is a contiguous in-RAM Source; fail makes chosen appends
// uncertain, as an fsync error would.
type memorySource struct {
	mu     sync.Mutex
	frames [][]byte
	calls  int
	fail   func(record.NormalRecord) bool
}

func (s *memorySource) Append(_ context.Context, frame []byte) (record.NormalRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	r, err := record.DecodeNormal(frame)
	if err != nil {
		return record.NormalRef{}, err
	}
	if s.fail != nil && s.fail(r) {
		return record.NormalRef{}, errors.New("injected sync failure")
	}
	s.frames = append(s.frames, append([]byte(nil), frame...))
	return record.NormalReference(frame)
}

func (s *memorySource) kinds(t testing.TB) []any {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []any{}
	for _, f := range s.frames {
		r, err := record.DecodeNormal(f)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, r.Payload)
	}
	return out
}

func (s *memorySource) last(t testing.TB) (record.NormalRecord, record.NormalRef) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.frames[len(s.frames)-1]
	r, err := record.DecodeNormal(f)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(f)
	if err != nil {
		t.Fatal(err)
	}
	return r, ref
}

type sent struct {
	to      record.Launch
	frame   []byte
	control *record.NormalControl
}

type recordingPeer struct {
	mu       sync.Mutex
	sent     []sent
	barriers []barrierCall
	fail     error // of every send, which is then not recorded
}

func (p *recordingPeer) Data(_ context.Context, to record.Launch, frame []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail != nil {
		return p.fail
	}
	p.sent = append(p.sent, sent{to: to, frame: append([]byte(nil), frame...)})
	return nil
}

func (p *recordingPeer) Control(_ context.Context, to record.Launch, c record.NormalControl) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail != nil {
		return p.fail
	}
	p.sent = append(p.sent, sent{to: to, control: &c})
	return nil
}

func (p *recordingPeer) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.sent)
}
