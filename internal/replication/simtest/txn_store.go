package simtest

import (
	"cmp"
	"path"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/sim"
)

// txnEntry is one name: its target and entry revision.
type txnEntry struct {
	target   fsapi.ObjectID
	revision uint64
}

// txnObj is one home object. dir is a directory's own path.
type txnObj struct {
	kind     fsapi.Kind
	mode     uint16
	nlink    uint64
	data     []byte
	parent   fsapi.ObjectID
	revision uint64
	dir      sim.ConcurrentPath
}

// txnState is a two-volume namespace: every member's root, the directory
// "d" and the file "d/f" in the first volume at the baseline. Every object
// belongs to Owner.
type txnState struct {
	names     map[sim.ConcurrentPath]txnEntry
	revisions map[sim.ConcurrentPath]uint64
	objects   map[fsapi.ObjectID]*txnObj
}

// txnStore is A's logical view for the phase machine: the committed state,
// the staged installs of each transaction and the planner over them.
type txnStore struct {
	w         *TxnWorld
	committed *txnState
	staged    map[record.RequestID][]record.Redo
	published map[record.RequestID]bool
	plans     int
}

func newTxnStore(w *TxnWorld) *txnStore {
	st := &txnState{names: map[sim.ConcurrentPath]txnEntry{}, revisions: map[sim.ConcurrentPath]uint64{}, objects: map[fsapi.ObjectID]*txnObj{}}
	object := func(volume int, label string) fsapi.ObjectID {
		return fsapi.ObjectID{Home: w.Volumes[volume], Allocation: w.uuid("txn/object/" + label)}
	}
	add := func(p sim.ConcurrentPath, id fsapi.ObjectID, o *txnObj) {
		o.revision = 1
		if o.kind == fsapi.Directory {
			o.dir = p
		}
		st.names[p], st.revisions[p], st.objects[id] = txnEntry{target: id, revision: 1}, 1, o
	}
	rootA, rootB, d := object(0, "root-a"), object(1, "root-b"), object(0, "d")
	add(w.path(0, "."), rootA, &txnObj{kind: fsapi.Directory, mode: 0o777, nlink: 3})
	add(w.path(1, "."), rootB, &txnObj{kind: fsapi.Directory, mode: 0o777, nlink: 2})
	add(w.path(0, "d"), d, &txnObj{kind: fsapi.Directory, mode: 0o755, nlink: 2, parent: rootA})
	add(w.path(0, "d/f"), object(0, "f"), &txnObj{kind: fsapi.Regular, mode: 0o644, nlink: 1, data: []byte(BaselineData)})
	return &txnStore{w: w, committed: st, staged: map[record.RequestID][]record.Redo{}, published: map[record.RequestID]bool{}}
}

// view is one whole-closure observation of the state.
func (s *txnState) view(w *TxnWorld, cut []sim.ConcurrentIdentity) sim.ConcurrentView {
	v := sim.ConcurrentView{Generation: w.uuid("txn/trace"), CutKnown: true, Cut: slices.Clone(cut)}
	seen := map[fsapi.ObjectID]bool{}
	for p, e := range s.names {
		v.Names = append(v.Names, sim.ConcurrentName{Path: p, Object: e.target})
		if o := s.objects[e.target]; !seen[e.target] {
			seen[e.target] = true
			data := slices.Clone(o.data)
			if data == nil {
				data = []byte{}
			}
			v.Objects = append(v.Objects, sim.ConcurrentObject{ID: e.target, Kind: o.kind, Mode: o.mode, UID: Owner.UID, GID: Owner.GID, Nlink: o.nlink, Size: int64(len(data)), Data: data, Parent: o.parent})
		}
	}
	slices.SortFunc(v.Names, func(a, b sim.ConcurrentName) int {
		return cmp.Or(slices.Compare(a.Path.Volume[:], b.Path.Volume[:]), cmp.Compare(a.Path.Name, b.Path.Name))
	})
	slices.SortFunc(v.Objects, func(a, b sim.ConcurrentObject) int { return slices.Compare(a.ID.Allocation[:], b.ID.Allocation[:]) })
	return v
}

// child names an entry of a directory object.
func (s *txnState) child(parent fsapi.ObjectID, name string) sim.ConcurrentPath {
	p := s.objects[parent].dir
	p.Name = path.Join(p.Name, name)
	return p
}

func parentPath(p sim.ConcurrentPath) sim.ConcurrentPath {
	p.Name = path.Dir(p.Name)
	return p
}

