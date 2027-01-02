package sequencer

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// READ_REQUEST kinds (record.ReadRequest.Kind).
const (
	readLookup uint16 = iota + 1
	readGetattr
	readReaddir
	readRead
	readAccess
	readReadlink
)

// maxReadEntries is the READ_REPLY entry bound and one READDIR page.
const maxReadEntries = 1024

var (
	// ErrNoPublishedCut reports that A's view is still at its baseline. A
	// READ_REPLY must name a selected certificate, so nothing is sent.
	ErrNoPublishedCut = errors.New(errPrefix + ": no published cut to name")
	// ErrReadBehind reports that A's committed view is older than the
	// request's verified AtLeast, or than the highest AtLeast that gated the
	// request's reader session. A never answers older; nothing is sent.
	// Owner decision of 2026-12-15 (the default under Paul's standing rule;
	// Replication-protocol.md, "Read routing"): the refusal gates only that
	// reader session (sender launch and transport session), never the
	// server or another session, and the gate lifts once A's committed view
	// reaches that AtLeast. The R11 caller sends no READ_REPLY and does not
	// retry on the reader's behalf.
	ErrReadBehind = errors.New(errPrefix + ": committed view older than the read requires")
)

// ReadView captures A's committed visible cut. *logicalview.Store implements it.
type ReadView interface {
	Begin(context.Context) (*logicalview.Observation, error)
	Generation() fsapi.UUID
}

// Observer authorizes and reads one committed observation with the
// workload's credentials. *fsservice.LogicalPlanner implements it.
type Observer interface {
	Observe(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, c fsapi.Command) (fsapi.Result, error)
}

// ReadConfig binds a read server to A's installed authority, its committed
// view and the namespace (permission) view that every READ_REQUEST must name.
//
// Permissions is the policy the Observer enforces. ACCESS has no fsapi
// operation, so the server applies the traditional Unix mode rule itself; it
// does so only when Permissions equals
// fsservice.NewUnixPermissions(PermissionView) and answers ACCESS Unsupported
// under any other or no policy, failing closed: a zero-value UnixPermissions
// or one bound to another namespace view is not that policy.
type ReadConfig struct {
	Authority      record.NormalAuthority
	View           ReadView
	Observer       Observer
	PermissionView fsapi.UUID
	Permissions    fsservice.PermissionPolicy
	History        PublishedHistory
	Base           uint64 // Machine.Base: a generation is it plus the serial
	// Unfinished is Machine.Unfinished, or nil: while it is an error nobody may read.
	Unfinished func() error
	// Admit takes the right of A for one read, until done is called, or says that a takeover
	// stopped it: then there is no answer. Nil: nobody is asked.
	Admit func() (done func(), err error)
}

// PublishedHistory is A's own record of the certificates it published under
// its installed authority and sequencer launch: PublishedAt returns the
// selected cut A published at serial, or false if A never published one or
// no longer retains it. The R11 caller records each cut before the view
// makes it visible (normalnode.publishingView, task 6z4 finding R20-2):
// recording it only before PUBLISHED is sent is not enough, because a
// READ_REPLY names the visible cut first, and a fast reader that names it
// as AtLeast would get a spurious invalid-request refusal. A serial it does
// not answer for makes a read naming it invalid.
type PublishedHistory interface {
	PublishedAt(serial uint64) (record.SelectedRef, bool)
	// PublishedBelow: of the slots before this one A forgot what it published, and its view is beyond all of them. So a cut that names
	// one is taken without a look at its certificate: it can ask for nothing that a reply would lack. 0: A keeps all.
	PublishedBelow() uint64
}

