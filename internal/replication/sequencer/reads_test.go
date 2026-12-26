package sequencer_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/storage"
)

const (
	readLookup uint16 = iota + 1
	readGetattr
	readReaddir
	readRead
	readAccess
	readReadlink
)

var stranger = record.Credentials{UID: 2000, GID: 2000}

func (f *fixture) readServer() *sequencer.ReadServer {
	f.t.Helper()
	unix, err := fsservice.NewUnixPermissions(uid(41))
	if err != nil {
		f.t.Fatal(err)
	}
	return f.readServerWith(f.planner, unix)
}

func (f *fixture) readServerWith(observer sequencer.Observer, policy fsservice.PermissionPolicy) *sequencer.ReadServer {
	f.t.Helper()
	s, err := sequencer.NewReadServer(sequencer.ReadConfig{Authority: f.authority, View: f.view, Observer: observer, PermissionView: uid(41), Permissions: policy, History: f.net})
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

// readRequest is a READ_REQUEST from the non-owner O1 to A.
func (f *fixture) readRequest(q record.ReadRequest) record.NormalControl {
	f.t.Helper()
	hash, err := record.NormalAuthorityHash(f.authority)
	if err != nil {
		f.t.Fatal(err)
	}
	q.Read, q.Volume, q.View = uid(80), volume, uid(41)
	if q.Credentials.UID == 0 && q.Credentials.GID == 0 && q.Credentials.Groups == nil { // zero value: default to the owner
		q.Credentials = record.Credentials{UID: owner.UID, GID: owner.GID, Groups: owner.Groups}
	}
	return record.NormalControl{Header: record.ControlHeader{Authority: hash, Closure: f.authority.Closure, Sender: launchO1, Receiver: launchA, Session: uid(81)}, Payload: q}
}

func serve(t *testing.T, s *sequencer.ReadServer, request record.NormalControl) record.ReadReply {
	t.Helper()
	reply, err := s.Serve(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if err := record.CheckReadReply(request, reply); err != nil {
		t.Fatalf("reply does not answer the request: %v", err)
	}
	if _, err := record.EncodeControl(reply); err != nil {
		t.Fatalf("reply does not encode: %v", err)
	}
	return reply.Payload.(record.ReadReply)
}

// published commits a symlink "l" and then "ab" into f; it returns the
// visible cut.
func (f *fixture) published() record.SelectedRef {
	f.t.Helper()
	f.submit(launchO1, 1, fsapi.Command{Operation: fsapi.SymlinkOp, Parent: root, Name: "l", Data: []byte("target")})
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)
	f.submit(launchO2, 2, fsapi.Command{Operation: fsapi.Write, Handle: f.appendHandle(), Data: []byte("ab")})
	f.step(sequencer.Granted)
	o := f.origin(launchO2)
	o.complete(true)
	return o.cut
}

// The baseline has no selected certificate, and READ_REPLY must name one, so
// A sends nothing rather than an unbound reply.
func TestReadServerBaselineHasNoCutToName(t *testing.T) {
	f := newFixture(t)
	_, err := f.readServer().Serve(t.Context(), f.readRequest(record.ReadRequest{Kind: readGetattr, Object: file}))
	if !errors.Is(err, sequencer.ErrNoPublishedCut) {
		t.Fatalf("baseline read: %v", err)
	}
}

// Each of the six kinds answers from the committed view at the visible cut,
// with the cut and its generation named and no handle left behind.
func TestReadServerAnswersSixKindsFromCommittedView(t *testing.T) {
	f := newFixture(t)
	cut := f.published()
	s := f.readServer()
	name := "f"
	lookup := serve(t, s, f.readRequest(record.ReadRequest{Kind: readLookup, Object: root, Name: &name, AtLeast: &cut}))
	if lookup.Code != 0 || *lookup.Object != file || lookup.Attr.Size != 2 || lookup.Cut != cut || lookup.Generation != cut.Slot.Serial {
		t.Fatalf("lookup %+v", lookup)
	}
	if attr := serve(t, s, f.readRequest(record.ReadRequest{Kind: readGetattr, Object: file})); attr.Code != 0 || attr.Attr.Size != 2 || attr.Attr.Type != 1 {
		t.Fatalf("getattr %+v", attr)
	}
	dir := serve(t, s, f.readRequest(record.ReadRequest{Kind: readReaddir, Object: root}))
	if dir.Code != 0 || len(dir.Entries) != 2 || dir.Entries[0].Name != "f" || dir.Entries[1].Name != "l" || dir.Entries[0].Cookie != 1 || dir.Entries[1].Cookie != 2 || !dir.EOF {
		t.Fatalf("readdir %+v", dir)
	}
	if dir.Attr != nil || len(dir.Data) != 0 {
		t.Fatal("ordinary READDIR returned extended fields")
	}
	dir = serve(t, s, f.readRequest(record.ReadRequest{Kind: readReaddir, Object: root, Cookie: record.DirectoryPageFlag}))
	if len(dir.Entries) != 2 || len(dir.Data) != 18 || dir.Attr == nil || dir.Attr.Type != uint8(fsapi.Directory) || dir.Data[16] != uint8(fsapi.Regular) || dir.Data[17] != uint8(fsapi.Symlink) || dir.Entries[0].EntryRevision == 0 {
		t.Fatalf("readdir kinds %+v attr %+v", dir.Entries, dir.Attr)
	}
	// More reads than the view has handle slots: none is retained.
	for range 10 {
		if r := serve(t, s, f.readRequest(record.ReadRequest{Kind: readRead, Object: file, Length: 64})); r.Code != 0 || string(r.Data) != "ab" || !r.EOF {
			t.Fatalf("read %+v", r)
		}
	}
	if r := serve(t, s, f.readRequest(record.ReadRequest{Kind: readRead, Object: file, Length: 1})); string(r.Data) != "a" || r.EOF {
		t.Fatalf("partial read %+v", r)
	}
	if r := serve(t, s, f.readRequest(record.ReadRequest{Kind: readAccess, Object: file, Mask: 6})); r.Code != 0 {
		t.Fatalf("owner access rw %+v", r)
	}
	link := f.lookupObject(s, "l")
	if r := serve(t, s, f.readRequest(record.ReadRequest{Kind: readReadlink, Object: link})); r.Code != 0 || string(r.Data) != "target" {
		t.Fatalf("readlink %+v", r)
	}
}

func (f *fixture) lookupObject(s *sequencer.ReadServer, name string) record.ObjectID {
	f.t.Helper()
	r := serve(f.t, s, f.readRequest(record.ReadRequest{Kind: readLookup, Object: root, Name: &name}))
	if r.Code != 0 || r.Attr.Type != 3 || string(r.Attr.SymlinkText) != "target" {
		f.t.Fatalf("lookup %s: %+v", name, r)
	}
	return *r.Object
}

// Filesystem refusals are answered with a code at the cut, never as data.
func TestReadServerAnswersRefusalsWithCode(t *testing.T) {
	f := newFixture(t)
	f.published()
	s := f.readServer()
	missing := "missing"
	cases := map[string]struct {
		q    record.ReadRequest
		want fsapi.Errno
	}{
		"stranger write access":       {record.ReadRequest{Kind: readAccess, Object: file, Mask: 2, Credentials: stranger}, fsapi.Permission},
		"missing name":                {record.ReadRequest{Kind: readLookup, Object: root, Name: &missing}, fsapi.NotFound},
		"readlink regular":            {record.ReadRequest{Kind: readReadlink, Object: file}, fsapi.Invalid},
		"readdir continuation":        {record.ReadRequest{Kind: readReaddir, Object: root, Cookie: 1}, fsapi.Unsupported},
		"readdir cookie past the end": {record.ReadRequest{Kind: readReaddir, Object: root, Cookie: record.DirectoryPageFlag | 3}, fsapi.Invalid},
		"read beyond int64":           {record.ReadRequest{Kind: readRead, Object: file, Offset: 1 << 63, Length: 1}, fsapi.Invalid},
	}
	for name, c := range cases {
		r := serve(t, s, f.readRequest(c.q))
		if r.Code != uint16(c.want) || r.Attr != nil || r.Data != nil || r.Entries != nil {
			t.Fatalf("%s: %+v, want code %d", name, r, c.want)
		}
	}
	if r := serve(t, s, f.readRequest(record.ReadRequest{Kind: readAccess, Object: file, Mask: 4, Credentials: stranger})); r.Code != 0 {
		t.Fatalf("stranger read access to a 0644 file: %+v", r)
	}
}

// Only a read behind its AtLeast gates: a refusal with a code, an unbound
// request or a baseline view leaves the server answering.
func TestReadServerOtherRefusalsDoNotGate(t *testing.T) {
	f := newFixture(t)
	s := f.readServer()
	if _, err := s.Serve(t.Context(), f.readRequest(record.ReadRequest{Kind: readGetattr, Object: file})); !errors.Is(err, sequencer.ErrNoPublishedCut) {
		t.Fatalf("baseline: %v", err)
	}
	cut := f.published()
	unbound := f.readRequest(record.ReadRequest{Kind: readGetattr, Object: file})
	unbound.Header.Receiver = launchB
	if _, err := s.Serve(t.Context(), unbound); err == nil {
		t.Fatal("unbound request answered")
	}
	missing := "missing"
	if r := serve(t, s, f.readRequest(record.ReadRequest{Kind: readLookup, Object: root, Name: &missing})); r.Code != uint16(fsapi.NotFound) {
		t.Fatalf("missing name: %+v", r)
	}
	if r := serve(t, s, f.readRequest(record.ReadRequest{Kind: readGetattr, Object: file, AtLeast: &cut})); r.Code != 0 || r.Cut != cut {
		t.Fatalf("read at its AtLeast: %+v", r)
	}
}

// A staged, granted candidate is invisible: the read answers the previous
// committed cut.
func TestReadServerNeverShowsStagedCandidate(t *testing.T) {
	f := newFixture(t)
	cut := f.published()
	f.submit(launchO1, 3, fsapi.Command{Operation: fsapi.Write, Handle: f.appendHandle(), Data: []byte("cd")})
	f.step(sequencer.Granted)
	f.origin(launchO1).stage()
	r := serve(t, f.readServer(), f.readRequest(record.ReadRequest{Kind: readGetattr, Object: file}))
	if r.Attr.Size != 2 || r.Cut != cut {
		t.Fatalf("read saw the candidate: %+v", r)
	}
}

// Requests not bound to this authority, closure, sequencer launch or an
// admitted non-owner sender, or to another volume or view, get no reply; each
// case is pinned to the check that refused it.
func TestReadServerRefusesUnboundRequests(t *testing.T) {
	f := newFixture(t)
	f.published()
	s := f.readServer()
	const (
		authority = "read not under the installed authority"
		receiver  = "read not addressed to this sequencer launch"
		sender    = "read sender is not an admitted non-owner"
	)
	withRead := func(edit func(*record.ReadRequest)) func(*record.NormalControl) {
		return func(c *record.NormalControl) { q := c.Payload.(record.ReadRequest); edit(&q); c.Payload = q }
	}
	cases := map[string]struct {
		edit func(*record.NormalControl)
		want string
	}{
		"authority":    {func(c *record.NormalControl) { c.Header.Authority[0] ^= 1 }, authority},
		"closure":      {func(c *record.NormalControl) { c.Header.Closure = uid(99) }, authority},
		"receiver B":   {func(c *record.NormalControl) { c.Header.Receiver = launchB }, receiver},
		"stale A":      {func(c *record.NormalControl) { c.Header.Receiver.Incarnation = uid(98) }, receiver},
		"not admitted": {func(c *record.NormalControl) { c.Header.Sender = record.Launch{Node: uid(97), Incarnation: uid(96)} }, sender},
		"sender is A":  {func(c *record.NormalControl) { c.Header.Sender = launchA }, sender},
		"sender other A life": {func(c *record.NormalControl) {
			c.Header.Sender = record.Launch{Node: launchA.Node, Incarnation: uid(93)}
		}, sender},
		"not a request": {func(c *record.NormalControl) { c.Payload = record.ReadReply{} }, "not a READ_REQUEST"},
		"volume":        {withRead(func(q *record.ReadRequest) { q.Volume = uid(95) }), "read volume outside the closure"},
		"view":          {withRead(func(q *record.ReadRequest) { q.View = uid(94) }), "read names another namespace view"},
		"invalid shape": {withRead(func(q *record.ReadRequest) { q.Length = 1 }), "malformed READ_REQUEST"},
		"too many groups": {withRead(func(q *record.ReadRequest) {
			q.Kind, q.Mask, q.Credentials.Groups = readAccess, 4, make([]uint32, 1025)
		}),
			"malformed READ_REQUEST"},
	}
	for name, c := range cases {
		request := f.readRequest(record.ReadRequest{Kind: readGetattr, Object: file})
		c.edit(&request)
		if _, err := s.Serve(t.Context(), request); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// ACCESS applies the Unix mode rule to f owned by 1000:1000 after a chmod
// to 0640, so owner, group and other differ: owner rw, group r, other
// nothing, UID 0 everything, and every requested bit must be granted.
func TestReadServerAccessUnixRule(t *testing.T) {
	f := newFixture(t)
	f.published()
	mode := uint16(0o640)
	f.submit(launchO1, 3, fsapi.Command{Operation: fsapi.Setattr, Object: file, Attributes: fsapi.Attributes{Mode: &mode}})
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)
	s := f.readServer()
	member := record.Credentials{UID: 3000, GID: 3000, Groups: []uint32{1000}}
	root := record.Credentials{UID: 0, GID: 0, Groups: []uint32{0}} // a group keeps readRequest from defaulting it
	cases := []struct {
		name string
		cred record.Credentials
		mask uint8
		want fsapi.Errno
	}{
		{"owner rw", record.Credentials{}, 6, fsapi.OK},
		{"owner x", record.Credentials{}, 1, fsapi.Permission},
		{"group member r", member, 4, fsapi.OK},
		{"group member rw", member, 6, fsapi.Permission},
		{"stranger r", stranger, 4, fsapi.Permission},
		{"stranger rw", stranger, 6, fsapi.Permission},
		{"uid 0 rwx", root, 7, fsapi.OK},
		{"existence", stranger, 0, fsapi.OK},
	}
	for _, c := range cases {
		r := serve(t, s, f.readRequest(record.ReadRequest{Kind: readAccess, Object: file, Mask: c.mask, Credentials: c.cred}))
		if r.Code != uint16(c.want) {
			t.Fatalf("%s: code %d, want %d", c.name, r.Code, c.want)
		}
	}
}

// On the 0644 file group and other both read: a stranger may read, not write.
func TestReadServerAccessStrangerOn0644(t *testing.T) {
	f := newFixture(t)
	f.published()
	s := f.readServer()
	for mask, want := range map[uint8]fsapi.Errno{4: fsapi.OK, 6: fsapi.Permission, 2: fsapi.Permission} {
		if r := serve(t, s, f.readRequest(record.ReadRequest{Kind: readAccess, Object: file, Mask: mask, Credentials: stranger})); r.Code != uint16(want) {
			t.Fatalf("stranger mask %d: code %d, want %d", mask, r.Code, want)
		}
	}
}

// otherPolicy is any permission policy but the built-in Unix one.
type otherPolicy struct{}

func (otherPolicy) Check(context.Context, fsapi.Cred, fsservice.PermissionContext) (fsservice.PermissionDecision, error) {
	return fsservice.PermissionDecision{}, nil
}

// Without the asserted Unix policy, bound to the request's namespace view,
// ACCESS fails closed as Unsupported, even for UID 0; the other kinds still
// answer through the Observer. A zero-value UnixPermissions and one bound to
// another view are not that policy.
func TestReadServerAccessFailsClosedWithoutUnixPolicy(t *testing.T) {
	f := newFixture(t)
	f.published()
	otherView, err := fsservice.NewUnixPermissions(uid(42))
	if err != nil {
		t.Fatal(err)
	}
	policies := map[string]fsservice.PermissionPolicy{"other policy": otherPolicy{}, "no policy": nil,
		"zero-value Unix policy": fsservice.UnixPermissions{}, "Unix policy for another view": otherView}
	for name, policy := range policies {
		s := f.readServerWith(f.planner, policy)
		r := serve(t, s, f.readRequest(record.ReadRequest{Kind: readAccess, Object: file, Mask: 4, Credentials: record.Credentials{Groups: []uint32{0}}}))
		if r.Code != uint16(fsapi.Unsupported) {
			t.Fatalf("%s: ACCESS code %d, want Unsupported", name, r.Code)
		}
		if g := serve(t, s, f.readRequest(record.ReadRequest{Kind: readGetattr, Object: file})); g.Code != 0 {
			t.Fatalf("%s: GETATTR code %d", name, g.Code)
		}
	}
}

// pagedObserver answers READDIR with n synthetic entries and passes every
// other observation to the real planner.
type pagedObserver struct {
	sequencer.Observer
	n int
}

func (p pagedObserver) Observe(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, c fsapi.Command) (fsapi.Result, error) {
	if c.Operation != fsapi.Readdir {
		return p.Observer.Observe(ctx, o, cred, c)
	}
	r := fsapi.Result{DirectoryRevision: 1, Attr: &fsapi.Attr{Object: c.Object, Kind: fsapi.Directory, Mode: 0o755, Nlink: 2, Revision: 1}}
	for i := range p.n {
		name := fmt.Sprintf("e%04d", i)
		if name > c.After {
			r.Entries = append(r.Entries, fsapi.DirEntry{Name: name, Object: file, Revision: 1, Kind: fsapi.Regular})
		}
		if c.Limit > 0 && len(r.Entries) == c.Limit {
			break
		}
	}
	return r, nil
}

// A full page of 1024 entries may have more behind it, so it is not EOF; one
// entry fewer is.
func TestReadServerFullReaddirPageIsNotEOF(t *testing.T) {
	f := newFixture(t)
	f.published()
	for n, eof := range map[int]bool{1024: false, 1023: true} {
		r := serve(t, f.readServerWith(pagedObserver{Observer: f.planner, n: n}, nil), f.readRequest(record.ReadRequest{Kind: readReaddir, Object: root}))
		if len(r.Entries) != n || r.EOF != eof || r.Entries[n-1].Cookie != uint64(n) {
			t.Fatalf("%d entries: got %d, EOF %v, want %v", n, len(r.Entries), r.EOF, eof)
		}
	}
}

// linkedBaseline is baseline plus one empty file g with n hard links in the
// root, named e0000 upwards so they sort before "f". The links are g's, not
// f's, so a write to f stays within the fixture's claim bound.
func linkedBaseline(n int) storage.Snapshot {
	snap := baseline()
	img := &snap.Image
	g := fsapi.ObjectID{Home: volume, Allocation: uid(4)}
	linked := storage.Object{Descriptor: storage.Descriptor{Object: g, Kind: fsapi.Regular, Creation: uid(8)},
		Attr: fsapi.Attr{Object: g, Kind: fsapi.Regular, Mode: 0o644, UID: 1000, GID: 1000, Nlink: uint64(n), Revision: 1}, LedgerRevision: 1}
	var entries []storage.Entry
	for i := range n {
		name := fmt.Sprintf("e%04d", i)
		linked.References = append(linked.References, storage.Reference{Parent: root, Name: name, Revision: 1})
		entries = append(entries, storage.Entry{Parent: root, Name: name, Revision: 1, Target: &g})
	}
	img.Objects = append(img.Objects, linked)
	img.Entries = append(entries, img.Entries...) // canonical name order
	img.Payloads = append(img.Payloads, storage.Payload{Object: g, SHA256: img.Payloads[0].SHA256})
	snap.Data = append(snap.Data, []byte{})
	return snap
}

// The real planner caps a READDIR page at the server's 1024 entries: with
// 1025 committed entries in the root the first page holds the first 1024 in
// name order, the 1025th is not in it, and the page is not EOF. Cookie 1024
// asks for the rest.
func TestReadServerReaddirPageCapWithRealPlanner(t *testing.T) {
	f := newFixtureWith(t, linkedBaseline(1023), logicalview.Limits{MaxSnapshotBytes: 1 << 20, MaxClaimBytes: 64 << 10, Versions: 8, Claims: 32, Handles: 8,
		Readers: 4, Dependencies: 32, Identities: 64})
	f.published() // adds "l": 1023 links, "f" and "l" make 1025 entries
	s := f.readServer()
	r := serve(t, s, f.readRequest(record.ReadRequest{Kind: readReaddir, Object: root}))
	if len(r.Entries) != 1024 || r.EOF || r.Entries[0].Name != "e0000" || r.Entries[1023].Name != "f" || r.Entries[1023].Cookie != 1024 {
		t.Fatalf("first page: %d entries, EOF %v", len(r.Entries), r.EOF)
	}
	for _, e := range r.Entries {
		if e.Name == "l" {
			t.Fatal("the 1025th entry is in the first page")
		}
	}
	legacy := serve(t, s, f.readRequest(record.ReadRequest{Kind: readReaddir, Object: root, Cookie: 1024}))
	if legacy.Code != uint16(fsapi.Unsupported) {
		t.Fatalf("unbound continuation: %+v", legacy)
	}
	r = serve(t, s, f.readRequest(record.ReadRequest{Kind: readReaddir, Object: root, Cookie: record.DirectoryPageFlag}))
	if len(r.Entries) != 1024 || r.EOF || r.Entries[1023].Cookie != record.DirectoryPageFlag+1024 {
		t.Fatalf("extended first page: %d entries, EOF %v", len(r.Entries), r.EOF)
	}
	next := serve(t, s, f.readRequest(record.ReadRequest{Kind: readReaddir, Object: root, Cookie: r.Entries[1023].Cookie}))
	if next.Code != 0 || len(next.Entries) != 1 || next.Entries[0].Name != "l" || next.Entries[0].Cookie != record.DirectoryPageFlag+1025 || !next.EOF {
		t.Fatalf("second page: %+v", next)
	}
	if next.Attr == nil || next.Attr.Type != uint8(fsapi.Directory) || next.Attr.Revision == 0 {
		t.Fatalf("second page directory: %+v", next.Attr)
	}
	for _, page := range []record.ReadReply{r, next} {
		if len(page.Data) != 16+len(page.Entries) || record.UUID(page.Data) != record.UUID(r.Data) {
			t.Fatal("page metadata")
		}
		for i, e := range page.Entries {
			kind := page.Data[16+i]
			if e.EntryRevision == 0 || kind < uint8(fsapi.Regular) || kind > uint8(fsapi.Symlink) {
				t.Fatalf("entry %q: kind %d revision %d", e.Name, kind, e.EntryRevision)
			}
		}
	}
}

func TestReadServerRefusesIncompleteConfig(t *testing.T) {
	f := newFixture(t)
	for name, c := range map[string]sequencer.ReadConfig{
		"no view":     {Authority: f.authority, Observer: f.planner, PermissionView: uid(41)},
		"no observer": {Authority: f.authority, View: f.view, PermissionView: uid(41)},
		"no view id":  {Authority: f.authority, View: f.view, Observer: f.planner},
		"no history":  {Authority: f.authority, View: f.view, Observer: f.planner, PermissionView: uid(41)},
	} {
		if _, err := sequencer.NewReadServer(c); !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// watched tells whether the right was held when the view was looked at.
type watched struct {
	sequencer.Observer
	look func()
}

func (w watched) Observe(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, c fsapi.Command) (fsapi.Result, error) {
	w.look()
	return w.Observer.Observe(ctx, o, cred, c)
}

// A read takes the right of A before it looks at anything and gives it back with its answer. One
// that begins after the stop gets no reply, and its session is not gated for that.
func TestReadServerTakesTheRight(t *testing.T) {
	f := newFixture(t)
	cut := f.published()
	unix, err := fsservice.NewUnixPermissions(uid(41))
	if err != nil {
		t.Fatal(err)
	}
	held, looks, stopped := 0, 0, false
	gone := errors.New("the right is stopped")
	look := func() {
		if looks++; held != 1 {
			t.Error("a look without the right")
		}
		stopped = true // it goes on to its end
	}
	s, err := sequencer.NewReadServer(sequencer.ReadConfig{Authority: f.authority, View: f.view, Observer: watched{f.planner, look}, PermissionView: uid(41), Permissions: unix, History: f.net,
		Unfinished: func() error { look(); return nil },
		Admit: func() (func(), error) {
			if stopped {
				return nil, gone
			}
			held++
			return func() { held-- }, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	ask := f.readRequest(record.ReadRequest{Kind: readGetattr, Object: file, AtLeast: &cut})
	if r := serve(t, s, ask); r.Code != 0 || r.Attr.Size != 2 || held != 0 || looks != 2 {
		t.Fatalf("%+v, held %d, %d looks", r, held, looks)
	}
	if reply, err := s.Serve(t.Context(), ask); !errors.Is(err, gone) || reply.Payload != nil || looks != 2 {
		t.Fatalf("a read after the stop: %+v, %v", reply, err)
	}
	stopped = false
	if r := serve(t, s, ask); r.Cut != cut || held != 0 {
		t.Fatalf("the session is gated: %+v, held %d", r, held)
	}
}
