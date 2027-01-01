package survey

import (
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// The nodes: A sequences, B is the owner partner, C the third replica, O an origin
// outside of the replicas.
const (
	nA = iota
	nB
	nC
	nO
	nodes
)

func uid(b byte) record.UUID {
	var id record.UUID
	for i := range id {
		id[i] = b
	}
	return id
}

func launchOf(n int) record.Launch {
	return record.Launch{Node: uid(byte(0x44 + 0x22*n)), Incarnation: uid(byte(0x45 + 0x22*n))}
}

func authority() record.NormalAuthority {
	r := []record.UUID{launchOf(nA).Node, launchOf(nB).Node, launchOf(nC).Node}
	return record.NormalAuthority{Cluster: uid(1), Registry: uid(2), RegistryRevision: 1, RecoveryGeneration: uid(3), Closure: uid(4), ManifestVersion: 1,
		Admitted:  append(slices.Clone(r), launchOf(nO).Node),
		Volumes:   []record.NormalVolume{{Volume: uid(0x11), Generation: uid(0x22), Configuration: uid(0x33), Epoch: 7, Replicas: r}},
		Sequencer: launchOf(nA), OwnerPartner: launchOf(nB), FenceLineage: []record.Hash{sha256.Sum256([]byte("lineage"))}}
}

func streamOf(n int) record.OriginStream {
	return record.OriginStream{Cluster: uid(1), Volume: uid(0x11), Generation: uid(0x22), Configuration: uid(0x33), Epoch: 7, Origin: launchOf(n).Node, Journal: uid(byte(0xb0 + n))}
}

func object() record.ObjectID {
	return record.ObjectID{Home: uid(0x11), Allocation: record.UUID{0x77, 0x77, 0x77, 0x77, 0x77, 0x77, 0x47, 0x77, 0x87, 0x77, 0x77, 0x77, 0x77, 0x77, 0x77, 0x77}}
}

func mutation() record.Mutation {
	tm := record.Time{Seconds: -1}
	md := record.Metadata{Revision: 4, Type: 1, UID: 1000, GID: 1000, Mode: 0o644, Size: 5, Nlink: 1, Atime: tm, Mtime: tm, Ctime: tm}
	edits := []record.ObjectEdit{{Object: object(), ExpectedRevision: 3, After: md}}
	return record.Mutation{
		Intent:         record.Intent{Kind: 8, Arguments: record.Write{Object: object(), Offset: 2, Data: []byte{0, 255, 65}}, SelectedMetadata: edits},
		Redo:           record.Redo{Objects: edits},
		Authorizations: []record.Authorization{{Object: object(), ObjectRevision: 3, View: uid(0x58), PolicyRevision: 1, Credentials: record.Credentials{UID: 1000, GID: 1000, Groups: []uint32{1000}}}},
	}
}

// frame is one frame of a journal, and what it proves to somebody who reads it: for each
// node how far that one's journal was durable, and the highest slot that was selected.
type frame struct {
	raw      []byte
	ref      record.NormalRef
	proves   [nodes]uint64
	selected uint64
}

// node is one node: its journal, of which the first synced frames are on its disk, and its
// copies of the others'.
type node struct {
	journal []frame
	synced  int
	copies  [nodes][]frame
	mark    string
}

// write is one client operation through origin.
type write struct {
	origin  int
	serial  uint64
	grant   frame
	choice  uint64 // its number in the origin's journal; 0 without one
	commit  bool
	acked   bool
	allowed bool // a cut may lose it: nothing that is left can show it
}

// history is a run of the protocol with real frames. A grant names its selected
// predecessor, so only the last write can be without a choice.
type history struct {
	t      testing.TB
	r      *rand.Rand
	auth   record.NormalAuthority
	hash   record.Hash
	nodes  [nodes]node
	writes []*write
	last   *record.SelectedRef
	lives  [nodes]record.Launch // the launch of each node now
	over   []record.Launch      // and those before (returns_test.go)
	second bool                 // the choice of O counts only once B or C has confirmed it (no_copy_test.go)
	opens  bool                 // the promise names a first frame, as under a successor whose leader has no certificate
}

func newHistory(t testing.TB, seed uint64) *history { return newHistoryOf(t, seed, authority()) }

func newHistoryOf(t testing.TB, seed uint64, a record.NormalAuthority) *history {
	h := &history{t: t, r: rand.New(rand.NewPCG(seed, 4)), auth: a}
	var err error
	if h.hash, err = record.NormalAuthorityHash(h.auth); err != nil {
		t.Fatal(err)
	}
	for n := range nodes {
		h.lives[n] = launchOf(n)
	}
	return h
}

// put appends a frame to n's journal in memory.
func (h *history) put(n int, payload any, f frame) frame {
	h.t.Helper()
	d := &h.nodes[n]
	raw, err := record.EncodeNormal(record.NormalRecord{Stream: streamOf(n), Sequence: uint64(len(d.journal) + 1), Operation: uid(byte(0x90 + len(h.writes)%16)), Creator: h.lives[n], Observed: record.Time{Seconds: 1}, Payload: payload})
	if err != nil {
		h.t.Fatalf("encode %T: %v", payload, err)
	}
	if f.ref, err = record.NormalReference(raw); err != nil {
		h.t.Fatal(err)
	}
	f.raw = raw
	d.journal = append(d.journal, f)
	return f
}

func (h *history) sync(n int) { h.nodes[n].synced = len(h.nodes[n].journal) }

func proof(n int, through uint64) (p [nodes]uint64) {
	p[n] = through
	return p
}

// write runs one operation through steps of its phases: 1 grant, 2 fragment, 3 choice,
// 4 the selection in A's memory, 5 the result, which is the acknowledgement.
func (h *history) write(origin int, commit bool, steps int) {
	h.t.Helper()
	w := &write{origin: origin, serial: uint64(len(h.writes) + 1), commit: commit}
	h.writes = append(h.writes, w)
	m := nA
	if origin == nA {
		m = nB
	}
	slot := record.OrderedSlot{Authority: h.hash, Sequencer: launchOf(nA), Serial: w.serial}
	g := record.NormalGrant{Authority: h.auth, Slot: slot, Predecessor: h.last, Baseline: sha256.Sum256([]byte("baseline")), Origin: streamOf(origin), OriginLaunch: h.lives[origin],
		Recipient: launchOf(m), Operation: uid(byte(0x90 + len(h.writes)%16)), Document: document(), Credentials: record.Credentials{UID: 1000, GID: 1000, Groups: []uint32{1000}},
		Mutation: mutation(), Result: record.GrantResult{AcceptedBytes: 3}, NoEffectResult: record.GrantResult{Code: 1}}
	w.grant = h.put(nA, g, frame{selected: w.serial - 1})
	if steps < 2 {
		return
	}
	fragment := h.put(origin, record.OriginFragment{GrantBytes: w.grant.raw}, frame{selected: w.serial - 1})
	h.sync(origin)
	accept := func(phase uint8, target record.NormalRef, through uint64) frame {
		return h.put(m, record.MemoryAcceptance{Grant: w.grant.ref, Slot: slot, Origin: streamOf(origin), Recipient: launchOf(m), Phase: phase, Target: target, DurableThrough: through,
			Dependencies: []record.NormalRef{target}}, frame{proves: proof(origin, through)})
	}
	prepared := accept(1, w.grant.ref, 0)
	if steps < 3 {
		return
	}
	h.decides(w, g, fragment.ref, prepared.ref, steps, accept)
}

// decides runs the steps of w from its choice on, by the launch that its origin has now.
func (h *history) decides(w *write, g record.NormalGrant, fragment, prepared record.NormalRef, steps int, accept func(uint8, record.NormalRef, uint64) frame) {
	h.t.Helper()
	origin, commit, slot := w.origin, w.commit, g.Slot
	c := record.OriginChoice{Grant: w.grant.ref, Slot: slot, Choice: 2, Fragment: []record.NormalRef{fragment}}
	if commit {
		c.Choice, c.Prepared = 1, &prepared
	}
	choice := h.put(origin, c, frame{})
	h.sync(origin)
	w.choice = choice.ref.Sequence
	if h.second && origin == nO && (steps >= 4 || h.r.IntN(2) == 0) {
		to := nB + h.r.IntN(2)
		h.allTo(nO, to)
		h.checkpoint(to, nO)
	}
	if steps < 4 {
		return
	}
	accepted := accept(2, choice.ref, w.choice)
	s := h.put(nA, record.SlotSelection{Grant: w.grant.ref, Slot: slot, Predecessor: h.last, Outcome: c.Choice, Choice: choice.ref, Acceptance: accepted.ref, Volumes: []record.UUID{uid(0x11)}},
		frame{proves: proof(origin, w.choice), selected: w.serial})
	h.last = &record.SelectedRef{Slot: slot, Certificate: s.ref}
	if steps < 5 {
		return
	}
	v := g.NoEffectResult
	if commit {
		v = g.Result
	}
	result := h.put(origin, record.NormalResult{Grant: w.grant.ref, Selected: *h.last, Value: v}, frame{selected: w.serial})
	h.sync(origin)
	w.acked = commit
	if h.r.IntN(2) == 0 {
		accept(3, result.ref, result.ref.Sequence)
	}
}

func document() record.RequestDocument {
	id := record.RequestID{Session: fsapi.SessionID{Principal: record.Principal{Realm: uid(0x11), Subject: "u"}, Anchor: uid(0x22), Nonce: uid(9)}, Number: 1}
	return record.RequestDocument{Class: 2, Internal: &record.InternalRequest{Version: 1, ID: id, NamespaceVolume: uid(0x11), View: uid(0x55), Intent: mutation().Intent}}
}

// copyTo lets node to receive frames of from's disk, and perhaps checkpoint them.
func (h *history) copyTo(from, to int, checkpoint bool) {
	c, d := &h.nodes[from], &h.nodes[to]
	have := len(d.copies[from])
	if have >= c.synced {
		return
	}
	for _, f := range c.journal[have : have+1+h.r.IntN(c.synced-have)] {
		f.proves[from] = max(f.proves[from], f.ref.Sequence)
		d.copies[from] = append(d.copies[from], f)
	}
	if checkpoint {
		h.checkpoint(to, from)
	}
}

// checkpoint makes n note durably how far its copy of from goes.
func (h *history) checkpoint(n, from int) {
	copied := h.nodes[n].copies[from]
	if len(copied) == 0 {
		return
	}
	last := copied[len(copied)-1].ref
	h.put(n, record.NormalFrontier{Stream: last.Stream, Received: last.Sequence, Durable: last.Sequence,
		Sources: []record.SourceCoverage{{Stream: last.Stream, Holder: launchOf(n), Through: last.Sequence, Last: last}}}, frame{proves: proof(from, last.Sequence)})
	h.sync(n)
}

// run is a random history: writes, copies and syncs of A's ledger, up to a last write that
// can stop at any phase.
func (h *history) run() {
	for i, n := 0, 1+h.r.IntN(5); i <= n; i++ {
		steps := 5
		if i == n && h.r.IntN(2) == 0 {
			steps = 1 + h.r.IntN(5)
		}
		h.write(h.r.IntN(nodes), h.r.IntN(5) > 0, steps)
		for range h.r.IntN(4) {
			from, to := h.r.IntN(nodes), h.r.IntN(nC+1)
			if from != to {
				h.copyTo(from, to, h.r.IntN(2) == 0)
			}
		}
		if h.r.IntN(3) == 0 {
			h.sync(nA)
		}
		if h.r.IntN(3) == 0 {
			h.sync(nB)
		}
	}
}

// crash loses the memory of every node. A copy can have been applied and trimmed before;
// then only the checkpoint is left of it.
func (h *history) crash() {
	for n := range h.nodes {
		for from := range h.nodes[n].copies {
			if h.r.IntN(3) == 0 {
				h.nodes[n].copies[from] = nil
			}
		}
		h.nodes[n].journal = h.nodes[n].journal[:h.nodes[n].synced]
	}
}

// loseEnd takes synced frames from the end of n's own journal, and with back also from its
// copies, as a disk does that was set back. With goOn n then writes other frames.
func (h *history) loseEnd(n int, back, goOn bool) {
	d := &h.nodes[n]
	if len(d.journal) == 0 {
		return
	}
	lost := 1 + h.r.IntN(len(d.journal))
	d.journal = slices.Clone(d.journal[:len(d.journal)-lost])
	d.synced = len(d.journal)
	for from := range d.copies {
		if back && len(d.copies[from]) > 0 {
			d.copies[from] = d.copies[from][:h.r.IntN(len(d.copies[from])+1)]
		}
	}
	if goOn {
		for range 1 + h.r.IntN(lost+2) {
			h.put(n, record.NormalFrontier{Stream: streamOf((n + 1) % nodes)}, frame{})
		}
		h.sync(n)
	}
}

// judge says of each acknowledged write whether something that is left shows it: its
// choice where it was, or a frame on another disk that proves that it was there.
func (h *history) judge() {
	for _, w := range h.writes {
		own := h.nodes[w.origin].journal
		shown := w.choice > 0 && uint64(len(own)) >= w.choice && own[w.choice-1].ref.Kind == record.NormalChoiceKind || h.nodes[w.origin].mark != ""
		for n, d := range h.nodes {
			for from, frames := range append(slices.Clone(d.copies[:]), d.journal) {
				for _, f := range frames {
					shown = shown || f.selected >= w.serial || n != w.origin && f.proves[w.origin] >= w.choice || from == w.origin && f.ref.Sequence >= w.choice
				}
			}
		}
		w.allowed = !shown
	}
}

func (h *history) promise() record.TransitionPromise {
	kind := uint16(record.NormalPromiseKind)
	if h.opens {
		kind = record.NormalOpen
	}
	return record.TransitionPromise{Transition: uid(0x70), PredecessorAuthority: h.hash, RegistryRevision: 2, Epoch: 8, Term: 1,
		Exclusions: []record.NormalRef{{Stream: streamOf(nB), Sequence: 1, Creator: launchOf(nB), Kind: kind}}}
}

// disk is n's disk as its reader hands it in. B lives: the histories in which A had clients of its own say it by themselves
// (lostWorld).
func (h *history) disk(n int) Disk {
	d := h.nodes[n]
	out := Disk{Reporter: h.lives[n], Lifetimes: []record.Launch{h.lives[n]}, LostRAM: n != nB, Mark: d.mark}
	for _, l := range h.over {
		if l.Node == launchOf(n).Node {
			out.Lifetimes = append(out.Lifetimes, l)
		}
	}
	for from, frames := range append(slices.Clone(d.copies[:]), d.journal) {
		if from == nodes {
			from = n
		}
		if len(frames) > 0 {
			j := Journal{Stream: streamOf(from)}
			for _, f := range frames {
				j.Frames = append(j.Frames, f.raw)
			}
			out.Journals = append(out.Journals, j)
		}
	}
	return out
}

func (h *history) reports() []Report {
	h.t.Helper()
	var out []Report
	for n := range nodes {
		r, err := Seal(h.auth, h.promise(), h.disk(n))
		if err != nil {
			h.t.Fatal(err)
		}
		if r.Disk.Unread != "" {
			h.t.Fatalf("node %d: %s", n, r.Disk.Unread)
		}
		out = append(out, r)
	}
	return out
}

func (h *history) attempt() Attempt {
	return Attempt{Authority: h.auth, Promise: h.promise(), Excluded: slices.Clone(h.over)}
}

// lost says which acknowledged write d takes for one without effect: by its slot, or by a
// cut that ends before it.
func (h *history) lost(d selection.Decision) string {
	if !d.Ready() {
		return ""
	}
	for _, w := range h.writes {
		if !w.acked || w.allowed {
			continue
		}
		i := slices.IndexFunc(d.Cut, func(s selection.Slot) bool { return s.Serial == w.serial })
		if i < 0 || d.Cut[i].Outcome != selection.OutcomeCommit {
			return fmt.Sprintf("the acknowledged write %d through node %d has no effect", w.serial, w.origin)
		}
	}
	return ""
}