// ReadServer is A's side of non-owner read routing (Replication-protocol.md,
// "Read routing"; R10 first cut): it answers LOOKUP, GETATTR, READDIR, READ,
// ACCESS and READLINK from the committed logical view at the visible cut,
// never from a staged or selected-but-unpublished candidate. READ_REPLY names
// that exact cut and its generation (Base plus the published serial, as PUBLISHED does)
// and carries no cache rights: a READ opens and releases its handle inside
// the one observation. Transport role checks (authz: READER to SEQUENCER)
// stay in front of it. An AtLeast is first verified against A's own
// PublishedHistory: one A never published, or one that conflicts with the
// certificate A published at its serial, is an invalid request (fsapi.Invalid)
// that gates nothing. A read behind a verified AtLeast returns ErrReadBehind
// and gates its reader session only (see ErrReadBehind). A session's gate is
// checked against the view the read captured, so a read of that session
// already past the check when another read gated it can still reply; that
// reply is never older than its own AtLeast. Likewise a read that captured an
// older cut and checks after another read lifted the gate is answered at
// that cut, never older than its own AtLeast. Gates are kept until lifted, one
// map entry per gated session: R11 must drop a session's gate when its
// transport session closes (DropSession). Nothing constructs it by default.
type ReadServer struct {
	config ReadConfig
	hash   record.Hash
	unix   bool // Permissions is the Unix policy of PermissionView

	mu    sync.Mutex
	gates map[readerSession]record.SelectedRef // highest verified AtLeast that gated each session
}

// readerSession identifies one reader session: the sender launch and the
// authenticated transport session of its READ_REQUEST header.
type readerSession struct {
	sender  record.Launch
	session record.UUID
}

// NewReadServer validates the configuration and installed authority.
func NewReadServer(c ReadConfig) (*ReadServer, error) {
	if c.View == nil || c.Observer == nil || c.History == nil || !c.PermissionView.Valid() {
		return nil, reject(fsapi.Invalid, "incomplete read configuration")
	}
	hash, err := record.NormalAuthorityHash(c.Authority)
	if err != nil {
		return nil, fmt.Errorf("%s: installed authority: %w", errPrefix, err)
	}
	unix, err := fsservice.NewUnixPermissions(c.PermissionView) // UnixPermissions is comparable
	return &ReadServer{config: c, hash: hash, unix: err == nil && c.Permissions == fsservice.PermissionPolicy(unix), gates: map[readerSession]record.SelectedRef{}}, nil
}

// DropSession forgets the gates of a closed transport session, whatever its
// sender launch. The node wiring (R11) calls it when the session closes, so
// the gate map does not grow with sessions that ended.
func (s *ReadServer) DropSession(session record.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key := range s.gates {
		if key.session == session {
			delete(s.gates, key)
		}
	}
}

// Serve answers one READ_REQUEST with the READ_REPLY to send back on the same
// session. A filesystem refusal is a reply with Code; an unbound request, an
// unverified AtLeast, a baseline view, a cut behind AtLeast, a gated session,
// a stopped right (Admit) or a transient failure is an error and no reply.
func (s *ReadServer) Serve(ctx context.Context, request record.NormalControl) (record.NormalControl, error) {
	q, err := s.bind(request)
	if err != nil {
		return record.NormalControl{}, err
	}
	if s.config.Admit != nil {
		done, err := s.config.Admit()
		if err != nil {
			return record.NormalControl{}, fmt.Errorf("%s: read: %w", errPrefix, err)
		}
		defer done()
	}
	if err := s.verify(q.AtLeast); err != nil {
		return record.NormalControl{}, err
	}
	if s.config.Unfinished != nil {
		if err := s.config.Unfinished(); err != nil {
			return record.NormalControl{}, err
		}
	}
	o, err := s.config.View.Begin(ctx)
	if err != nil {
		return record.NormalControl{}, fmt.Errorf("%s: capture committed view: %w", errPrefix, err)
	}
	defer func() { _ = o.Close() }()
	cut, err := o.Cut()
	if err != nil {
		return record.NormalControl{}, err
	}
	if err := s.admit(readerSession{request.Header.Sender, request.Header.Session}, q.AtLeast, cut); err != nil {
		return record.NormalControl{}, err
	}
	if cut == nil {
		return record.NormalControl{}, ErrNoPublishedCut
	}
	p := record.ReadReply{Read: q.Read, Cut: *cut, Generation: s.config.Base + cut.Slot.Serial}
	if err := s.answer(ctx, o, q, &p); err != nil {
		code, ok := replyCode(err)
		if !ok {
			return record.NormalControl{}, fmt.Errorf("%s: read: %w", errPrefix, err)
		}
		p = record.ReadReply{Read: q.Read, Cut: *cut, Generation: s.config.Base + cut.Slot.Serial, Code: uint16(code)}
	}
	h := request.Header
	reply := record.NormalControl{Header: record.ControlHeader{Authority: h.Authority, Closure: h.Closure, Sender: h.Receiver, Receiver: h.Sender, Session: h.Session}, Payload: p}
	if err := record.CheckReadReply(request, reply); err != nil {
		return record.NormalControl{}, fmt.Errorf("%s: reply self-check: %w", errPrefix, err)
	}
	return reply, nil
}

