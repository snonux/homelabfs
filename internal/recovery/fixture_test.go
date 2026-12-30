package recovery_test

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/authz"
	"git.buetow.org/homelabfs/internal/vfs"
)

func uid(b byte) record.UUID {
	var id record.UUID
	for i := range id {
		id[i] = b
	}
	return id
}

// A=0x44 sequences, B=0x66 is the owner partner, C=0x88 is the third
// replica and O=0xaa is a remote origin outside R, so M=A for O.
var (
	nodeA = uid(0x44)
	nodeB = uid(0x66)
	nodeC = uid(0x88)
	nodeO = uid(0xaa)
)

func object() record.ObjectID {
	return record.ObjectID{Home: uid(0x11), Allocation: record.UUID{0x77, 0x77, 0x77, 0x77, 0x77, 0x77, 0x47, 0x77, 0x87, 0x77, 0x77, 0x77, 0x77, 0x77, 0x77, 0x77}}
}

func writeMutation() record.Mutation {
	tm := record.Time{Seconds: -1, Nanoseconds: 123456789}
	md := record.Metadata{Revision: 4, Type: 1, UID: 1000, GID: 1000, Mode: 0644, Size: 5, Nlink: 1, Atime: tm, Mtime: tm, Ctime: tm}
	chosen := []record.ObjectEdit{{Object: object(), ExpectedRevision: 3, After: md}}
	creds := record.Credentials{UID: 1000, GID: 1000, Groups: []uint32{1000}}
	return record.Mutation{
		Intent:         record.Intent{Kind: 8, Arguments: record.Write{Object: object(), Offset: 2, Data: []byte{0, 255, 65}}, SelectedMetadata: chosen},
		Redo:           record.Redo{Objects: chosen},
		Authorizations: []record.Authorization{{Object: object(), ObjectRevision: 3, View: uid(0x58), PolicyRevision: 1, Credentials: creds}},
	}
}

func grantDocument(op byte) record.RequestDocument {
	id := record.RequestID{Session: fsapi.SessionID{Principal: record.Principal{Realm: uid(0x11), Subject: "u"}, Anchor: uid(0x22), Nonce: uid(op)}, Number: 1}
	v := record.InternalRequest{Version: 1, ID: id, NamespaceVolume: uid(0x11), View: uid(0x55), Intent: writeMutation().Intent}
	return record.RequestDocument{Class: 2, Internal: &v}
}

// claim is one client operation through O: the frames of its protocol
// phases as they exist, and what A's continuous ledger knows.
type claim struct {
	op                                                          record.UUID
	launch                                                      record.Launch // the lifetime the grant was issued to
	grant                                                       record.NormalGrant
	grantRef                                                    record.NormalRef
	fragment, prepared, choice, commitAccept, selection, result *record.NormalRef
	resultAccept                                                *record.NormalRef
	choiceSeen                                                  bool // A received the durable choice
	decline                                                     bool // O DECLINEs instead of COMMIT
	published, replied                                          bool
	reply                                                       *record.GrantResult
}

// acceptance is one MemoryAcceptance A emitted, and to which launch.
type acceptance struct {
	ref     record.NormalRef
	payload record.MemoryAcceptance
	to      record.Launch
}

// world is one closure with a real OriginSource for O on a crashable
// simulated disk, a model of A's continuous ledger and A's real authorizer.
type world struct {
	floor          *record.ReportFloor // of a submission
	t              testing.TB
	ctx            context.Context
	authority      record.NormalAuthority
	authorityBytes []byte
	hash           record.Hash
	stream         record.OriginStream
	aStream        record.OriginStream
	launches       []record.Launch
	disk           *vfs.Simulator
	back           *shortBackend
	src            *segment.OriginSource
	oNext          uint64
	aFrames        map[record.NormalRef][]byte
	aNext          uint64
	auth           *authz.Authorizer
	claims         []*claim
	accepted       []acceptance
	durable        []segment.DurableAssertion
	log            []string
	seals          []record.LifetimeSeal
	verdicts       map[record.NormalRef]recovery.Verdict
	firstReturn    bool // Ledger.Settled, and the Machine knows the order of its launches
}