// apply runs participant-local redo: entry edits, then object afterimages.
func (s *txnState) apply(redo record.Redo) {
	for _, e := range redo.Entries {
		p := s.child(e.Parent, e.Name)
		s.revisions[p] = e.After.Revision
		if e.After.Target == nil {
			delete(s.names, p)
			continue
		}
		s.names[p] = txnEntry{target: *e.After.Target, revision: e.After.Revision}
	}
	for _, e := range redo.Objects {
		o := s.objects[e.Object]
		o.mode, o.nlink, o.revision = e.After.Mode, e.After.Nlink, e.After.Revision
		if o.kind == fsapi.Regular && uint64(len(o.data)) < e.After.Size {
			o.data = append(o.data, make([]byte, e.After.Size-uint64(len(o.data)))...)
		}
	}
}

// permits checks Unix permission bits; every object belongs to Owner.
func permits(o *txnObj, c fsapi.Cred, bits uint16) bool {
	if c.UID == 0 {
		return true
	}
	shift := uint(0)
	if c.UID == Owner.UID {
		shift = 6
	} else if c.GID == Owner.GID || slices.Contains(c.Groups, Owner.GID) {
		shift = 3
	}
	return (o.mode>>shift)&bits == bits
}

// traverse requires every ancestor directory of p to exist and be
// searchable.
func (s *txnState) traverse(p sim.ConcurrentPath, c fsapi.Cred) fsapi.TransactionCode {
	for dir := parentPath(p); ; dir = parentPath(dir) {
		e, ok := s.names[dir]
		if !ok {
			return fsapi.MissingObject
		}
		if o := s.objects[e.target]; o.kind != fsapi.Directory {
			return fsapi.UnsupportedOperation
		} else if !permits(o, c, 1) {
			return fsapi.AccessDenied
		}
		if dir.Name == "." {
			return 0
		}
	}
}

// mutable requires p's parent directory to be reachable, writable and
// searchable.
func (s *txnState) mutable(p sim.ConcurrentPath, c fsapi.Cred) fsapi.TransactionCode {
	if code := s.traverse(p, c); code != 0 {
		return code
	}
	if !permits(s.objects[s.names[parentPath(p)].target], c, 3) {
		return fsapi.AccessDenied
	}
	return 0
}

func (s *txnState) metadata(id fsapi.ObjectID, nlink uint64, mode uint16, size uint64) record.ObjectEdit {
	o := s.objects[id]
	kind := uint8(1)
	if o.kind == fsapi.Directory {
		kind = 2
	}
	return record.ObjectEdit{Object: id, ExpectedRevision: o.revision, After: record.Metadata{Revision: o.revision + 1, Type: kind, UID: Owner.UID, GID: Owner.GID, Mode: mode, Size: size, Nlink: nlink}}
}

func endpointPath(e record.Endpoint) sim.ConcurrentPath {
	return sim.ConcurrentPath{Volume: e.Volume, Name: path.Join(e.Components...)}
}

// Plan resolves one rename or link once against the committed state, with
// the checks of the oracle's independent Unix model in the same order.
func (s *txnStore) Plan(_ record.TxnID, original record.OriginalRequest, creds record.Credentials) (origintxn.Plan, fsapi.TransactionCode) {
	s.plans++
	st, cred := s.committed, fsapi.Cred{UID: creds.UID, GID: creds.GID, Groups: creds.Groups}
	src, dst := endpointPath(original.Source), endpointPath(original.Destination)
	if code := st.traverse(src, cred); code != 0 {
		return origintxn.Plan{}, code
	}
	source, ok := st.names[src]
	if !ok {
		return origintxn.Plan{}, fsapi.MissingObject
	}
	if code := st.mutable(dst, cred); code != 0 {
		return origintxn.Plan{}, code
	}
	link := original.Operation == uint8(fsapi.Link)
	if _, occupied := st.names[dst]; occupied {
		if link || original.Replacement == uint8(fsapi.NoReplace) {
			return origintxn.Plan{}, fsapi.DestinationExists
		}
		return origintxn.Plan{}, fsapi.UnsupportedOperation
	}
	if link && st.objects[source.target].kind != fsapi.Regular {
		return origintxn.Plan{}, fsapi.UnsupportedOperation
	}
	if !link {
		if code := st.mutable(src, cred); code != 0 {
			return origintxn.Plan{}, code
		}
	}
	return s.plan(original, src, dst, source, link), 0
}