// verify checks a request's AtLeast against A's own published history
// before it can gate anything: it must name A's authority and launch and the
// exact certificate A published at its serial.
func (s *ReadServer) verify(min *record.SelectedRef) error {
	if min == nil {
		return nil
	}
	if min.Slot.Authority != s.hash || min.Slot.Sequencer != s.config.Authority.Sequencer {
		return reject(fsapi.Invalid, "AtLeast names another authority or sequencer launch")
	}
	published, ok := s.config.History.PublishedAt(min.Slot.Serial)
	switch {
	case !ok && min.Slot.Serial < s.config.History.PublishedBelow():
	case !ok:
		return reject(fsapi.Invalid, "AtLeast names a serial A never published")
	case published != *min:
		return reject(fsapi.Invalid, "AtLeast conflicts with the certificate A published")
	}
	return nil
}

// admit applies the session's gate to the captured cut (nil at the
// baseline). A read behind its own verified AtLeast or the session's gate
// raises the gate to the higher of the two and is refused; a read the cut
// satisfies lifts the gate.
func (s *ReadServer) admit(key readerSession, min, cut *record.SelectedRef) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	need, gated := s.gates[key]
	if min != nil && (!gated || min.Slot.Serial > need.Slot.Serial) {
		need, gated = *min, true
	}
	if !gated {
		return nil
	}
	if cut == nil || !atLeast(&need, *cut) {
		s.gates[key] = need
		return ErrReadBehind
	}
	delete(s.gates, key)
	return nil
}

// bind checks that the request is a well-formed READ_REQUEST from an admitted
// non-owner to this sequencer launch, under the installed authority, for a
// closure volume and the configured namespace view.
func (s *ReadServer) bind(request record.NormalControl) (record.ReadRequest, error) {
	q, ok := request.Payload.(record.ReadRequest)
	if !ok {
		return q, reject(fsapi.Invalid, "not a READ_REQUEST")
	}
	a, h := s.config.Authority, request.Header
	switch {
	case h.Authority != s.hash || h.Closure != a.Closure:
		return q, reject(fsapi.Permission, "read not under the installed authority")
	case h.Receiver != a.Sequencer:
		return q, reject(fsapi.Permission, "read not addressed to this sequencer launch")
	case h.Sender.Node == a.Sequencer.Node || !slices.Contains(a.Admitted, h.Sender.Node):
		return q, reject(fsapi.Permission, "read sender is not an admitted non-owner")
	case !slices.ContainsFunc(a.Volumes, func(v record.NormalVolume) bool { return v.Volume == q.Volume }):
		return q, reject(fsapi.Invalid, "read volume outside the closure")
	case q.View != s.config.PermissionView:
		return q, reject(fsapi.Invalid, "read names another namespace view")
	}
	if _, err := record.EncodeControl(request); err != nil {
		return q, reject(fsapi.Invalid, "malformed READ_REQUEST: "+err.Error())
	}
	return q, nil
}

// atLeast reports whether cut is no older than min: same authority and
// sequencer, a later serial, or the identical certificate at the same serial.
func atLeast(min *record.SelectedRef, cut record.SelectedRef) bool {
	if min == nil {
		return true
	}
	same := min.Slot.Authority == cut.Slot.Authority && min.Slot.Sequencer == cut.Slot.Sequencer
	return same && (min.Slot.Serial < cut.Slot.Serial || *min == cut)
}

// replyCode maps a filesystem refusal to a READ_REPLY code; anything else
// (context, transient, or a code outside the reply range) is not answered.
func replyCode(err error) (fsapi.Errno, bool) {
	var code fsapi.Errno
	if !errors.As(err, &code) || code == fsapi.OK || int(code) > maxReplyCode {
		return 0, false
	}
	return code, true
}

