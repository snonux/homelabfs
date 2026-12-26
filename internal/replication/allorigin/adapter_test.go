package allorigin_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/allorigin"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

func uid(n byte) fsapi.UUID {
	var id fsapi.UUID
	id[6], id[8], id[15] = 0x40, 0x80, n
	return id
}

var (
	volume   = uid(1)
	view     = uid(41)
	file     = fsapi.ObjectID{Home: volume, Allocation: uid(3)}
	launchA  = record.Launch{Node: uid(20), Incarnation: uid(30)}
	launchB  = record.Launch{Node: uid(21), Incarnation: uid(31)}
	launchO1 = record.Launch{Node: uid(23), Incarnation: uid(33)}
	reader   = fsapi.Cred{UID: 1000, GID: 1000, Groups: []uint32{1002, 1000, 1002}}
)

func authority() record.NormalAuthority {
	return record.NormalAuthority{Cluster: uid(10), Registry: uid(11), RegistryRevision: 1, RecoveryGeneration: uid(12), Closure: uid(13), ManifestVersion: 1,
		Admitted:  []fsapi.UUID{launchA.Node, launchB.Node, uid(22), launchO1.Node},
		Volumes:   []record.NormalVolume{{Volume: volume, Generation: uid(4), Configuration: uid(5), Epoch: 1, Replicas: []fsapi.UUID{launchA.Node, launchB.Node, uid(22)}}},
		Sequencer: launchA, OwnerPartner: launchB, FenceLineage: []record.Hash{sha256.Sum256([]byte("test exclusion"))}}
}

// fakeOrigin records what the adapter routes to the origin state machine.
type fakeOrigin struct {
	submitted []record.Request
	grants    [][]byte
}

func (o *fakeOrigin) Submit(_ context.Context, req record.Request) (origin.Status, error) {
	o.submitted = append(o.submitted, req)
	return origin.Status{State: origin.Submitted}, nil
}

func (o *fakeOrigin) HandleGrant(_ context.Context, frame []byte) error {
	o.grants = append(o.grants, frame)
	return nil
}

// fakeReads stands in for A's sequencer.ReadServer. answer fills the reply
// payload; by default it answers at the cut with serial `serial`.
type fakeReads struct {
	requests []record.NormalControl
	serial   uint64
	answer   func(q record.ReadRequest, p *record.ReadReply)
	err      error
}

func cut(serial uint64) record.SelectedRef {
	hash, _ := record.NormalAuthorityHash(authority())
	return record.SelectedRef{Slot: record.OrderedSlot{Authority: hash, Sequencer: launchA, Serial: serial},
		Certificate: record.NormalRef{Kind: record.NormalSelectionKind, Creator: launchA, Sequence: serial, SHA256: sha256.Sum256([]byte{byte(serial)}),
			Stream: record.OriginStream{Cluster: uid(10), Volume: volume, Generation: uid(4), Configuration: uid(5), Epoch: 1, Origin: launchA.Node, Journal: uid(50)}}}
}

func (r *fakeReads) Serve(_ context.Context, request record.NormalControl) (record.NormalControl, error) {
	r.requests = append(r.requests, request)
	if r.err != nil {
		return record.NormalControl{}, r.err
	}
	q := request.Payload.(record.ReadRequest)
	if r.serial == 0 {
		r.serial = 1
	}
	p := record.ReadReply{Read: q.Read, Cut: cut(r.serial), Generation: r.serial}
	if r.answer != nil {
		r.answer(q, &p)
	}
	h := request.Header
	return record.NormalControl{Header: record.ControlHeader{Authority: h.Authority, Closure: h.Closure, Sender: h.Receiver, Receiver: h.Sender, Session: h.Session}, Payload: p}, nil
}

type harness struct {
	origin *fakeOrigin
	reads  *fakeReads
	next   byte
}

