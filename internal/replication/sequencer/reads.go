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
	// ErrReadBehind reports that A's visible cut is older than (or conflicts
	// with) the request's AtLeast. A never answers older; nothing is sent.
	// Replication-protocol.md:378-379 says "A refuses with an error and
	// gates" but states neither the gate's scope nor what lifts it. Gating
	// this whole ReadServer for its lifetime, so that every later Serve also
	// returns ErrReadBehind with no reply, is an INTERPRETATION, not the
	// spec's text. A conflicting AtLeast (equal serial, other certificate)
	// gates too. AtLeast is not verified against A's own published history,
	// so one admitted non-owner can stop all reads with a forged or stale
	// AtLeast. Scope, lift and verify-before-gate are an open owner question
	// to settle before R11 wires Serve. Until then the R11 caller must send
	// no READ_REPLY, not retry the read, and not clear the hold: reads
	// reopen only with a new ReadServer.
	ErrReadBehind = errors.New(errPrefix + ": committed view older than the read requires")
)

// ReadView captures A's committed visible cut. *logicalview.Store implements it.
type ReadView interface {
	Begin(context.Context) (*logicalview.Observation, error)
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
}

// ReadServer is A's side of non-owner read routing (Replication-protocol.md,
// "Read routing"; R10 first cut): it answers LOOKUP, GETATTR, READDIR, READ,
// ACCESS and READLINK from the committed logical view at the visible cut,
// never from a staged or selected-but-unpublished candidate. READ_REPLY names
// that exact cut and its generation (the published serial, as PUBLISHED does)
// and carries no cache rights: a READ opens and releases its handle inside
// the one observation. Transport role checks (authz: READER to SEQUENCER)
// stay in front of it. A read behind its AtLeast returns ErrReadBehind and
// gates the server (see ErrReadBehind). The hold is checked once, at the
// start of Serve: a Serve already past that check can still reply after
// another request gated the server, and that reply is never older than its
// own AtLeast. Nothing constructs it by default.
type ReadServer struct {
	config ReadConfig
	hash   record.Hash
	unix   bool // Permissions is the Unix policy of PermissionView

	mu    sync.Mutex
	gated error // set once by a read behind its AtLeast; never cleared
}

// NewReadServer validates the configuration and installed authority.
func NewReadServer(c ReadConfig) (*ReadServer, error) {
	if c.View == nil || c.Observer == nil || !c.PermissionView.Valid() {
		return nil, reject(fsapi.Invalid, "incomplete read configuration")
	}
	hash, err := record.NormalAuthorityHash(c.Authority)
	if err != nil {
		return nil, fmt.Errorf("%s: installed authority: %w", errPrefix, err)
	}
	unix, err := fsservice.NewUnixPermissions(c.PermissionView) // UnixPermissions is comparable
	return &ReadServer{config: c, hash: hash, unix: err == nil && c.Permissions == fsservice.PermissionPolicy(unix)}, nil
}

// Serve answers one READ_REQUEST with the READ_REPLY to send back on the same
// session. A filesystem refusal is a reply with Code; an unbound request, a
// baseline view, a cut behind AtLeast, a gated server or a transient failure
// is an error and no reply.
func (s *ReadServer) Serve(ctx context.Context, request record.NormalControl) (record.NormalControl, error) {
	if err := s.gate(nil); err != nil {
		return record.NormalControl{}, err
	}
	q, err := s.bind(request)
	if err != nil {
		return record.NormalControl{}, err
	}
	o, err := s.config.View.Begin(ctx)
	if err != nil {
		return record.NormalControl{}, fmt.Errorf("%s: capture committed view: %w", errPrefix, err)
	}
	defer func() { _ = o.Close() }()
	cut, err := o.Cut()
	switch {
	case err != nil:
		return record.NormalControl{}, err
	case cut == nil:
		return record.NormalControl{}, ErrNoPublishedCut
	case !atLeast(q.AtLeast, *cut):
		return record.NormalControl{}, s.gate(ErrReadBehind)
	}
	p := record.ReadReply{Read: q.Read, Cut: *cut, Generation: cut.Slot.Serial}
	if err := s.answer(ctx, o, q, &p); err != nil {
		code, ok := replyCode(err)
		if !ok {
			return record.NormalControl{}, fmt.Errorf("%s: read: %w", errPrefix, err)
		}
		p = record.ReadReply{Read: q.Read, Cut: *cut, Generation: cut.Slot.Serial, Code: uint16(code)}
	}
	h := request.Header
	reply := record.NormalControl{Header: record.ControlHeader{Authority: h.Authority, Closure: h.Closure, Sender: h.Receiver, Receiver: h.Sender, Session: h.Session}, Payload: p}
	if err := record.CheckReadReply(request, reply); err != nil {
		return record.NormalControl{}, fmt.Errorf("%s: reply self-check: %w", errPrefix, err)
	}
	return reply, nil
}

// gate returns the server's hold, first setting it to cause if none is set
// and cause is not nil.
func (s *ReadServer) gate(cause error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gated == nil {
		s.gated = cause
	}
	return s.gated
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
	a := o.Attr
	return record.Metadata{Revision: a.Revision, Type: uint8(a.Kind), UID: a.UID, GID: a.GID, Mode: a.Mode, Size: uint64(a.Size), Nlink: a.Nlink,
		Atime: a.Atime, Mtime: a.Mtime, Ctime: a.Ctime, SymlinkText: slices.Clone(o.Text)}
}

// readdir answers the first page only. Cookies are 1-based positions in raw
// name order at this cut; a continuation cookie would need a cut-independent
// cookie, which the protocol does not define yet, so it is Unsupported.
func (s *ReadServer) readdir(ctx context.Context, o *logicalview.Observation, cred fsapi.Cred, q record.ReadRequest, p *record.ReadReply) error {
	if q.Cookie != 0 {
		return fsapi.Unsupported
	}
	r, err := s.config.Observer.Observe(ctx, o, cred, fsapi.Command{Operation: fsapi.Readdir, Mount: q.Volume, Object: q.Object, Limit: maxReadEntries})
	if err != nil {
		return err
	}
	for i, e := range r.Entries {
		p.Entries = append(p.Entries, record.ReadEntry{Name: e.Name, Object: e.Object, EntryRevision: e.Revision, Cookie: uint64(i + 1)})
	}
	p.EOF = len(r.Entries) < maxReadEntries
	return nil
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
