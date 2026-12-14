package sequencer_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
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
	s, err := sequencer.NewReadServer(sequencer.ReadConfig{Authority: f.authority, View: f.view, Observer: f.planner, PermissionView: uid(41)})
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
	if q.Credentials.UID == 0 && q.Credentials.GID == 0 {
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
		"stranger write access": {record.ReadRequest{Kind: readAccess, Object: file, Mask: 2, Credentials: stranger}, fsapi.Permission},
		"missing name":          {record.ReadRequest{Kind: readLookup, Object: root, Name: &missing}, fsapi.NotFound},
		"readlink regular":      {record.ReadRequest{Kind: readReadlink, Object: file}, fsapi.Invalid},
		"readdir continuation":  {record.ReadRequest{Kind: readReaddir, Object: root, Cookie: 1}, fsapi.Unsupported},
		"read beyond int64":     {record.ReadRequest{Kind: readRead, Object: file, Offset: 1 << 63, Length: 1}, fsapi.Invalid},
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

// A read that needs a newer cut than A's visible one is refused without a
// reply; A never answers older.
func TestReadServerNeverAnswersOlderThanAtLeast(t *testing.T) {
	f := newFixture(t)
	cut := f.published()
	s := f.readServer()
	newer := cut
	newer.Slot.Serial++
	other := cut
	other.Certificate.SHA256[0] ^= 1
	for name, at := range map[string]record.SelectedRef{"newer serial": newer, "conflicting cut": other} {
		if _, err := s.Serve(t.Context(), f.readRequest(record.ReadRequest{Kind: readGetattr, Object: file, AtLeast: &at})); !errors.Is(err, sequencer.ErrReadBehind) {
			t.Fatalf("%s: %v", name, err)
		}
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
// admitted non-owner sender, or to another volume or view, get no reply.
func TestReadServerRefusesUnboundRequests(t *testing.T) {
	f := newFixture(t)
	f.published()
	s := f.readServer()
	cases := map[string]func(*record.NormalControl){
		"authority":     func(c *record.NormalControl) { c.Header.Authority[0] ^= 1 },
		"closure":       func(c *record.NormalControl) { c.Header.Closure = uid(99) },
		"receiver":      func(c *record.NormalControl) { c.Header.Receiver = launchB },
		"stale A":       func(c *record.NormalControl) { c.Header.Receiver.Incarnation = uid(98) },
		"not admitted":  func(c *record.NormalControl) { c.Header.Sender = record.Launch{Node: uid(97), Incarnation: uid(96)} },
		"sender is A":   func(c *record.NormalControl) { c.Header.Sender = launchA },
		"not a request": func(c *record.NormalControl) { c.Payload = record.ReadReply{} },
		"volume":        func(c *record.NormalControl) { q := c.Payload.(record.ReadRequest); q.Volume = uid(95); c.Payload = q },
		"view":          func(c *record.NormalControl) { q := c.Payload.(record.ReadRequest); q.View = uid(94); c.Payload = q },
		"invalid shape": func(c *record.NormalControl) { q := c.Payload.(record.ReadRequest); q.Length = 1; c.Payload = q },
	}
	for name, edit := range cases {
		c := f.readRequest(record.ReadRequest{Kind: readGetattr, Object: file})
		edit(&c)
		if _, err := s.Serve(t.Context(), c); !errors.Is(err, fsapi.Permission) && !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestReadServerRefusesIncompleteConfig(t *testing.T) {
	f := newFixture(t)
	for name, c := range map[string]sequencer.ReadConfig{
		"no view":     {Authority: f.authority, Observer: f.planner, PermissionView: uid(41)},
		"no observer": {Authority: f.authority, View: f.view, PermissionView: uid(41)},
		"no view id":  {Authority: f.authority, View: f.view, Observer: f.planner},
	} {
		if _, err := sequencer.NewReadServer(c); !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