func (h *harness) config() allorigin.Config {
	return allorigin.Config{Enabled: true, Authority: authority(), Launch: launchO1, Session: uid(81), Volume: volume, Generation: uid(4), View: view,
		Origin: h.origin, Reads: h.reads, NewID: func() record.UUID { h.next++; return uid(100 + h.next) }}
}

func newAdapter(t *testing.T) (*allorigin.Adapter, *harness) {
	t.Helper()
	h := &harness{origin: &fakeOrigin{}, reads: &fakeReads{}}
	a, err := allorigin.New(h.config())
	if err != nil {
		t.Fatal(err)
	}
	return a, h
}

func TestAdapterIsOffByDefault(t *testing.T) {
	if _, err := allorigin.New(allorigin.Config{}); !errors.Is(err, allorigin.ErrDisabled) {
		t.Fatalf("zero config: %v", err)
	}
	h := &harness{origin: &fakeOrigin{}, reads: &fakeReads{}}
	c := h.config()
	c.Enabled = false
	if _, err := allorigin.New(c); !errors.Is(err, allorigin.ErrDisabled) {
		t.Fatalf("complete config without Enabled: %v", err)
	}
}

// G-08: the first adapter supports empty mounted domains only.
func TestAdapterRefusesMountedDomains(t *testing.T) {
	h := &harness{origin: &fakeOrigin{}, reads: &fakeReads{}}
	c := h.config()
	c.Domains = []logicalview.Domain{{ID: uid(60), Session: uid(61)}}
	if _, err := allorigin.New(c); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("mounted domain admitted: %v", err)
	}
}

func TestAdapterRefusesIncompleteConfig(t *testing.T) {
	cases := map[string]func(*allorigin.Config){
		"no origin":        func(c *allorigin.Config) { c.Origin = nil },
		"no reads":         func(c *allorigin.Config) { c.Reads = nil },
		"no ids":           func(c *allorigin.Config) { c.NewID = nil },
		"no volume":        func(c *allorigin.Config) { c.Volume = fsapi.UUID{} },
		"no generation":    func(c *allorigin.Config) { c.Generation = fsapi.UUID{} },
		"no view":          func(c *allorigin.Config) { c.View = fsapi.UUID{} },
		"no session":       func(c *allorigin.Config) { c.Session = fsapi.UUID{} },
		"volume outside":   func(c *allorigin.Config) { c.Volume = uid(99) },
		"not admitted":     func(c *allorigin.Config) { c.Launch = record.Launch{Node: uid(98), Incarnation: uid(97)} },
		"bad authority":    func(c *allorigin.Config) { c.Authority.Admitted = nil },
		"no incarnation":   func(c *allorigin.Config) { c.Launch.Incarnation = fsapi.UUID{} },
		"zero authority":   func(c *allorigin.Config) { c.Authority = record.NormalAuthority{} },
		"no launch at all": func(c *allorigin.Config) { c.Launch = record.Launch{} },
	}
	for name, mutate := range cases {
		h := &harness{origin: &fakeOrigin{}, reads: &fakeReads{}}
		c := h.config()
		mutate(&c)
		if a, err := allorigin.New(c); err == nil || a != nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func internalRequest() record.Request {
	return record.Request{Operation: uid(70), Document: record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, NamespaceVolume: volume, View: view}}}
}

func TestSubmitRoutesAdmittedCommandToOrigin(t *testing.T) {
	a, h := newAdapter(t)
	st, err := a.Submit(t.Context(), internalRequest())
	if err != nil || st.State != origin.Submitted {
		t.Fatalf("submit: %v %+v", err, st)
	}
	if len(h.origin.submitted) != 1 || h.origin.submitted[0].Operation != uid(70) {
		t.Fatalf("origin saw %+v", h.origin.submitted)
	}
	if len(h.reads.requests) != 0 {
		t.Fatal("a command reached the read server")
	}
}

