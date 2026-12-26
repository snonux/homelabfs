package normalnode

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/allorigin"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/sim"
)

// r20Op is one client call at origin node: its REQUEST, A's planning input
// (G-09 glue), its oracle intent and the object its reply names.
type r20Op struct {
	attempt  string
	node     int
	wire     record.Request
	planning Planning
	intent   sim.ConcurrentIntent
	object   fsapi.ObjectID
}

// request is node's admitted internal (class 2) request for attempt.
func (x *r20) request(node int, attempt string, intent record.Intent) record.Request {
	w := x.w
	return record.Request{Operation: sim.UUID(w.seed, "op/"+attempt), Origin: originStream(w.authority, w.nodes[node].launch.Node, sim.UUID(w.seed, fmt.Sprintf("journal/%d", node))),
		Credentials: record.Credentials{UID: roleOwner.UID, GID: roleOwner.GID},
		Document: record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, NamespaceVolume: x.volume, View: w.view, Intent: intent,
			ID: record.RequestID{Session: fsapi.SessionID{Principal: fsapi.Principal{Realm: sim.UUID(w.seed, "realm"), Subject: "u"}, Anchor: x.volume, Nonce: sim.UUID(w.seed, "nonce/"+attempt)}, Number: 1}}}}
}

// create is an exclusive create of name under the root, mode 0644.
func (x *r20) create(node int, name, attempt string) r20Op {
	alloc := fsapi.ObjectID{Home: x.volume, Allocation: sim.UUID(x.w.seed, "alloc/"+attempt)}
	command := fsapi.Command{Operation: fsapi.Create, Mount: x.volume, Parent: x.root, Name: name, Mode: 0o644, Flags: fsapi.OpenFlags{Access: fsapi.WriteOnly, Create: true, Exclusive: true}}
	p := Planning{Command: command, Cred: roleOwner, Allocation: alloc}
	return r20Op{attempt: attempt, node: node, wire: x.request(node, attempt, createIntent(p)), planning: p, object: alloc,
		intent: sim.ConcurrentIntent{Kind: "create", Source: x.path(name), Mode: 0o644, Cred: roleOwner}}
}

// chmod sets name's mode.
func (x *r20) chmod(node int, name string, mode uint16) r20Op {
	attempt, object := fmt.Sprintf("chmod/%s/%d", name, node), x.objects[name]
	command := fsapi.Command{Operation: fsapi.Setattr, Mount: x.volume, Object: object, Attributes: fsapi.Attributes{Mode: &mode}}
	intent := record.Intent{Kind: 10, Arguments: record.Setattr{Object: wireObject(object), Mask: 1, Mode: &mode}}
	return r20Op{attempt: attempt, node: node, wire: x.request(node, attempt, intent), planning: Planning{Command: command, Cred: roleOwner}, object: object,
		intent: sim.ConcurrentIntent{Kind: "chmod", Source: x.path(name), Mode: mode, Cred: roleOwner}}
}

// truncate sets name's size.
func (x *r20) truncate(node int, name string, size int64) r20Op {
	attempt, object := fmt.Sprintf("truncate/%s/%d", name, node), x.objects[name]
	command := fsapi.Command{Operation: fsapi.Truncate, Mount: x.volume, Object: object, Size: size}
	intent := record.Intent{Kind: 9, Arguments: record.Truncate{Object: wireObject(object), Size: uint64(size)}}
	return r20Op{attempt: attempt, node: node, wire: x.request(node, attempt, intent), planning: Planning{Command: command, Cred: roleOwner}, object: object,
		intent: sim.ConcurrentIntent{Kind: "truncate", Source: x.path(name), Size: size, Cred: roleOwner}}
}

func wireObject(o fsapi.ObjectID) record.ObjectID {
	return record.ObjectID(o)
}

// send records the invocation and sends O's REQUEST to A with its planning
// input and the claim the G-09 glue binds when A's grant arrives.
func (x *r20) send(op r20Op) {
	n := x.n
	n.bindMu.Lock()
	n.b.claims[op.wire.Operation] = op.wire
	n.bindMu.Unlock()
	n.mu.Lock()
	n.plans[op.wire.Operation] = op.planning
	n.mu.Unlock()
	x.mu.Lock()
	x.calls = append(x.calls, r20Call{op: op.wire.Operation, node: op.node, object: op.object})
	x.trace.Calls = append(x.trace.Calls, sim.ConcurrentCall{Attempt: op.attempt, Identity: sim.ConcurrentIdentity{Principal: "u", Operation: op.wire.Operation},
		Origin: x.origin(op.node), Intent: op.intent, Invoked: x.tick.Add(1)})
	x.mu.Unlock()
	if err := n.send(op.node, roleA, op.wire); err != nil {
		x.fail("REQUEST %s: %v", op.attempt, err)
	}
}

