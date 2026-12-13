package simtest

import (
	"errors"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/sim"
)

// Call is one client attempt in the external history.
type Call struct {
	Attempt string
	ID      record.UUID
	Node    Node
	Intent  Intent
	index   int
	origin  *origin.Origin
	// lost marks a call whose terminal reply never reached the client
	// (LoseReply): the history records no return for it.
	lost bool
}

// History records the external reply/read oracle trace: invocations,
// terminal replies and whole-closure reads at globally ordered ordinals.
// The baseline is fixture input; replies and reads come from the system.
type History struct {
	w     *World
	tick  uint64
	Trace sim.ConcurrentTrace
	calls []*Call
	names []string
}

func newHistory(w *World) *History {
	return &History{w: w, names: []string{"f"}, Trace: sim.ConcurrentTrace{Version: 1, Seed: w.Seed, Generation: w.uuid("trace"), Members: []fsapi.UUID{w.volume}, Baseline: w.baselineView()}}
}

func (h *History) next() uint64 { h.tick++; return h.tick }

func (h *History) origin(n Node) sim.ConcurrentOrigin {
	l := h.w.Launch(n)
	return sim.ConcurrentOrigin{Node: l.Node, Incarnation: l.Incarnation}
}

func (h *History) invoke(attempt string, id record.UUID, n Node, in Intent) *Call {
	c := &Call{Attempt: attempt, ID: id, Node: n, Intent: in, index: len(h.Trace.Calls)}
	oi := sim.ConcurrentIntent{Kind: in.Kind, Source: h.path(in.Name), Data: slices.Clone(in.Data), Offset: in.Offset, Size: in.Size, Mode: in.Mode, Cred: Owner.Clone()}
	if in.Kind == "rename" {
		oi.Destination = h.path(in.NewName)
	}
	h.Trace.Calls = append(h.Trace.Calls, sim.ConcurrentCall{Attempt: attempt, Identity: identity(id), Origin: h.origin(n), Intent: oi, Invoked: h.next()})
	h.calls = append(h.calls, c)
	return c
}

func identity(id record.UUID) sim.ConcurrentIdentity {
	return sim.ConcurrentIdentity{Principal: "u", Operation: id}
}

func (h *History) path(name string) sim.ConcurrentPath {
	if name != "" && !slices.Contains(h.names, name) {
		h.names = append(h.names, name)
	}
	return sim.ConcurrentPath{Volume: h.w.volume, Name: name}
}

// bound attaches the origin lifetime that now tracks the claim.
func (h *History) bound(id record.UUID, o *origin.Origin) {
	for _, c := range h.calls {
		if c.ID == id && c.origin == nil {
			c.origin = o
		}
	}
}

// poll records the terminal reply of every origin operation that reached
// REPLIED. A Wait without reply never bounds completion.
func (h *History) poll() {
	for _, c := range h.calls {
		tc := &h.Trace.Calls[c.index]
		if tc.Reply != nil || c.origin == nil || c.lost {
			continue
		}
		st, ok := c.origin.Status(c.ID)
		if !ok || st.State != origin.Replied {
			continue
		}
		tc.Reply, tc.Returned = h.committed(c, st), h.next()
	}
}

func (h *History) committed(c *Call, st origin.Status) *sim.ConcurrentResult {
	reply := &sim.ConcurrentResult{Status: "committed", Code: "ok", Origin: h.Trace.Calls[c.index].Origin}
	if st.NoEffect {
		reply.Status, reply.Code = "aborted", "cancelled"
		return reply
	}
	raw, _ := h.w.A.Frames.Frame(*st.Grant)
	r, _ := record.DecodeNormal(raw)
	g, _ := r.Payload.(record.NormalGrant)
	reply.Object, reply.Offset = target(g)
	if c.Intent.Kind == "write" || c.Intent.Kind == "append" {
		reply.Count = int64(st.Result.AcceptedBytes)
	}
	return reply
}

// retried records the reply a retry got from the origin's own state.
func (h *History) retried(c *Call, st origin.Status) {
	h.bound(c.ID, h.w.O[c.Node].Origin)
	tc := &h.Trace.Calls[c.index]
	tc.Reply, tc.Returned = h.committed(c, st), h.next()
}

// replyFromA records A's DENIED reply: the request never got a slot.
func (h *History) replyFromA(n Node, r record.RequestReply) {
	for _, c := range h.calls {
		tc := &h.Trace.Calls[c.index]
		if c.ID == r.Operation && c.Node == n && tc.Reply == nil {
			tc.Reply = &sim.ConcurrentResult{Status: "rejected", Code: errnoCode(fsapi.Errno(r.Code)), Origin: tc.Origin}
			tc.Returned = h.next()
			return
		}
	}
}

// Conflict records an ID conflict reply for a changed claim under an
// existing identity; the original claim keeps its origin.
func (h *History) Conflict(c *Call, original *Call) {
	tc := &h.Trace.Calls[c.index]
	tc.Reply = &sim.ConcurrentResult{Status: "conflict", Code: "id_conflict", Origin: h.Trace.Calls[original.index].Origin}
	tc.Returned = h.next()
}

// Abort marks external cancellation input for a call.
func (h *History) Abort(c *Call) { h.Trace.Calls[c.index].AbortRequested = true }