// G-07: the non-owner role verifies and journals A's grant through the
// origin state machine; it never applies application state itself.
func TestHandleGrantRoutesToOrigin(t *testing.T) {
	a, h := newAdapter(t)
	if err := a.HandleGrant(t.Context(), []byte("grant")); err != nil {
		t.Fatal(err)
	}
	if len(h.origin.grants) != 1 || string(h.origin.grants[0]) != "grant" {
		t.Fatalf("origin saw %q", h.origin.grants)
	}
}

func TestAdapterHoldsNoApplicationState(t *testing.T) {
	if p := applicationState(reflect.TypeOf(allorigin.Adapter{}), map[reflect.Type]bool{}); p != "" {
		t.Fatalf("adapter holds application state: %s", p)
	}
	// The walk itself must see a Service nested inside a struct field.
	type nested struct {
		Inner struct{ S []*fsservice.Service }
	}
	if applicationState(reflect.TypeOf(nested{}), map[reflect.Type]bool{}) == "" {
		t.Fatal("the walk misses a nested fsservice.Service")
	}
}

// applicationState walks t's fields, elements and keys (Config included) and
// returns the path to the first type from fsservice, apply or storage.
func applicationState(t reflect.Type, seen map[reflect.Type]bool) string {
	if seen[t] {
		return ""
	}
	seen[t] = true
	if p := t.PkgPath(); strings.HasSuffix(p, "/internal/fsservice") || strings.HasSuffix(p, "/internal/apply") || strings.HasSuffix(p, "/internal/storage") {
		return t.String()
	}
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Chan:
		return applicationState(t.Elem(), seen)
	case reflect.Map:
		if p := applicationState(t.Key(), seen); p != "" {
			return p
		}
		return applicationState(t.Elem(), seen)
	case reflect.Struct:
		for i := range t.NumField() {
			if p := applicationState(t.Field(i).Type, seen); p != "" {
				return t.Field(i).Name + "." + p
			}
		}
	}
	return ""
}

// G-09: public (application) request documents are refused Unsupported.
func TestSubmitRefusesPublicDocument(t *testing.T) {
	a, h := newAdapter(t)
	req := record.Request{Operation: uid(70), Document: record.RequestDocument{Class: 1, Original: &record.OriginalRequest{Version: 1}}}
	if _, err := a.Submit(t.Context(), req); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("public document: %v", err)
	}
	if len(h.origin.submitted) != 0 {
		t.Fatal("public document reached the origin")
	}
}

func TestSubmitFailsClosedOnUnknownDocument(t *testing.T) {
	a, h := newAdapter(t)
	for _, doc := range []record.RequestDocument{{}, {Class: 2}, {Class: 3, Internal: &record.InternalRequest{}}, {Class: 1}, {Class: 255},
		{Class: 2, Internal: &record.InternalRequest{Version: 1, NamespaceVolume: volume, View: view}, Original: &record.OriginalRequest{Version: 1}}} {
		if _, err := a.Submit(t.Context(), record.Request{Operation: uid(70), Document: doc}); err == nil {
			t.Errorf("class %d accepted", doc.Class)
		}
	}
	if len(h.origin.submitted) != 0 {
		t.Fatal("an unknown document reached the origin")
	}
}

// G-09: application writes have no grant representation yet.
func TestDispatchRefusesApplicationWrites(t *testing.T) {
	a, h := newAdapter(t)
	for _, op := range []fsapi.Operation{fsapi.Create, fsapi.Write, fsapi.Truncate, fsapi.RenameOp, fsapi.LinkOp, fsapi.Unlink,
		fsapi.Mkdir, fsapi.Rmdir, fsapi.SymlinkOp, fsapi.Setattr} {
		if _, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: op, Mount: volume, Object: file}); !errors.Is(err, fsapi.Unsupported) {
			t.Errorf("op %d: %v", op, err)
		}
	}
	if len(h.reads.requests) != 0 || len(h.origin.submitted) != 0 {
		t.Fatal("a write was routed")
	}
}