func (x *r20) origin(i int) sim.ConcurrentOrigin {
	l := x.w.nodes[i].launch
	return sim.ConcurrentOrigin{Node: l.Node, Incarnation: l.Incarnation}
}

// fail reports and ends the calling goroutine (FailNow), from the test or a
// helper goroutine of concurrently, whose WaitGroup defers still run.
func (x *r20) fail(format string, args ...any) {
	x.w.t.Errorf(format, args...)
	x.w.t.FailNow()
}

// poll records each call's terminal reply as it appears: a REPLIED origin
// operation is committed, A's DENIED reply (observed at the origin's
// carrier) is a rejection that consumed no slot.
func (x *r20) poll() {
	x.mu.Lock()
	defer x.mu.Unlock()
	for k, c := range x.calls {
		tc := &x.trace.Calls[k]
		if tc.Reply != nil {
			continue
		}
		if st, _ := x.origins[c.node].Status(c.op); st.State == origin.Replied {
			if st.NoEffect {
				x.fail("call %s replied without effect", tc.Attempt)
			}
			tc.Reply, tc.Returned = &sim.ConcurrentResult{Status: "committed", Code: "ok", Origin: tc.Origin, Object: c.object}, x.tick.Add(1)
		} else if code, ok := x.denied(c.op); ok {
			tc.Reply, tc.Returned = &sim.ConcurrentResult{Status: "rejected", Code: code, Origin: tc.Origin}, x.tick.Add(1)
		}
	}
}

// denied returns the oracle code of A's DENIED reply for op, if any.
func (x *r20) denied(op record.UUID) (string, bool) {
	x.n.mu.Lock()
	defer x.n.mu.Unlock()
	for _, c := range x.n.replies {
		if r, ok := c.Payload.(record.RequestReply); ok && r.Operation == op && r.State == 2 {
			if fsapi.Errno(r.Code) == fsapi.Exists {
				return "exists", true
			}
			x.fail("unexpected DENIED code %d", r.Code)
		}
	}
	return "", false
}

func (x *r20) pollLoop(stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		default:
		}
		x.poll()
		time.Sleep(100 * time.Microsecond)
	}
}

// readLoop issues a bounded mix of reads through node i's adapter.
func (x *r20) readLoop(i int, stop <-chan struct{}) {
	names := []string{"a", "b", "c", "shared"}
	for k := range 48 {
		select {
		case <-stop:
			return
		default:
		}
		switch b, ok := x.objects["b"]; {
		case k%4 == 1:
			x.readdir(i)
		case k%4 == 2:
			x.getattr(i)
		case k%4 == 3 && ok:
			x.read(i, b)
		default:
			x.lookup(i, names[k/4%len(names)])
		}
		time.Sleep(50 * time.Microsecond)
	}
}

// dispatch runs one adapter read and returns its probe code, A's reply serial
// and the result, with the global ordinals around the call. A read before
// A's first publication is refused (sequencer.ErrNoPublishedCut: a reply
// must name a selected certificate) and is recorded as unavailable.
func (x *r20) dispatch(i int, c fsapi.Command) (fsapi.Result, string, record.SelectedRef, [2]uint64) {
	c.Mount = x.volume
	invoked := x.tick.Add(1)
	r, err := x.adapters[i].Dispatch(x.w.t.Context(), roleOwner, c)
	at := [2]uint64{invoked, x.tick.Add(1)}
	cut := x.reads[i].last()
	switch {
	case err == nil:
		return r, "ok", cut, at
	case errors.Is(err, fsapi.NotFound):
		return r, "not_found", cut, at
	case errors.Is(err, fsapi.Permission):
		return r, "permission", cut, at
	case errors.Is(err, sequencer.ErrNoPublishedCut):
		return r, "unavailable", record.SelectedRef{}, at
	}
	x.fail("node %d %v: %v", i, c.Operation, err)
	return r, "", record.SelectedRef{}, at
}

// record appends one probe read; its cut is filled in by fillCuts. An
// unavailable read carries its reason and no probe.
func (x *r20) record(i int, at [2]uint64, p sim.ConcurrentProbe, cut record.SelectedRef) {
	p.Cred, p.CutKnown = roleOwner, true
	x.mu.Lock()
	defer x.mu.Unlock()
	read := sim.ConcurrentRead{ID: fmt.Sprintf("read:%d", len(x.trace.Reads)), Origin: x.origin(i), Invoked: at[0], Returned: at[1], Probe: &p}
	if p.Code == "unavailable" {
		read.Probe, read.Unavailable, read.Reason = nil, true, "A has published no cut yet"
	} else {
		x.probes = append(x.probes, r20Probe{index: len(x.trace.Reads), cut: cut})
	}
	x.trace.Reads = append(x.trace.Reads, read)
}