func (s *ReadServer) answer(ctx context.Context, o *logicalview.Observation, q record.ReadRequest, p *record.ReadReply) error {
	cred := fsapi.Cred{UID: q.Credentials.UID, GID: q.Credentials.GID, Groups: slices.Clone(q.Credentials.Groups)}
	switch q.Kind {
	case readLookup:
		return s.attr(ctx, o, cred, fsapi.Command{Operation: fsapi.Lookup, Mount: q.Volume, Parent: q.Object, Name: *q.Name}, p, true)
	case readGetattr:
		return s.attr(ctx, o, cred, fsapi.Command{Operation: fsapi.Getattr, Mount: q.Volume, Object: q.Object}, p, false)
	case readReaddir:
		return s.readdir(ctx, o, cred, q, p)
	case readRead:
		return s.read(ctx, o, cred, q, p)
	case readAccess:
		return s.access(ctx, o, cred, q)
	case readReadlink:
		r, err := s.config.Observer.Observe(ctx, o, cred, fsapi.Command{Operation: fsapi.Readlink, Mount: q.Volume, Object: q.Object})
		p.Data = r.Data
		return err
	}
	return fsapi.Unsupported
}

// attr answers LOOKUP (with the resolved object) and GETATTR with the exact
// committed metadata of the object the authorized observation resolved.
func (s *ReadServer) attr(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, c fsapi.Command, p *record.ReadReply, object bool) error {
	r, err := s.config.Observer.Observe(ctx, o, cred, c)
	if err != nil {
		return err
	}
	if r.Attr == nil {
		return fsapi.IO
	}
	found, err := o.Stat(ctx, r.Attr.Object)
	if err != nil {
		return err
	}
	m := metadata(found)
	p.Attr = &m
	if object {
		id := found.Attr.Object
		p.Object = &id
	}
	return nil
}

func metadata(o storage.Object) record.Metadata {
	return metadataOf(o.Attr, o.Text)
}

func metadataOf(a fsapi.Attr, text []byte) record.Metadata {
	return record.Metadata{Revision: a.Revision, Type: uint8(a.Kind), UID: a.UID, GID: a.GID, Mode: a.Mode, Size: uint64(a.Size), Nlink: a.Nlink,
		Atime: a.Atime, Mtime: a.Mtime, Ctime: a.Ctime, SymlinkText: slices.Clone(text)}
}

// The original READDIR serves one page and refuses continuation. A client
// that asks for a bound page sets the cookie flag even on the first request.
func (s *ReadServer) readdir(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, q record.ReadRequest, p *record.ReadReply) error {
	page := q.Cookie&record.DirectoryPageFlag != 0
	if !page && q.Cookie != 0 {
		return fsapi.Unsupported
	}
	gen := s.config.View.Generation()
	var after string
	var rev uint64
	if page {
		var err error
		after, rev, err = s.readdirStart(ctx, o, cred, q, gen)
		if err != nil {
			return err
		}
	}
	r, err := s.observeDir(ctx, o, cred, q, after, maxReadEntries, rev, gen)
	if err != nil {
		return err
	}
	if page {
		if r.Attr == nil || r.Attr.Kind != fsapi.Directory || r.DirectoryRevision != rev || r.Attr.Revision != rev {
			return fsapi.IO
		}
		m := metadataOf(*r.Attr, nil)
		p.Attr = &m
		p.Data = append(p.Data, gen[:]...)
	}
	for i, e := range r.Entries {
		if e.Revision == 0 || e.Kind < fsapi.Regular || e.Kind > fsapi.Symlink || e.Object.Home != q.Volume {
			return fsapi.IO
		}
		p.Entries = append(p.Entries, record.ReadEntry{Name: e.Name, Object: e.Object, EntryRevision: e.Revision, Cookie: q.Cookie + uint64(i+1)})
		if page {
			p.Data = append(p.Data, uint8(e.Kind))
		}
	}
	p.EOF = len(r.Entries) < maxReadEntries
	return nil
}

// readdirStart finds the directory revision and exclusive name cursor at
// this cut. A position past the last name is invalid.
func (s *ReadServer) readdirStart(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, q record.ReadRequest, gen fsapi.UUID) (string, uint64, error) {
	r, err := s.config.Observer.Observe(ctx, o, cred, fsapi.Command{Operation: fsapi.Getattr, Mount: q.Volume, Object: q.Object})
	if err != nil {
		return "", 0, err
	}
	if r.Attr == nil || r.Attr.Kind != fsapi.Directory || r.Attr.Revision == 0 {
		return "", 0, fsapi.NotDirectory
	}
	rev := r.Attr.Revision
	after, err := s.readdirAfter(ctx, o, cred, q, rev, gen)
	return after, rev, err
}