func TestDispatchFailsClosedOnUnknownOperations(t *testing.T) {
	a, h := newAdapter(t)
	for _, op := range []fsapi.Operation{0, fsapi.Open, fsapi.Statfs, fsapi.Sync, fsapi.Release, fsapi.Forget, fsapi.TryLock, fsapi.GetLock,
		fsapi.Unlock, fsapi.WaitLock, fsapi.CancelLock, fsapi.ProcessExit, fsapi.SessionExit, fsapi.DescriptorClose, fsapi.Reap, 200} {
		if _, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: op, Mount: volume, Object: file}); !errors.Is(err, fsapi.Unsupported) {
			t.Errorf("op %d: %v", op, err)
		}
	}
	if len(h.reads.requests) != 0 {
		t.Fatal("an unknown operation was routed")
	}
}

func meta() *record.Metadata {
	return &record.Metadata{Revision: 3, Type: uint8(fsapi.Regular), UID: 1000, GID: 1000, Mode: 0o644, Size: 5, Nlink: 1, Mtime: fsapi.Timestamp{Seconds: 9}}
}

func directoryData(kinds ...byte) []byte {
	gen := uid(79)
	return append(gen[:], kinds...)
}

func dirMeta() *record.Metadata {
	return &record.Metadata{Revision: 3, Type: uint8(fsapi.Directory), UID: 1000, GID: 1000, Mode: 0o755, Nlink: 2}
}

func TestLookupIsServedThroughReadServer(t *testing.T) {
	a, h := newAdapter(t)
	h.reads.answer = func(q record.ReadRequest, p *record.ReadReply) { p.Object, p.Attr = &file, meta() }
	r, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: fsapi.Lookup, Mount: volume, Parent: file, Name: "x"})
	if err != nil {
		t.Fatal(err)
	}
	want := fsapi.Attr{Object: file, Kind: fsapi.Regular, UID: 1000, GID: 1000, Mode: 0o644, Size: 5, Nlink: 1, Revision: 3, Mtime: fsapi.Timestamp{Seconds: 9}}
	if r.Attr == nil || *r.Attr != want {
		t.Fatalf("attr %+v", r.Attr)
	}
	req := h.reads.requests[0]
	q := req.Payload.(record.ReadRequest)
	hash, _ := record.NormalAuthorityHash(authority())
	wantHeader := record.ControlHeader{Authority: hash, Closure: uid(13), Sender: launchO1, Receiver: launchA, Session: uid(81)}
	switch {
	case req.Header != wantHeader:
		t.Fatalf("header %+v", req.Header)
	case q.Kind != 1 || q.Volume != volume || q.View != view || q.Object != file || q.Name == nil || *q.Name != "x" || q.AtLeast != nil:
		t.Fatalf("request %+v", q)
	case !slices.Equal(q.Credentials.Groups, []uint32{1000, 1002}) || q.Credentials.UID != 1000:
		t.Fatalf("credentials %+v", q.Credentials)
	}
	if _, err := record.EncodeControl(req); err != nil {
		t.Fatalf("request does not encode: %v", err)
	}
}