// plan builds the bound intent and each participant's redo: the source
// volume holds the object and, for a rename, loses the name; the
// destination volume gains the name of the foreign-home object.
func (s *txnStore) plan(original record.OriginalRequest, src, dst sim.ConcurrentPath, source txnEntry, link bool) origintxn.Plan {
	st := s.committed
	o := st.objects[source.target]
	srcParent, dstParent := st.names[parentPath(src)].target, st.names[parentPath(dst)].target
	nlink := o.nlink
	if link {
		nlink++
	}
	selected := []record.ObjectEdit{st.metadata(source.target, nlink, o.mode, uint64(len(o.data)))}
	target := source.target
	plan := origintxn.Plan{Participants: []record.UUID{src.Volume, dst.Volume}, Source: target, Redo: map[record.UUID]record.Redo{}}
	plan.Intent = record.Intent{Kind: 7, SelectedMetadata: selected, Arguments: record.Rename{SourceParent: srcParent, SourceName: path.Base(src.Name), Source: target,
		DestinationParent: dstParent, DestinationName: path.Base(dst.Name), Policy: original.Replacement}}
	home := record.Redo{Objects: selected}
	if link {
		plan.Intent = record.Intent{Kind: 4, SelectedMetadata: selected, Arguments: record.Link{Source: target, TargetParent: dstParent, TargetName: path.Base(dst.Name)}}
	} else {
		home.Entries = []record.EntryEdit{{Parent: srcParent, Name: path.Base(src.Name), Before: record.EntryState{Revision: source.revision, Target: &target}, After: record.EntryState{Revision: source.revision + 1}}}
	}
	plan.Redo[src.Volume] = home
	before := st.revisions[dst]
	plan.Redo[dst.Volume] = record.Redo{Entries: []record.EntryEdit{{Parent: dstParent, Name: path.Base(dst.Name), Before: record.EntryState{Revision: before}, After: record.EntryState{Revision: before + 1, Target: &target}}}}
	return plan
}

// Install stages one participant's protected install; nothing is visible.
func (s *txnStore) Install(id record.TxnID, _ record.UUID, redo record.Redo) {
	s.staged[id.Request] = append(s.staged[id.Request], redo)
}

// Publish makes every staged install of the transaction visible at once.
func (s *txnStore) Publish(id record.TxnID, _ uint64) {
	for _, redo := range s.staged[id.Request] {
		s.committed.apply(redo)
	}
	delete(s.staged, id.Request)
	if !s.published[id.Request] {
		s.published[id.Request] = true
		s.w.cut = append(s.w.cut, s.w.identity(id.Request.Number))
	}
}

// Discard drops the staging of an aborted transaction.
func (s *txnStore) Discard(id record.TxnID) { delete(s.staged, id.Request) }

// ordinaryPlan is one ordinary request resolved when A serves it: its
// mutation (nil when denied), the fixed result, the effect and the reply.
type ordinaryPlan struct {
	mutation *record.Mutation
	result   record.GrantResult
	apply    func()
	reply    sim.ConcurrentResult
}

// ordinary sends U to A, which serves it in one slot of the closure chain
// when the reservation is free and replies once the slot is protected.
func (w *TxnWorld) ordinary(c *TxnCall, plan func() ordinaryPlan) {
	w.org[c.Node].Own(c.op)
	identity := w.Trace.Calls[c.index].Identity
	w.post(c.Node, NodeA, "txn:ordinary", func() error {
		var p ordinaryPlan
		w.Seq.SubmitOrdinary(origintxn.Ordinary{Origin: w.launches[c.Node], Volume: w.Volumes[0], Operation: c.op,
			Build: func(h record.TxnSlot) (any, error) {
				if p = plan(); p.mutation == nil {
					return nil, nil
				}
				return w.grant(h, c.op, *p.mutation, p.result), nil
			},
			Done: func(committed bool, _ record.SelectedRef) {
				if committed {
					p.apply()
					w.cut = append(w.cut, identity)
				}
				w.ordinaryReply(c, p.reply)
			}})
		return nil
	})
}

func (w *TxnWorld) ordinaryReply(c *TxnCall, reply sim.ConcurrentResult) {
	reply.Origin = w.Origin(c.Node)
	w.post(NodeA, c.Node, "txn:ordinary-reply", func() error {
		tc := &w.Trace.Calls[c.index]
		tc.Reply, tc.Returned = &reply, w.next()
		return nil
	})
}

// grant is U's kind 3 grant for the header A reserved.
func (w *TxnWorld) grant(h record.TxnSlot, op record.UUID, m record.Mutation, result record.GrantResult) record.NormalGrant {
	w.internal++
	session := fsapi.SessionID{Principal: w.session.Principal, Anchor: w.Volumes[0], Nonce: w.uuid("txn/internal")}
	creds := record.Credentials{UID: Owner.UID, GID: Owner.GID, Groups: Owner.Groups}
	for i := range m.Authorizations {
		m.Authorizations[i].Credentials = creds
	}
	document := record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, ID: record.RequestID{Session: session, Number: w.internal}, NamespaceVolume: w.Volumes[0], View: w.uuid("txn/view"), Intent: m.Intent}}
	return record.NormalGrant{Authority: h.Authority, Slot: h.Slot, Predecessor: h.Predecessor, Baseline: h.Baseline, Origin: h.Origin, OriginLaunch: h.OriginLaunch, Recipient: h.Recipient,
		Operation: op, Document: document, Credentials: creds, Mutation: m, Result: result, NoEffectResult: h.NoEffectResult}
}