func newWorld(t testing.TB) *world { return newWorldLoss(t, vfs.Lose) }

// newWorldLoss selects the simulator's loss mode; Keep retains an unsynced
// partial frame across the crash, as a torn tail needs.
func newWorldLoss(t testing.TB, loss vfs.LossMode) *world {
	t.Helper()
	a := record.NormalAuthority{Cluster: uid(1), Registry: uid(2), RegistryRevision: 1, RecoveryGeneration: uid(3), Closure: uid(4), ManifestVersion: 1,
		Admitted:     []record.UUID{nodeA, nodeB, nodeC, nodeO},
		Volumes:      []record.NormalVolume{{Volume: uid(0x11), Generation: uid(0x22), Configuration: uid(0x33), Epoch: 7, Replicas: []record.UUID{nodeA, nodeB, nodeC}}},
		Sequencer:    record.Launch{Node: nodeA, Incarnation: uid(0x45)},
		OwnerPartner: record.Launch{Node: nodeB, Incarnation: uid(0x67)},
		FenceLineage: []record.Hash{sha256.Sum256([]byte("positive fence lineage"))}}
	w := &world{t: t, ctx: t.Context(), authority: a, aNext: 1, oNext: 1, aFrames: map[record.NormalRef][]byte{}, verdicts: map[record.NormalRef]recovery.Verdict{}}
	var err error
	if w.hash, err = record.NormalAuthorityHash(a); err != nil {
		t.Fatal(err)
	}
	if w.authorityBytes, err = record.EncodeNormalAuthority(a); err != nil {
		t.Fatal(err)
	}
	w.stream = record.OriginStream{Cluster: a.Cluster, Volume: uid(0x11), Generation: uid(0x22), Configuration: uid(0x33), Epoch: 7, Origin: nodeO, Journal: uid(0xab)}
	w.aStream = w.stream
	w.aStream.Origin, w.aStream.Journal = nodeA, uid(0xb0)
	w.launches = []record.Launch{{Node: nodeO, Incarnation: uid(0xc0)}}
	if w.disk, err = vfs.NewSimulator(vfs.Config{DataLoss: loss, NamespaceLoss: loss}); err != nil {
		t.Fatal(err)
	}
	w.back = &shortBackend{Backend: w.disk}
	mkdirAll(t, w.disk, segment.OriginDirectory(w.stream))
	w.open()
	if w.auth, err = authz.New(a.Sequencer); err != nil {
		t.Fatal(err)
	}
	if err := w.auth.Install(a); err != nil {
		t.Fatal(err)
	}
	if err := w.auth.ExpectIncarnation(w.current()); err != nil {
		t.Fatal(err)
	}
	return w
}

func mkdirAll(t testing.TB, b segment.Backend, dir string) {
	t.Helper()
	at := "."
	for _, part := range strings.Split(dir, "/") {
		next := path.Join(at, part)
		if err := b.Mkdir(context.Background(), next, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
		if err := b.SyncDir(context.Background(), at); err != nil {
			t.Fatal(err)
		}
		at = next
	}
}

func sha(s string) record.Hash { return sha256.Sum256([]byte(s)) }

func (w *world) current() record.Launch { return w.launches[len(w.launches)-1] }

func (w *world) previous() record.Launch { return w.launches[len(w.launches)-2] }

func (w *world) open() {
	w.t.Helper()
	src, err := segment.OpenOriginSource(w.ctx, w.back, w.stream, segment.Limits{})
	if err != nil {
		w.t.Fatal(err)
	}
	w.src = src
}

// crash loses O's RAM and unsynced disk state and starts a fresh lifetime.
func (w *world) crash() record.Launch {
	w.disk.Crash()
	w.src = nil
	next := record.Launch{Node: nodeO, Incarnation: uid(byte(0xc0 + len(w.launches)))}
	w.launches = append(w.launches, next)
	return next
}

// oAppend syncs one frame of the current O lifetime; A then holds O's
// DURABLE assertion for it.
func (w *world) oAppend(op record.UUID, payload any) (record.NormalRef, error) {
	if w.src == nil {
		w.open()
	}
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: w.stream, Sequence: w.oNext, Operation: op, Creator: w.current(), Observed: record.Time{Seconds: 2}, Payload: payload})
	if err != nil {
		w.t.Fatalf("encode %T: %v", payload, err)
	}
	ref, err := w.src.Append(w.ctx, raw)
	if err != nil {
		return ref, err
	}
	w.oNext = ref.Sequence + 1
	w.durable = append(w.durable, segment.DurableAssertion{Stream: w.stream, Through: ref.Sequence})
	return ref, nil
}