func (x *r20) lookup(i int, name string) (string, uint64) {
	r, code, cut, at := x.dispatch(i, fsapi.Command{Operation: fsapi.Lookup, Parent: x.root, Name: name})
	p := sim.ConcurrentProbe{Kind: "lookup", Path: x.path(name), Code: code}
	if code == "ok" {
		p.Fields = sim.ConcurrentIdentityField | sim.ConcurrentKindField | sim.ConcurrentModeField | sim.ConcurrentSizeField | sim.ConcurrentNlinkField
		p.Observed = observed(*r.Attr)
	}
	x.record(i, at, p, cut)
	return code, cut.Slot.Serial
}

func (x *r20) getattr(i int) {
	r, code, cut, at := x.dispatch(i, fsapi.Command{Operation: fsapi.Getattr, Object: x.root})
	p := sim.ConcurrentProbe{Kind: "getattr", Object: x.root, Code: code}
	if code == "ok" {
		p.Fields = sim.ConcurrentIdentityField | sim.ConcurrentKindField | sim.ConcurrentModeField | sim.ConcurrentNlinkField
		p.Observed = observed(*r.Attr)
	}
	x.record(i, at, p, cut)
}

func (x *r20) readdir(i int) {
	r, code, cut, at := x.dispatch(i, fsapi.Command{Operation: fsapi.Readdir, Object: x.root, Limit: 1024})
	p := sim.ConcurrentProbe{Kind: "readdir", Path: x.path("."), Code: code}
	for _, e := range r.Entries {
		p.Names = append(p.Names, sim.ConcurrentName{Path: x.path(e.Name), Object: e.Object})
	}
	x.record(i, at, p, cut)
}

func (x *r20) read(i int, object fsapi.ObjectID) {
	r, code, cut, at := x.dispatch(i, fsapi.Command{Operation: fsapi.Read, Object: object, Size: 16})
	x.record(i, at, sim.ConcurrentProbe{Kind: "read", Object: object, Length: 16, Code: code, Data: r.Data}, cut)
}

func observed(a fsapi.Attr) sim.ConcurrentObject {
	return sim.ConcurrentObject{ID: a.Object, Kind: a.Kind, Mode: a.Mode, Size: a.Size, Nlink: a.Nlink}
}

// cutReads records the cut of the last READ_REPLY an adapter received (the
// adapter returns only the result); fillCuts checks it against A's
// published history.
type cutReads struct {
	inner allorigin.Reads

	mu  sync.Mutex
	cut record.SelectedRef
}

func (c *cutReads) Serve(ctx context.Context, q record.NormalControl) (record.NormalControl, error) {
	r, err := c.inner.Serve(ctx, q)
	if p, ok := r.Payload.(record.ReadReply); err == nil && ok {
		c.mu.Lock()
		c.cut = p.Cut
		c.mu.Unlock()
	}
	return r, err
}

func (c *cutReads) last() record.SelectedRef {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cut
}

// diskGate blocks or delays A's journal appends (and with them their sync).
type diskGate struct {
	mu      sync.Mutex
	blocked chan struct{} // non-nil while blocked; closed to release
	waiting int
	pause   time.Duration
}

func newDiskGate() *diskGate { return &diskGate{} }

func (g *diskGate) block() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.blocked = make(chan struct{})
}

// delay releases a block; every later append waits d first.
func (g *diskGate) delay(d time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pause = d
	if g.blocked != nil {
		close(g.blocked)
		g.blocked = nil
	}
}

func (g *diskGate) open() { g.delay(0) }

func (g *diskGate) wait() {
	g.mu.Lock()
	ch, d := g.blocked, g.pause
	if ch != nil {
		g.waiting++
	}
	g.mu.Unlock()
	if ch != nil {
		<-ch
		g.mu.Lock()
		g.waiting--
		g.mu.Unlock()
	}
	time.Sleep(d)
}

// waitBlocked waits until an append is held at the gate.
func (g *diskGate) waitBlocked(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		g.mu.Lock()
		n := g.waiting
		g.mu.Unlock()
		if n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no append reached A's blocked journal")
		}
		time.Sleep(time.Millisecond)
	}
}

// gatedJournals passes every append of the journals it opens through gate.
type gatedJournals struct {
	inner Journals
	gate  *diskGate
}

func (j gatedJournals) Open(ctx context.Context, stream record.OriginStream) (origin.Source, uint64, error) {
	src, next, err := j.inner.Open(ctx, stream)
	if err != nil {
		return nil, 0, err
	}
	return gatedSource{inner: src, gate: j.gate}, next, nil
}

type gatedSource struct {
	inner origin.Source
	gate  *diskGate
}

func (s gatedSource) Append(ctx context.Context, frame []byte) (record.NormalRef, error) {
	s.gate.wait()
	return s.inner.Append(ctx, frame)
}