func (s *ReadServer) observeDir(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, q record.ReadRequest, after string, limit int, rev uint64, gen fsapi.UUID) (fsapi.Result, error) {
	c := fsapi.Command{Operation: fsapi.Readdir, Mount: q.Volume, Object: q.Object, After: after, Limit: limit}
	if after != "" {
		c.DirectoryRevision, c.Generation = rev, gen
	}
	return s.config.Observer.Observe(ctx, o, cred, c)
}

// readdirAfter maps a continuation cookie to the exclusive name cursor.
func (s *ReadServer) readdirAfter(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, q record.ReadRequest, rev uint64, gen fsapi.UUID) (string, error) {
	after, left := "", q.Cookie&^record.DirectoryPageFlag
	for left > 0 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n := int(min(left, uint64(maxReadEntries)))
		r, err := s.observeDir(ctx, o, cred, q, after, n, rev, gen)
		if err != nil {
			return "", err
		}
		if len(r.Entries) != n || r.Entries[n-1].Name <= after {
			return "", fsapi.Invalid
		}
		left -= uint64(len(r.Entries))
		after = r.Entries[len(r.Entries)-1].Name
	}
	return after, nil
}

// read authorizes a read-only open, reads and releases the handle inside the
// same observation, so the reply grants no handle or cache right.
func (s *ReadServer) read(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, q record.ReadRequest, p *record.ReadReply) (err error) {
	if q.Offset > math.MaxInt64 {
		return fsapi.Invalid
	}
	opened, err := s.config.Observer.Observe(ctx, o, cred, fsapi.Command{Operation: fsapi.Open, Mount: q.Volume, Object: q.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}})
	if err != nil {
		return err
	}
	if opened.Attr == nil {
		return fsapi.IO
	}
	defer func() {
		_, releaseErr := s.config.Observer.Observe(ctx, o, cred, fsapi.Command{Operation: fsapi.Release, Mount: q.Volume, Generation: opened.Generation, Handle: opened.Handle})
		if err == nil && releaseErr != nil {
			err = fmt.Errorf("release read handle: %w", releaseErr)
		}
	}()
	c := fsapi.Command{Operation: fsapi.Read, Mount: q.Volume, Generation: opened.Generation, Handle: opened.Handle, Object: q.Object, Offset: int64(q.Offset), Size: int64(q.Length)}
	r, err := s.config.Observer.Observe(ctx, o, cred, c)
	if err != nil {
		return err
	}
	if len(r.Data) > 0 {
		p.Data = r.Data
	}
	p.EOF = int64(q.Offset)+int64(len(r.Data)) >= opened.Attr.Size
	return nil
}

// access answers ACCESS (mask r=4, w=2, x=1) with the traditional Unix mode
// rule of fsservice.UnixPermissions against the committed attributes; the
// observation itself authorizes the object's existence. UID 0 is privileged.
// Under any policy other than the Unix policy of the configured view it is
// Unsupported.
func (s *ReadServer) access(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, q record.ReadRequest) error {
	if !s.unix {
		return fsapi.Unsupported
	}
	// The mode rule below does not bound cred.Groups itself. It relies on
	// this GETATTR Observe, whose UnixPermissions.Check refuses more than 1024
	// groups (fsservice/permissions.go:38), to fail first. bind's wire bound
	// (record.Credentials, max=1024) already refuses such a request.
	r, err := s.config.Observer.Observe(ctx, o, cred, fsapi.Command{Operation: fsapi.Getattr, Mount: q.Volume, Object: q.Object})
	if err != nil {
		return err
	}
	if r.Attr == nil {
		return fsapi.IO
	}
	a := r.Attr
	if cred.UID == 0 {
		return nil
	}
	mode := a.Mode
	if cred.UID == a.UID {
		mode >>= 6
	} else if cred.GID == a.GID || slices.Contains(cred.Groups, a.GID) {
		mode >>= 3
	}
	if bits := uint16(q.Mask); mode&bits != bits {
		return fsapi.Permission
	}
	return nil
}