func TestReadKindsAreServedThroughReadServer(t *testing.T) {
	a, h := newAdapter(t)
	h.reads.answer = func(q record.ReadRequest, p *record.ReadReply) {
		switch q.Kind {
		case 2:
			p.Attr = meta()
		case 3:
			p.Data = directoryData(1)
			p.Attr, p.Entries, p.EOF = dirMeta(), []record.ReadEntry{{Name: "a", Object: file, EntryRevision: 2, Cookie: record.DirectoryPageFlag + 1}}, true
		case 4:
			p.Data, p.EOF = []byte("he"), false
		case 6:
			p.Data = []byte("target")
		}
	}
	ctx := t.Context()
	if r, err := a.Dispatch(ctx, reader, fsapi.Command{Operation: fsapi.Getattr, Mount: volume, Object: file}); err != nil || r.Attr.Object != file || r.Attr.Size != 5 {
		t.Fatalf("getattr %+v %v", r, err)
	}
	if r, err := a.Dispatch(ctx, reader, fsapi.Command{Operation: fsapi.Readdir, Mount: volume, Object: file, Limit: 1}); err != nil || len(r.Entries) != 1 || r.Entries[0] != (fsapi.DirEntry{Name: "a", Object: file, Revision: 2, Kind: fsapi.Regular}) || r.DirectoryRevision != 3 || r.Generation != uid(79) {
		t.Fatalf("readdir %+v %v", r, err)
	}
	if r, err := a.Dispatch(ctx, reader, fsapi.Command{Operation: fsapi.Read, Mount: volume, Object: file, Offset: 3, Size: 2}); err != nil || string(r.Data) != "he" || r.Count != 2 {
		t.Fatalf("read %+v %v", r, err)
	}
	if r, err := a.Dispatch(ctx, reader, fsapi.Command{Operation: fsapi.Readlink, Mount: volume, Object: file}); err != nil || string(r.Data) != "target" {
		t.Fatalf("readlink %+v %v", r, err)
	}
	var kinds []uint16
	for _, req := range h.reads.requests {
		kinds = append(kinds, req.Payload.(record.ReadRequest).Kind)
	}
	if !slices.Equal(kinds, []uint16{2, 3, 4, 6}) {
		t.Fatalf("kinds %v", kinds)
	}
	if q := h.reads.requests[2].Payload.(record.ReadRequest); q.Offset != 3 || q.Length != 2 {
		t.Fatalf("read range %+v", q)
	}
}

func TestReadReplyCodeIsTheError(t *testing.T) {
	a, h := newAdapter(t)
	h.reads.answer = func(_ record.ReadRequest, p *record.ReadReply) { p.Code = uint16(fsapi.NotFound) }
	if _, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: fsapi.Getattr, Mount: volume, Object: file}); !errors.Is(err, fsapi.NotFound) {
		t.Fatalf("code: %v", err)
	}
}

// A later read must not be answered from a cut older than one this adapter
// already observed.
func TestReadsCarryTheNewestObservedCut(t *testing.T) {
	a, h := newAdapter(t)
	h.reads.answer = func(_ record.ReadRequest, p *record.ReadReply) { p.Attr = meta() }
	get := fsapi.Command{Operation: fsapi.Getattr, Mount: volume, Object: file}
	h.reads.serial = 4
	if _, err := a.Dispatch(t.Context(), reader, get); err != nil {
		t.Fatal(err)
	}
	h.reads.serial = 3 // A answers older than the adapter already saw
	if _, err := a.Dispatch(t.Context(), reader, get); err == nil {
		t.Fatal("an older cut was accepted")
	}
	if q := h.reads.requests[1].Payload.(record.ReadRequest); q.AtLeast == nil || *q.AtLeast != cut(4) {
		t.Fatalf("AtLeast %+v", q.AtLeast)
	}
	h.reads.serial = 5
	if _, err := a.Dispatch(t.Context(), reader, get); err != nil {
		t.Fatal(err)
	}
	if q := h.reads.requests[2].Payload.(record.ReadRequest); *q.AtLeast != cut(4) {
		t.Fatalf("AtLeast after a refused reply %+v", q.AtLeast)
	}
	if _, err := a.Dispatch(t.Context(), reader, get); err != nil {
		t.Fatal(err)
	}
	if q := h.reads.requests[3].Payload.(record.ReadRequest); *q.AtLeast != cut(5) {
		t.Fatalf("AtLeast after a newer reply %+v", q.AtLeast)
	}
}

func TestReadRefusesUnboundReply(t *testing.T) {
	a, h := newAdapter(t)
	h.reads.answer = func(_ record.ReadRequest, p *record.ReadReply) { p.Read, p.Attr = uid(77), meta() }
	if _, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: fsapi.Getattr, Mount: volume, Object: file}); err == nil {
		t.Fatal("reply for another read accepted")
	}
	h.reads.answer = func(_ record.ReadRequest, p *record.ReadReply) { p.Code = 15 } // the wire bound
	if _, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: fsapi.Getattr, Mount: volume, Object: file}); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("highest code: %v", err)
	}
}