// Reply returns the recorded reply of a call, if any.
func (h *History) Reply(c *Call) *sim.ConcurrentResult { return h.Trace.Calls[c.index].Reply }

func errnoCode(e fsapi.Errno) string {
	switch e {
	case fsapi.Permission:
		return "permission"
	case fsapi.NotFound:
		return "not_found"
	case fsapi.Exists:
		return "exists"
	case fsapi.Stale:
		return "stale"
	case fsapi.NotEmpty:
		return "not_empty"
	}
	return e.Error()
}

// Read records one coherent whole-closure observation of A's committed
// logical view. Its cut is A's published order of COMMIT slots.
func (h *History) Read(id string) sim.ConcurrentView {
	h.w.T.Helper()
	at := h.next()
	v := h.w.A.view(h.names)
	l := h.w.Launch(NodeA)
	h.Trace.Reads = append(h.Trace.Reads, sim.ConcurrentRead{ID: "read:" + id, Origin: sim.ConcurrentOrigin{Node: l.Node, Incarnation: l.Incarnation}, Invoked: at, Returned: h.next(), View: v})
	return v
}

// Check runs the concurrent history oracle on the recorded trace.
func (h *History) Check() sim.ConcurrentReport {
	return sim.CheckConcurrentHistory(h.w.Ctx, h.Trace.Clone(), sim.ConcurrentLimits{States: 500000})
}

// view observes A's visible committed cut: root, every traced name and the
// content of each regular file.
func (s *Sequencer) view(names []string) sim.ConcurrentView {
	w := s.w
	v := sim.ConcurrentView{Generation: w.uuid("trace"), CutKnown: true}
	for _, p := range s.Published {
		if !p.NoEffect {
			v.Cut = append(v.Cut, identity(p.Operation))
		}
	}
	root := s.attr(fsapi.Command{Operation: fsapi.Getattr, Object: w.Root()})
	v.Names = append(v.Names, sim.ConcurrentName{Path: sim.ConcurrentPath{Volume: w.volume, Name: "."}, Object: root.Object})
	v.Objects = append(v.Objects, sim.ConcurrentObject{ID: root.Object, Kind: root.Kind, Mode: root.Mode, UID: root.UID, GID: root.GID, Nlink: root.Nlink})
	seen := map[fsapi.ObjectID]bool{root.Object: true}
	for _, name := range names {
		a, err := s.observe(fsapi.Command{Operation: fsapi.Lookup, Parent: w.Root(), Name: name})
		if errors.Is(err, fsapi.NotFound) {
			continue
		}
		if err != nil {
			w.fatal("lookup %q: %v", name, err)
		}
		v.Names = append(v.Names, sim.ConcurrentName{Path: sim.ConcurrentPath{Volume: w.volume, Name: name}, Object: a.Attr.Object})
		if !seen[a.Attr.Object] {
			seen[a.Attr.Object] = true
			v.Objects = append(v.Objects, s.object(*a.Attr))
		}
	}
	return v
}

func (s *Sequencer) object(a fsapi.Attr) sim.ConcurrentObject {
	o := sim.ConcurrentObject{ID: a.Object, Kind: a.Kind, Mode: a.Mode, UID: a.UID, GID: a.GID, Nlink: a.Nlink, Size: a.Size}
	if a.Kind == fsapi.Regular && a.Size > 0 {
		h := s.open(a.Object, fsapi.OpenFlags{Access: fsapi.ReadOnly})
		r, err := s.observe(fsapi.Command{Operation: fsapi.Read, Handle: h, Size: a.Size})
		if err != nil {
			s.w.fatal("read: %v", err)
		}
		o.Data = r.Data
		s.release(h)
	}
	if o.Data == nil {
		o.Data = []byte{}
	}
	return o
}

func (s *Sequencer) observe(c fsapi.Command) (fsapi.Result, error) {
	c.Mount = s.w.volume
	if c.Handle != 0 || c.Operation == fsapi.Open {
		c.Generation = s.Store.Generation()
	}
	o, err := s.Store.Begin(s.w.Ctx)
	if err != nil {
		return fsapi.Result{}, err
	}
	defer func() { _ = o.Close() }()
	return s.Planner.Observe(s.w.Ctx, o, Owner, c)
}

func (s *Sequencer) attr(c fsapi.Command) fsapi.Attr {
	r, err := s.observe(c)
	if err != nil || r.Attr == nil {
		s.w.fatal("getattr: %v", err)
	}
	return *r.Attr
}

func (s *Sequencer) lookup(name string) fsapi.ObjectID {
	r, err := s.observe(fsapi.Command{Operation: fsapi.Lookup, Parent: s.w.Root(), Name: name})
	if err != nil || r.Attr == nil {
		return fsapi.ObjectID{}
	}
	return r.Attr.Object
}

func (s *Sequencer) open(id fsapi.ObjectID, flags fsapi.OpenFlags) fsapi.OpenHandle {
	r, err := s.observe(fsapi.Command{Operation: fsapi.Open, Object: id, Flags: flags})
	if err != nil {
		s.w.fatal("open: %v", err)
	}
	return r.Handle
}

func (s *Sequencer) release(h fsapi.OpenHandle) {
	_, _ = s.observe(fsapi.Command{Operation: fsapi.Release, Handle: h})
}