func (w *world) aFrame(op record.UUID, payload any) record.NormalRef {
	w.t.Helper()
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: w.aStream, Sequence: w.aNext, Operation: op, Creator: w.authority.Sequencer, Observed: record.Time{Seconds: 1}, Payload: payload})
	if err != nil {
		w.t.Fatalf("encode A %T: %v", payload, err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		w.t.Fatal(err)
	}
	w.aNext++
	w.aFrames[ref] = raw
	return ref
}

func (w *world) slot(serial uint64) record.OrderedSlot {
	return record.OrderedSlot{Authority: w.hash, Sequencer: w.authority.Sequencer, Serial: serial}
}

// accept emits M=A's acceptance to the current O lifetime.
func (w *world) accept(c *claim, phase uint8, target record.NormalRef, through uint64) record.NormalRef {
	p := record.MemoryAcceptance{Grant: c.grantRef, Slot: c.grant.Slot, Origin: w.stream, Recipient: w.authority.Sequencer, Phase: phase, Target: target, DurableThrough: through, Dependencies: []record.NormalRef{target}}
	ref := w.aFrame(c.op, p)
	w.accepted = append(w.accepted, acceptance{ref: ref, payload: p, to: w.current()})
	return ref
}

// ledger is A's continuous ledger view of one old O lifetime.
func (w *world) ledger(old record.Launch) recovery.Ledger {
	l := recovery.Ledger{Authority: w.authority, Old: old, Continuous: true, Settled: w.firstReturn}
	l.RetainedFrames = make(map[record.NormalRef][]byte)
	for _, a := range w.accepted {
		l.Assertions = append(l.Assertions, segment.AcceptanceAssertion(a.payload))
	}
	l.Assertions = append(l.Assertions, w.durable...)
	mine := map[record.NormalRef]bool{}
	for _, c := range w.claims {
		l.IssuedThrough = max(l.IssuedThrough, c.grant.Slot.Serial)
		if c.launch != old {
			l.Earlier = append(l.Earlier, c.grantRef)
			continue
		}
		mine[c.grantRef] = true
		g := recovery.LedgerGrant{Ref: c.grantRef, Origin: w.stream, Selected: fact(c.selection != nil), ResultProtected: fact(c.resultAccept != nil), Published: fact(c.published)}
		if c.choiceSeen {
			g.Choice = c.choice
		}
		l.Grants = append(l.Grants, g)
	}
	for _, a := range w.accepted {
		if a.to == old && mine[a.payload.Grant] {
			l.Retained = append(l.Retained, a.ref)
			l.RetainedFrames[a.ref] = w.aFrames[a.ref]
		}
	}
	return l
}

func fact(b bool) recovery.Fact {
	if b {
		return recovery.Yes
	}
	return recovery.No
}

// oFrames reads O's verified stream read-only.
func (w *world) oFrames() []recovery.Frame {
	w.t.Helper()
	s, err := recovery.ScanStream(w.ctx, w.disk, w.stream, segment.OriginLimits{})
	if err != nil {
		w.t.Fatal(err)
	}
	return s.Frames
}

// verifyGraph runs the codec's graph verifier over every frame of A and O
// with the installed authority as explicit input: the seal rules, the
// successor DECLINE rule, and one choice and one result per grant. Void seals
// are left out.
func (w *world) verifyGraph() error {
	frames := map[record.NormalRef][]byte{}
	for ref, raw := range w.aFrames {
		frames[ref] = raw
	}
	for _, f := range w.oFrames() {
		frames[f.Ref] = f.Raw
	}
	dropVoidSeals(frames)
	var nodes []record.RecoveryNode
	for ref, raw := range frames {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			return err
		}
		nodes = append(nodes, record.RecoveryNode{Frame: ref, Dependencies: dependencies(r.Payload)})
	}
	slices.SortFunc(nodes, func(a, b record.RecoveryNode) int { return compareRef(a.Frame, b.Frame) })
	rec := record.NormalRecovery{Authority: w.authority, IssuedThrough: uint64(len(w.claims)), Graph: nodes}
	return record.VerifyNormalGraphAuthorities(rec, frames, [][]byte{w.authorityBytes})
}