func TestReadServerErrorIsReturned(t *testing.T) {
	a, h := newAdapter(t)
	h.reads.err = errors.New("read behind")
	if _, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: fsapi.Getattr, Mount: volume, Object: file}); !errors.Is(err, h.reads.err) {
		t.Fatalf("err %v", err)
	}
}

func TestReadsFailClosedOutsideTheFirstCut(t *testing.T) {
	a, h := newAdapter(t)
	cases := map[string]fsapi.Command{
		"other mount":      {Operation: fsapi.Getattr, Mount: uid(99), Object: file},
		"handle read":      {Operation: fsapi.Read, Mount: volume, Object: file, Handle: 1, Size: 1},
		"generation read":  {Operation: fsapi.Read, Mount: volume, Object: file, Generation: uid(5), Size: 1},
		"negative offset":  {Operation: fsapi.Read, Mount: volume, Object: file, Offset: -1, Size: 1},
		"oversized read":   {Operation: fsapi.Read, Mount: volume, Object: file, Size: 1<<20 + 1},
		"negative size":    {Operation: fsapi.Read, Mount: volume, Object: file, Size: -1},
		"continued readir": {Operation: fsapi.Readdir, Mount: volume, Object: file, After: "a"},
		"resumed readdir":  {Operation: fsapi.Readdir, Mount: volume, Object: file, DirectoryRevision: 2, Generation: uid(5)},
		"revision readdir": {Operation: fsapi.Readdir, Mount: volume, Object: file, DirectoryRevision: 2},
		"negative limit":   {Operation: fsapi.Readdir, Mount: volume, Object: file, Limit: -1},
		"required cut":     {Operation: fsapi.Getattr, Mount: volume, Object: file, Required: fsapi.Position{Volume: volume, Epoch: 1}},
	}
	for name, c := range cases {
		if _, err := a.Dispatch(t.Context(), reader, c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(h.reads.requests) != 0 {
		t.Fatalf("%d refused reads were routed", len(h.reads.requests))
	}
}

// A page that is not EOF is continued; a page that does not advance is refused.
func TestReaddirContinuesAndRefusesAStuckPage(t *testing.T) {
	a, h := newAdapter(t)
	h.reads.answer = func(q record.ReadRequest, p *record.ReadReply) {
		p.Attr = dirMeta()
		p.Data = directoryData(1)
		if q.Cookie == record.DirectoryPageFlag {
			p.Entries = []record.ReadEntry{{Name: "a", Object: file, EntryRevision: 2, Cookie: record.DirectoryPageFlag + 1}}
			return
		}
		p.Entries, p.EOF = []record.ReadEntry{{Name: "b", Object: file, EntryRevision: 2, Cookie: record.DirectoryPageFlag + 2}}, true
	}
	r, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: fsapi.Readdir, Mount: volume, Object: file, Limit: 2})
	if err != nil || len(r.Entries) != 2 || r.Entries[0].Name != "a" || r.Entries[1].Name != "b" {
		t.Fatalf("continued listing %+v %v", r, err)
	}
	h.reads.answer = func(_ record.ReadRequest, p *record.ReadReply) {
		p.Data = directoryData(1)
		p.Attr, p.Entries = dirMeta(), []record.ReadEntry{{Name: "a", Object: file, EntryRevision: 2, Cookie: record.DirectoryPageFlag + 1}}
	}
	if _, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: fsapi.Readdir, Mount: volume, Object: file, Limit: 2}); err == nil {
		t.Fatal("a page that does not advance was accepted")
	}
}

// On A itself reads are local; the adapter routes only non-owner reads.
func TestOwnerReadsAreNotRouted(t *testing.T) {
	h := &harness{origin: &fakeOrigin{}, reads: &fakeReads{}}
	c := h.config()
	c.Launch = launchA
	a, err := allorigin.New(c)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: fsapi.Getattr, Mount: volume, Object: file}); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("owner read: %v", err)
	}
	if len(h.reads.requests) != 0 {
		t.Fatal("owner read routed to the read server")
	}
}