func (w *TxnWorld) ordinaryCall(attempt string, n Node, intent sim.ConcurrentIntent) *TxnCall {
	op := w.uuid("txn/op/" + attempt)
	c := w.call(attempt, n, sim.ConcurrentIdentity{Principal: "u", Operation: op}, intent)
	c.op = op
	return c
}

func (w *TxnWorld) authorization(id fsapi.ObjectID) []record.Authorization {
	return []record.Authorization{{Object: id, ObjectRevision: w.store.committed.objects[id].revision, View: w.uuid("txn/view"), PolicyRevision: 1}}
}

// Chmod submits an ordinary chmod of a first-volume name at node n.
func (w *TxnWorld) Chmod(attempt string, n Node, name string, mode uint16) *TxnCall {
	c := w.ordinaryCall(attempt, n, sim.ConcurrentIntent{Kind: "chmod", Source: w.path(0, name), Mode: mode})
	w.ordinary(c, func() ordinaryPlan {
		st := w.store.committed
		e, ok := st.names[w.path(0, name)]
		if !ok {
			return ordinaryPlan{reply: sim.ConcurrentResult{Status: "rejected", Code: "not_found"}}
		}
		o := st.objects[e.target]
		selected := []record.ObjectEdit{st.metadata(e.target, o.nlink, mode, uint64(len(o.data)))}
		redo := record.Redo{Objects: selected}
		m := record.Mutation{Intent: record.Intent{Kind: 10, Arguments: record.Setattr{Object: e.target, Mask: 1, Mode: &mode}, SelectedMetadata: selected}, Redo: redo, Authorizations: w.authorization(e.target)}
		return ordinaryPlan{mutation: &m, apply: func() { st.apply(redo) }, reply: sim.ConcurrentResult{Status: "committed", Code: "ok", Object: e.target}}
	})
	return c
}

// Write submits an ordinary write through a first-volume name at node n.
func (w *TxnWorld) Write(attempt string, n Node, name string, offset int64, data string) *TxnCall {
	c := w.ordinaryCall(attempt, n, sim.ConcurrentIntent{Kind: "write", Source: w.path(0, name), Offset: offset, Data: []byte(data)})
	w.ordinary(c, func() ordinaryPlan {
		st := w.store.committed
		e, ok := st.names[w.path(0, name)]
		if !ok {
			return ordinaryPlan{reply: sim.ConcurrentResult{Status: "rejected", Code: "not_found"}}
		}
		o := st.objects[e.target]
		size := max(uint64(len(o.data)), uint64(offset)+uint64(len(data)))
		selected := []record.ObjectEdit{st.metadata(e.target, o.nlink, o.mode, size)}
		redo := record.Redo{Objects: selected}
		m := record.Mutation{Intent: record.Intent{Kind: 8, Arguments: record.Write{Object: e.target, Offset: uint64(offset), Data: []byte(data)}, SelectedMetadata: selected}, Redo: redo, Authorizations: w.authorization(e.target)}
		apply := func() {
			st.apply(redo)
			copy(o.data[offset:], data)
		}
		reply := sim.ConcurrentResult{Status: "committed", Code: "ok", Object: e.target, Count: int64(len(data)), Offset: offset}
		return ordinaryPlan{mutation: &m, result: record.GrantResult{AcceptedBytes: uint64(len(data))}, apply: apply, reply: reply}
	})
	return c
}

// Barrier submits an ordinary closure barrier at node n: A captures its cut
// under the reservation, the body reaches the origin, and its DONE ends the
// barrier and the reservation.
func (w *TxnWorld) Barrier(attempt string, n Node) *TxnCall {
	c := w.ordinaryCall(attempt, n, sim.ConcurrentIntent{Kind: "barrier", Source: w.path(0, ".")})
	done := func() error {
		w.Seq.CompleteBarrier(c.op)
		w.ordinaryReply(c, sim.ConcurrentResult{Status: "committed", Code: "ok"})
		return nil
	}
	w.post(n, NodeA, "txn:barrier", func() error {
		w.Seq.SubmitBarrier(origintxn.Barrier{Operation: c.op, Captured: func(*record.SelectedRef, uint64) {
			c.captured = float64(len(w.Seq.Issued())) - 0.5
			w.barriers[attempt] = w.Read("barrier-" + attempt)
			w.post(NodeA, n, "txn:barrier-body", func() error {
				w.post(n, NodeA, "txn:barrier-done", done)
				return nil
			})
		}})
		return nil
	})
	return c
}

// BarrierView is the whole-closure cut a barrier captured.
func (w *TxnWorld) BarrierView(c *TxnCall) sim.ConcurrentView { return w.barriers[c.Attempt] }