// dropVoidSeals removes seals whose report refs never came to exist: such a
// seal is void evidence (Takeover.md, "A seal whose report refs never come
// to exist is void") and is not part of a verifiable graph.
func dropVoidSeals(frames map[record.NormalRef][]byte) {
	for ref, raw := range frames {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			continue
		}
		if p, ok := r.Payload.(record.LifetimeSeal); ok {
			for _, report := range p.Reports {
				if _, present := frames[report]; !present {
					delete(frames, ref)
					break
				}
			}
		}
	}
}

// dependencies lists every NormalRef a payload names, plus a fragment's
// enclosed grant, in canonical order (the codec's typed-dependency rule).
func dependencies(payload any) []record.NormalRef {
	var refs []record.NormalRef
	var walk func(reflect.Value)
	walk = func(v reflect.Value) {
		switch {
		case v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case v.Type() == reflect.TypeFor[record.NormalRef]():
			refs = append(refs, v.Interface().(record.NormalRef))
		case v.Kind() == reflect.Struct:
			for i := range v.NumField() {
				walk(v.Field(i))
			}
		case v.Kind() == reflect.Slice && v.Type().Elem().Kind() != reflect.Uint8:
			for i := range v.Len() {
				walk(v.Index(i))
			}
		}
	}
	walk(reflect.ValueOf(payload))
	if p, ok := payload.(record.OriginFragment); ok {
		if ref, err := record.NormalReference(p.GrantBytes); err == nil {
			refs = append(refs, ref)
		}
	}
	slices.SortFunc(refs, compareRef)
	return slices.Compact(refs)
}

// compareRef is the canonical NormalRef set order: field by field, as the
// fixed-width big-endian wire encoding orders them.
func compareRef(a, b record.NormalRef) int {
	sa, sb := a.Stream, b.Stream
	return cmp.Or(bytes.Compare(sa.Cluster[:], sb.Cluster[:]), bytes.Compare(sa.Volume[:], sb.Volume[:]), bytes.Compare(sa.Generation[:], sb.Generation[:]),
		bytes.Compare(sa.Configuration[:], sb.Configuration[:]), cmp.Compare(sa.Epoch, sb.Epoch), bytes.Compare(sa.Origin[:], sb.Origin[:]),
		bytes.Compare(sa.Journal[:], sb.Journal[:]), cmp.Compare(a.Sequence, b.Sequence), bytes.Compare(a.Creator.Node[:], b.Creator.Node[:]),
		bytes.Compare(a.Creator.Incarnation[:], b.Creator.Incarnation[:]), cmp.Compare(a.Kind, b.Kind), bytes.Compare(a.SHA256[:], b.SHA256[:]))
}

// shortBackend tears the next write in half when armed, as a crash during
// an append would.
type shortBackend struct {
	segment.Backend
	armed bool
}

type shortFile struct {
	vfs.File
	b *shortBackend
}

func (b *shortBackend) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	f, err := b.Backend.Open(ctx, name, flags, mode)
	if err != nil {
		return nil, err
	}
	return &shortFile{File: f, b: b}, nil
}

func (f *shortFile) WriteAt(ctx context.Context, data []byte, offset int64) (int, error) {
	if f.b.armed {
		f.b.armed = false
		n, err := f.File.WriteAt(ctx, data[:len(data)/2], offset)
		return n, errors.Join(errors.New("injected torn write"), err)
	}
	return f.File.WriteAt(ctx, data, offset)
}

// Stat keeps the descriptor metadata the origin source requires.
func (f *shortFile) Stat(ctx context.Context) (vfs.Info, error) {
	return f.File.(vfs.Statter).Stat(ctx)
}