// Replies may arrive out of order: an older reply that lands after a newer
// one never moves the adapter's newest seen cut backwards.
func TestSeenCutOnlyMovesForward(t *testing.T) {
	a, h := newAdapter(t)
	entered, release := make(chan struct{}), make(chan struct{})
	calls := 0
	h.reads.answer = func(_ record.ReadRequest, p *record.ReadReply) {
		calls++
		p.Attr = meta()
		if calls == 1 { // the first read stalls inside A and is answered at serial 3
			p.Cut, p.Generation = cut(3), 3
			close(entered)
			<-release
			return
		}
		p.Cut, p.Generation = cut(5), 5
	}
	get := fsapi.Command{Operation: fsapi.Getattr, Mount: volume, Object: file}
	done := make(chan error)
	go func() { _, err := a.Dispatch(t.Context(), reader, get); done <- err }()
	<-entered
	if _, err := a.Dispatch(t.Context(), reader, get); err != nil { // answered at serial 5 first
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil { // its own AtLeast was nil, so serial 3 answers it
		t.Fatal(err)
	}
	if _, err := a.Dispatch(t.Context(), reader, get); err != nil {
		t.Fatal(err)
	}
	if q := h.reads.requests[2].Payload.(record.ReadRequest); q.AtLeast == nil || *q.AtLeast != cut(5) {
		t.Fatalf("AtLeast after a late older reply %+v", q.AtLeast)
	}
}

// A directory of 1025 names is two of A's pages. Limit 1024 returns the first
// page; the continuation at the same revision returns the last name.
func TestReaddirWalksPastOnePageOfA(t *testing.T) {
	a, h := newAdapter(t)
	h.reads.answer = func(q record.ReadRequest, p *record.ReadReply) {
		p.Attr = dirMeta()
		start := int(q.Cookie &^ record.DirectoryPageFlag)
		for i := start; i < 1025 && len(p.Entries) < 1024; i++ {
			p.Entries = append(p.Entries, record.ReadEntry{Name: fmt.Sprintf("e%04d", i), Object: file, EntryRevision: 1, Cookie: record.DirectoryPageFlag + uint64(i+1)})
		}
		p.Data = directoryData(slices.Repeat([]byte{1}, len(p.Entries))...)
		p.EOF = start+len(p.Entries) == 1025
	}
	first, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: fsapi.Readdir, Mount: volume, Object: file, Limit: 1024})
	if err != nil || len(first.Entries) != 1024 || first.Entries[0].Name != "e0000" || first.Entries[1023].Name != "e1023" {
		t.Fatalf("first page %+v %v", first.Entries, err)
	}
	next, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: fsapi.Readdir, Mount: volume, Object: file, After: "e1023", DirectoryRevision: first.DirectoryRevision, Generation: first.Generation, Limit: 1024})
	if err != nil || len(next.Entries) != 1 || next.Entries[0].Name != "e1024" || next.Entries[0].Kind != fsapi.Regular || next.Entries[0].Revision == 0 {
		t.Fatalf("page past 1024 %+v %v", next, err)
	}
}

func TestReaddirRefusesAnEntryWithoutKind(t *testing.T) {
	a, h := newAdapter(t)
	h.reads.answer = func(_ record.ReadRequest, p *record.ReadReply) {
		p.Data = directoryData()
		p.Attr, p.Entries, p.EOF = dirMeta(), []record.ReadEntry{{Name: "a", Object: file, EntryRevision: 1, Cookie: record.DirectoryPageFlag + 1}}, true
	}
	if _, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: fsapi.Readdir, Mount: volume, Object: file, Limit: 1}); err == nil {
		t.Fatal("an entry without kind was accepted")
	}
}

// An old server refuses nonzero cookies. No partial result may escape,
// even if a refusal comes after the first page.
func TestReaddirRefusesPartialListing(t *testing.T) {
	a, h := newAdapter(t)
	h.reads.answer = func(q record.ReadRequest, p *record.ReadReply) {
		if q.Cookie != record.DirectoryPageFlag {
			p.Code = uint16(fsapi.Unsupported)
			return
		}
		p.Attr, p.Data = dirMeta(), directoryData(1)
		p.Entries = []record.ReadEntry{{Name: "a", Object: file, EntryRevision: 2, Cookie: q.Cookie + 1}}
	}
	got, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: fsapi.Readdir, Mount: volume, Object: file, Limit: 2})
	if !errors.Is(err, fsapi.Unsupported) || len(got.Entries) != 0 || got.Attr != nil || len(h.reads.requests) != 2 {
		t.Fatalf("partial page: %+v, %v", got, err)
	}
}

func TestReaddirRefusesMoreThanOnePage(t *testing.T) {
	a, h := newAdapter(t)
	h.reads.answer = func(q record.ReadRequest, p *record.ReadReply) {
		p.Attr, p.Data, p.EOF = dirMeta(), directoryData(slices.Repeat([]byte{1}, 1025)...), true
		for i := range 1025 {
			p.Entries = append(p.Entries, record.ReadEntry{Name: fmt.Sprintf("e%04d", i), Object: file, EntryRevision: 1, Cookie: q.Cookie + uint64(i+1)})
		}
	}
	if _, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: fsapi.Readdir, Mount: volume, Object: file, Limit: 1024}); err == nil {
		t.Fatal("a reply with 1025 names was accepted")
	}
}

func TestReaddirStopsAtCancellationOrGenerationChange(t *testing.T) {
	for _, stop := range []bool{false, true} {
		a, h := newAdapter(t)
		ctx, cancel := context.WithCancel(t.Context())
		h.reads.answer = func(q record.ReadRequest, p *record.ReadReply) {
			p.Attr, p.Data = dirMeta(), directoryData(1)
			e := record.ReadEntry{Name: "a", Object: file, EntryRevision: 1, Cookie: q.Cookie + 1}
			if q.Cookie != record.DirectoryPageFlag {
				e.Name, p.EOF = "b", true
				p.Data[0] ^= 1
			} else if stop {
				cancel()
			}
			p.Entries = []record.ReadEntry{e}
		}
		got, err := a.Dispatch(ctx, reader, fsapi.Command{Operation: fsapi.Readdir, Mount: volume, Object: file, Limit: 2})
		cancel()
		want, calls := fsapi.Stale, 2
		if stop {
			want, calls = fsapi.Unavailable, 1
		}
		if !errors.Is(err, want) || len(got.Entries) != 0 || len(h.reads.requests) != calls {
			t.Fatalf("cancel %t: %+v, %v in %d calls", stop, got, err, len(h.reads.requests))
		}
	}
}

func TestShortReadCountsReturnedBytes(t *testing.T) {
	a, h := newAdapter(t)
	h.reads.answer = func(_ record.ReadRequest, p *record.ReadReply) { p.Data, p.EOF = []byte("he"), true }
	r, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: fsapi.Read, Mount: volume, Object: file, Size: 5})
	if err != nil || string(r.Data) != "he" || r.Count != 2 {
		t.Fatalf("short read %+v %v", r, err)
	}
}

// A reply code outside fsapi's Errno set fails closed as Unavailable, never
// as an unknown Errno.
func TestUnknownReplyCodeFailsClosed(t *testing.T) {
	a, h := newAdapter(t)
	for _, code := range []uint16{uint16(len(fsapi.Errnos())), 300} {
		h.reads.answer = func(_ record.ReadRequest, p *record.ReadReply) { p.Code = code }
		_, err := a.Dispatch(t.Context(), reader, fsapi.Command{Operation: fsapi.Getattr, Mount: volume, Object: file})
		if !errors.Is(err, fsapi.Unavailable) {
			t.Errorf("code %d: %v", code, err)
		}
	}
}
