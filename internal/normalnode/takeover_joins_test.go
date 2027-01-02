package normalnode

// The join records and the floors of three nodes over TCP on the loopback (task ad5, T12;
// docs/spec/Takeover/11-broker-process.md, "The join record at the nodes"). A is node 3, B is node 4 and C is node 2.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

type fenceWorld struct {
	t     *testing.T
	rig   *exclusiontest.Rig
	port  uint16
	hosts map[byte]*heldNode
	stop  map[byte]func()
	nodes []byte // those after 4 keep no copy
}

func newFenceWorld(t *testing.T) *fenceWorld {
	t.Helper()
	return newFenceWorldOf(t, 2, 3, 4)
}

func newFenceWorldOf(t *testing.T, nodes ...byte) *fenceWorld {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.2:0") // the nodes have one port, as in a cluster
	if err != nil {
		t.Fatal(err)
	}
	port := netip.MustParseAddrPort(l.Addr().String()).Port()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	var ids []record.UUID
	for _, m := range nodes {
		ids = append(ids, id(m))
	}
	return &fenceWorld{t: t, nodes: nodes, rig: exclusiontest.New(t, id(1), ids...), port: port, hosts: map[byte]*heldNode{}, stop: map[byte]func(){}}
}

// host is the disk and the configuration of node m.
func (w *fenceWorld) host(m byte) *heldNode {
	w.t.Helper()
	if h := w.hosts[m]; h != nil {
		return h
	}
	h := newHeldNode(w.t, &TakeoverOptions{Pause: time.Nanosecond, Fence: &FenceOptions{Allowlist: w.rig.Allowlist, Guest: w.rig.Guest(id(m)).Target}})
	if err := os.WriteFile(filepath.Join(h.cfg.ControlDir, "node.json"), fmt.Appendf(nil, `{"format_version":1,"node_id":%q}`, id(m).String()), 0o600); err != nil {
		w.t.Fatal(err)
	}
	for _, n := range w.nodes[3:] {
		h.auth.Admitted = append(slices.Clone(h.auth.Admitted), id(n))
		raw, err := record.EncodeNormalAuthority(h.auth)
		if err = errors.Join(err, os.WriteFile(h.cfg.Replication.AuthorityFile, raw, 0o600)); err != nil {
			w.t.Fatal(err)
		}
	}
	c := cluster.Config{Cluster: id(1), Revision: 1}
	for _, n := range w.nodes {
		c.Nodes = append(c.Nodes, cluster.Node{ID: id(n), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, n})}})
	}
	h.cfg.Node, h.cfg.Loader = id(m), loader{c}
	x := &h.cfg.Transport
	x.Local, x.Normal, x.Takeover, x.MaxConnections = netip.AddrPortFrom(c.Nodes[m-2].Addresses[0], w.port), true, true, 8
	x.Limits.Message, x.Limits.Bytes = 1<<20, 4<<20
	w.hosts[m] = h
	return h
}

// start begins a launch of node m, which answers its peers until stop[m].
func (w *fenceWorld) start(m byte) *Node {
	w.t.Helper()
	n := w.host(m).start()
	ctx, end := context.WithCancel(w.t.Context())
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = n.ServeTakeovers(ctx, slog.New(slog.DiscardHandler), TakeoverHooks{})
	}()
	w.stop[m] = func() {
		end()
		<-served
		if err := n.Close(); err != nil {
			w.t.Error(err)
		}
	}
	w.t.Cleanup(w.stop[m])
	return n
}

// older is a build that does not know the asks: it ends the session.
func (w *fenceWorld) older(n *Node) {
	go func() {
		for {
			s, err := n.Transport().AcceptTakeover(w.t.Context())
			if err != nil {
				return
			}
			_, _ = s.Receive(w.t.Context())
			_ = s.Close()
		}
	}()
}

func (w *fenceWorld) installs(n *Node) {
	w.t.Helper()
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		w.t.Fatal(ok, err)
	}
}

// waits: the node installs nothing for want of a join record, and says why.
func (w *fenceWorld) waits(n *Node, says string) {
	w.t.Helper()
	ok, err := n.InstallAuthority()
	h, held := n.Held()
	if ok || !held || h.Reason != HeldJoin || !errors.Is(err, ErrNoJoin) || !strings.Contains(err.Error(), says) {
		w.t.Fatalf("installed %v, held %v by %s: %v", ok, held, h.Reason, err)
	}
	if s := n.AdminNotInstalled(); s.Reason != HeldJoin || !strings.Contains(s.Needs, "one other node") {
		w.t.Fatalf("%+v", s)
	}
}

func (w *fenceWorld) joins(n *Node) []participant.Join {
	w.t.Helper()
	all, err := n.takeover.fence.joins.Joins(w.t.Context(), w.hosts[2].hash())
	if err != nil {
		w.t.Fatal(err)
	}
	return all
}

func (w *fenceWorld) joinOf(n *Node, m byte) participant.Join {
	return participant.Join{Authority: w.hosts[2].hash(), Daemon: n.repl.local, Guest: w.rig.Guest(id(m)).Target, Generation: n.repl.local.Incarnation}
}

// No install goes through, whoever makes it, before one other node has the record. One is enough, whichever.
func TestNoRightBeforeTheJoinRecord(t *testing.T) {
	for _, other := range []byte{3, 4} {
		w := newFenceWorld(t)
		n := w.start(2)
		w.waits(n, "node "+id(3).String())
		w.waits(n, "node "+id(4).String())
		if err := n.repl.install(t.Context(), w.hosts[2].auth); !errors.Is(err, ErrNoJoin) || n.repl.Installed() {
			t.Fatal("an install that asks nobody:", err)
		}
		if got := w.joins(n); !slices.Equal(got, []participant.Join{w.joinOf(n, 2)}) {
			t.Fatalf("at the node itself: %+v", got)
		}
		p := w.start(other)
		w.installs(n)
		if got := w.joins(p); !slices.Contains(got, w.joinOf(n, 2)) {
			t.Fatalf("at the other one: %+v", got)
		}
	}
}

// A record is of one launch: the next one of the same guest has its own, and the old one stays at both nodes.
func TestEachLaunchHasItsJoinRecord(t *testing.T) {
	w := newFenceWorld(t)
	w.start(4)
	first := w.start(2)
	w.installs(first)
	old := w.joinOf(first, 2)
	w.stop[2]()
	w.stop[4]()
	second := w.start(2)
	w.waits(second, "")
	b := w.start(4)
	w.installs(second)
	for _, n := range []*Node{second, b} {
		if got := w.joins(n); !slices.Contains(got, old) || !slices.Contains(got, w.joinOf(second, 2)) {
			t.Fatalf("%+v", got)
		}
	}
	// Under another authority this launch has other rights.
	next := w.hosts[2].auth
	next.RegistryRevision++
	hash, err := record.NormalAuthorityHash(next)
	if err != nil {
		t.Fatal(err)
	}
	if err := second.takeover.fence.mayHaveRights(hash); !errors.Is(err, ErrNoJoin) {
		t.Fatal(err)
	}
	if err := errors.Join(second.join(t.Context(), next, hash), second.takeover.fence.mayHaveRights(hash)); err != nil {
		t.Fatal(err)
	}
	if got, err := b.takeover.fence.joins.Joins(t.Context(), hash); err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
}

// A peer that cannot keep the record is a wait with a name, and nothing is installed.
func TestAPeerThatKeepsNoJoinRecord(t *testing.T) {
	t.Run("an older build", func(t *testing.T) {
		w := newFenceWorld(t)
		w.older(w.host(4).start())
		w.waits(w.start(2), "a build that does not know the question")
	})
	t.Run("without the settings", func(t *testing.T) {
		w := newFenceWorld(t)
		w.host(4).cfg.Replication.Takeover.Fence = nil
		p := w.start(4)
		if !p.repl.Installed() || p.takeover.fence != nil {
			t.Fatal("a node without the option is held")
		}
		if _, err := os.Stat(filepath.Join(w.hosts[4].cfg.ControlDir, participant.JoinDirectory)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("it has a directory for join records:", err)
		}
		w.waits(w.start(2), participant.NoFence)
	})
	t.Run("another allowlist", func(t *testing.T) {
		w := newFenceWorld(t)
		w.host(4).cfg.Replication.Takeover.Fence.Allowlist = exclusiontest.New(t, id(1), id(4)).Allowlist
		w.hosts[4].cfg.Replication.Takeover.Fence.Guest.VM = exclusiontest.ID(1, 1)
		w.start(4)
		w.waits(w.start(2), "does not have the guest")
	})
	t.Run("another record of the launch", func(t *testing.T) {
		w := newFenceWorld(t)
		n, p := w.start(2), w.start(4)
		j := w.joinOf(n, 2)
		j.Guest.Launch.Launch = id(99)
		if err := p.takeover.fence.joins.Keep(t.Context(), j, nil); err != nil {
			t.Fatal(err)
		}
		w.waits(n, "another join record")
	})
}

// A node takes a join record only from the launch that it is about, and says nothing to a node outside of its authority.
func TestWhoseJoinRecordANodeTakes(t *testing.T) {
	w := newFenceWorld(t)
	c, b := w.start(2), w.start(4)
	good := w.joinOf(c, 2)
	h := record.ControlHeader{Authority: good.Authority, Sender: c.repl.local}
	for what, x := range map[string]struct {
		edit  func(*record.ControlHeader, *participant.Join)
		state uint8
	}{
		"its own":              {nil, record.FenceTold},
		"of another launch":    {func(_ *record.ControlHeader, j *participant.Join) { j.Daemon.Incarnation = id(50) }, record.FenceNotSaid},
		"of another authority": {func(h *record.ControlHeader, _ *participant.Join) { h.Authority[0]++ }, record.FenceNotSaid},
		"of a stranger":        {func(h *record.ControlHeader, _ *participant.Join) { h.Sender.Node = id(5) }, record.FenceRefused},
	} {
		h, j := h, good
		if x.edit != nil {
			x.edit(&h, &j)
		}
		raw, err := participant.EncodeJoin(id(1), j)
		if err != nil {
			t.Fatal(err)
		}
		if got := b.tellFence(t.Context(), h, record.FenceAsk{What: record.FenceJoin, Bytes: raw}); got.State != x.state {
			t.Errorf("%s: %+v", what, got)
		}
	}
	if got := w.joins(b); len(got) > 2 { // its own and that of c
		t.Fatalf("%+v", got)
	}
}

func (w *fenceWorld) route(n *Node) TakeoverRoute { return n.takeover.fence.route }

// pair are the nodes of two hosts as an attempt names them.
func (w *fenceWorld) pair(i, j int) [2]record.Launch {
	return [2]record.Launch{{Node: id(byte(i))}, {Node: id(byte(j))}}
}

// B and C each find every launch that had a right, also with A gone and after restarts. It is an error if one of the two does not
// say its records.
func TestTheRunsOfBothNodesOfThePair(t *testing.T) {
	w := newFenceWorld(t)
	a, b, first := w.start(3), w.start(4), w.start(2)
	for _, n := range []*Node{a, b, first} {
		w.installs(n)
	}
	// A leads an attempt that gives B up, or C (tasks n15 and hb5): it reads its own records and those of the other one that stays, and the lost
	// one's is at one of the two.
	for _, beside := range []int{2, 4} {
		if got, err := a.TakeoverRuns(w.route(a))(t.Context(), w.hosts[2].auth, w.pair(3, beside)); err != nil || len(got) != 3 {
			t.Fatalf("at A beside %d: %+v, %v", beside, got, err)
		}
	}
	if got, err := b.TakeoverRuns(w.route(b))(t.Context(), w.hosts[2].auth, w.pair(3, 2)); err == nil {
		t.Fatalf("at a node that is given up: %+v", got)
	}
	want := []participant.Join{w.joinOf(a, 3), w.joinOf(b, 4), w.joinOf(first, 2)}
	w.stop[3]()
	w.stop[2]()
	c := w.start(2)
	w.installs(c)
	want = append(want, w.joinOf(c, 2))
	runs := func(n *Node) ([]exclusion.Run, error) {
		return n.TakeoverRuns(w.route(n))(t.Context(), w.hosts[2].auth, w.pair(4, 2))
	}
	for _, n := range []*Node{b, c} {
		got, err := runs(n)
		if err != nil || len(got) != len(want) {
			t.Fatalf("%+v, %v", got, err)
		}
		for _, j := range want {
			if !slices.ContainsFunc(got, func(r exclusion.Run) bool {
				return r.Daemon == j.Daemon && r.Guest == j.Guest && slices.Equal(r.Generations, []record.UUID{j.Generation}) && len(r.Views) == 0
			}) {
				t.Fatalf("no %+v in %+v", j, got)
			}
		}
	}
	other := w.joinOf(a, 3)
	other.Daemon.Incarnation = id(50)
	differs := other
	differs.Guest.Launch.Launch = id(51)
	if err := errors.Join(b.takeover.fence.joins.Keep(t.Context(), other, nil), c.takeover.fence.joins.Keep(t.Context(), differs, nil)); err != nil {
		t.Fatal(err)
	}
	if got, err := runs(c); !errors.Is(err, participant.ErrJoinConflict) {
		t.Fatalf("two records of one launch: %+v, %v", got, err)
	}
	w.stop[4]()
	if got, err := runs(c); err == nil || !strings.Contains(err.Error(), "the join records of node "+id(4).String()) {
		t.Fatalf("the other one is away: %+v, %v", got, err)
	}
}

// A daemon that was started again in its guest says of each one before it that it is over, here and to the other node. It says it of none in
// another launch of the guest, and of none whose start its control root does not have: that one ran somewhere else.
func TestWhatADaemonSaysOfTheOnesBeforeIt(t *testing.T) {
	w := newFenceWorld(t)
	b, first := w.start(4), w.start(2)
	w.installs(b)
	w.installs(first)
	one := w.joinOf(first, 2)
	w.stop[2]()
	second := w.start(2)
	w.installs(second)
	w.stop[2]()
	c := w.start(2)
	w.installs(c)
	ended := func(n *Node, m byte) []record.UUID {
		t.Helper()
		got, err := n.TakeoverEnded(w.route(n))(t.Context(), w.hosts[2].auth, id(m))
		if err != nil {
			t.Fatal(err)
		}
		var out []record.UUID
		for _, r := range got {
			if r.Daemon.Node != id(m) || r.Guest != w.rig.Guest(id(m)).Target {
				t.Fatalf("%+v", r)
			}
			out = append(out, r.Daemon.Incarnation)
		}
		return out
	}
	elsewhere, older := one, one
	elsewhere.Daemon.Incarnation, elsewhere.Generation = id(50), id(50)
	older.Daemon.Incarnation, older.Generation, older.Guest.Launch.Launch = id(51), id(51), id(52)
	if err := errors.Join(c.takeover.fence.joins.Keep(t.Context(), elsewhere, nil), c.takeover.fence.joins.Keep(t.Context(), older, nil)); err != nil {
		t.Fatal(err)
	}
	for _, n := range []*Node{b, c} {
		if got := ended(n, 2); len(got) != 2 || !slices.Contains(got, one.Daemon.Incarnation) || !slices.Contains(got, second.Identity().Incarnation) {
			t.Fatal(got)
		}
		if got := ended(n, 4); len(got) != 0 {
			t.Fatal(got)
		}
	}
	w.stop[4]()
	if got, err := c.TakeoverEnded(w.route(c))(t.Context(), w.hosts[2].auth, id(4)); err == nil {
		t.Fatal("the other node is away:", got)
	}
}

// With one node gone for good the floor of the third one is enough, but only by the word of a person, and not while the node that is called
// gone answers. If the third one has none, the guests have to be new too.
func TestAFloorWithOneNodeGone(t *testing.T) {
	w := newFenceWorld(t)
	c, b, a := w.start(2), w.start(4), w.start(3)
	vm := w.rig.Guest(id(3)).Target.VM
	settle := func(n *Node, words FloorWords) error {
		return n.TakeoverSettleFloors(w.route(n))(t.Context(), words)
	}
	for _, m := range []byte{2, 9} { // itself, and no node of the authority
		if err := settle(c, FloorWords{New: true, Gone: id(m)}); !errors.Is(err, ErrNotGone) {
			t.Fatal(m, err)
		}
	}
	if err := settle(c, FloorWords{New: true, Gone: a.Identity().Node}); !errors.Is(err, ErrNotGone) {
		t.Fatal("it answers:", err)
	}
	w.stop[3]()
	gone := FloorWords{Gone: id(3)}
	if err := settle(c, FloorWords{New: true}); err == nil || errors.Is(err, participant.ErrFloorLost) {
		t.Fatal("nobody said that it is gone:", err)
	}
	if err := settle(c, gone); !errors.Is(err, participant.ErrNoFloor) {
		t.Fatal("the third one has none either:", err)
	}
	if err := settle(b, FloorWords{New: true, Gone: id(3)}); err != nil {
		t.Fatal(err)
	}
	signed := w.stopped(3)
	if err := b.takeover.fence.floors.Keep(t.Context(), vm, signed); err != nil {
		t.Fatal(err)
	}
	if err := settle(c, gone); err != nil {
		t.Fatal(err)
	}
	if raw, err := c.takeover.fence.floors.Floor(t.Context(), vm); err != nil || !slices.Equal(raw, signed) {
		t.Fatal("not that of the third one:", err)
	}
}

// stopped is what the broker signs about a stop of the guest of node m.
func (w *fenceWorld) stopped(m byte) []byte {
	w.t.Helper()
	g := w.rig.Guest(id(m)).Target
	raw, err := codec.SignRecordedStop(codec.RecordedStop{Question: codec.StopQuestion{Run: id(80), Attempt: id(81), Promise: record.Hash{1}, Nonce: record.Hash{2}, Target: g}, AllowlistSHA256: record.Hash{1},
		Guard: codec.GuardBinding{Guard: codec.GuardID(g.VM), Revision: 3, SHA256: record.Hash{4}}, History: codec.History{Length: 1, SHA256: record.Hash{5}},
		Proof: record.Hash{6}, Present: []codec.GuestViews{{Target: g}}, Evidence: "x"}, w.rig.Key)
	if err != nil {
		w.t.Fatal(err)
	}
	return raw
}

// A guest that is new to all three gets its floor from a person's word, and from nothing else. After that the floor of the other node
// is read and raised by messages, with the errors of its store.
func TestTheFloorsOfTheOtherNode(t *testing.T) {
	w := newFenceWorld(t)
	nodes := map[byte]*Node{2: w.start(2), 3: w.start(3)}
	settle := func(m byte, isNew bool) error {
		return nodes[m].TakeoverSettleFloors(w.route(nodes[m]))(t.Context(), FloorWords{New: isNew})
	}
	vm := w.rig.Guest(id(3)).Target.VM
	if err := settle(2, true); err == nil || errors.Is(err, participant.ErrFloorLost) {
		t.Fatal("one node is away, and it can have a floor:", err)
	}
	nodes[4] = w.start(4)
	if err := settle(2, false); !errors.Is(err, participant.ErrNoFloor) {
		t.Fatal("nobody said that the guests are new:", err)
	}
	if err := errors.Join(settle(2, true), settle(2, true), settle(3, true)); err != nil {
		t.Fatal(err)
	}
	if err := settle(4, false); err != nil { // both others have one by now
		t.Fatal(err)
	}
	far := func(m byte) exclusion.Floors {
		f, err := nodes[2].TakeoverFloors(w.route(nodes[2]))(id(m))
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	signed := w.stopped(3)
	for _, m := range []byte{2, 4} {
		if raw, err := far(m).Floor(t.Context(), vm); err != nil || len(raw) != 0 {
			t.Fatal(m, raw, err)
		}
		if err := far(m).Keep(t.Context(), vm, signed); err != nil {
			t.Fatal(m, err)
		}
		if raw, err := far(m).Floor(t.Context(), vm); err != nil || !slices.Equal(raw, signed) {
			t.Fatal(m, err)
		}
	}
	if err := far(4).Keep(t.Context(), vm, signed[:len(signed)-1]); err == nil {
		t.Fatal("nobody signed that")
	}

	w.stop[3]() // and its floors are taken away
	if err := os.RemoveAll(filepath.Join(w.hosts[3].cfg.ControlDir, participant.FloorDirectory)); err != nil {
		t.Fatal(err)
	}
	nodes[3] = w.start(3)
	if _, err := far(3).Floor(t.Context(), vm); !errors.Is(err, participant.ErrNoFloor) {
		t.Fatal(err)
	}
	if err := far(3).Keep(t.Context(), vm, signed); !errors.Is(err, participant.ErrFloorLost) {
		t.Fatal("a floor began by itself:", err)
	}
	if err := settle(3, false); err != nil {
		t.Fatal(err)
	}
	if raw, err := far(3).Floor(t.Context(), vm); err != nil || !slices.Equal(raw, signed) {
		t.Fatal("not the higher one of both others:", err)
	}
}

// A person's word that a guest is new is refused once the broker signed anything about it.
func TestAGuestWithAFloorIsNotNew(t *testing.T) {
	w := newFenceWorld(t)
	c, _, b := w.start(2), w.start(3), w.start(4)
	vm := w.rig.Guest(id(3)).Target.VM
	for _, g := range w.rig.Guests {
		if err := b.takeover.fence.floors.Settle(t.Context(), g.Target.VM, [2][]byte{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.takeover.fence.floors.Keep(t.Context(), vm, w.stopped(3)); err != nil {
		t.Fatal(err)
	}
	if err := c.TakeoverSettleFloors(w.route(c))(t.Context(), FloorWords{New: true}); !errors.Is(err, ErrNotNew) {
		t.Fatal(err)
	}
	if _, err := c.takeover.fence.floors.Floor(t.Context(), vm); !errors.Is(err, participant.ErrNoFloor) {
		t.Fatal(err)
	}
}

// What cannot be a node with a fence broker does not start.
func TestAFenceThatIsNotOfThisNode(t *testing.T) {
	for what, edit := range map[string]func(*TakeoverOptions){
		"no allowlist":              func(o *TakeoverOptions) { o.Fence.Allowlist = nil },
		"the guest of another node": func(o *TakeoverOptions) { o.Fence.Guest.Launch.Node = id(3) },
		"an unknown guest":          func(o *TakeoverOptions) { o.Fence.Guest.VM = id(70) },
		"no launch":                 func(o *TakeoverOptions) { o.Fence.Guest.Launch.Launch = record.UUID{} },
		"a mounted front end":       func(o *TakeoverOptions) { o.FrontEnd = true },
		"another cluster": func(o *TakeoverOptions) {
			o.Fence.Allowlist = exclusiontest.New(t, id(9), id(2), id(3), id(4)).Allowlist
		},
	} {
		w := newFenceWorld(t)
		h := w.host(2)
		edit(h.cfg.Replication.Takeover)
		if n, err := Start(t.Context(), h.cfg); err == nil {
			_ = n.Close()
			t.Errorf("%s: it starts", what)
		}
	}
	n := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond}).start()
	_, runs := n.TakeoverRuns(TakeoverRoute{})(t.Context(), record.NormalAuthority{}, [2]record.Launch{})
	_, creators := n.TakeoverCreators()(t.Context(), record.NormalAuthority{})
	_, floors := n.TakeoverFloors(TakeoverRoute{})(id(2))
	for _, err := range []error{runs, creators, floors, n.TakeoverSettleFloors(TakeoverRoute{})(t.Context(), FloorWords{New: true})} {
		if !errors.Is(err, ErrNoFence) {
			t.Error(err)
		}
	}
}

// Beside a disk that does not return each ask ends in its time, and so does the end of the node.
func TestAnAskBesideAStoreThatHangs(t *testing.T) {
	w := newFenceWorld(t)
	c := w.start(2)
	f := c.takeover.fence
	f.place <- struct{}{}
	ctx, end := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer end()
	h := record.ControlHeader{Authority: w.hosts[2].hash(), Sender: record.Launch{Node: id(4), Incarnation: id(40)}}
	if got := c.tellFence(ctx, h, record.FenceAsk{What: record.FenceJoins}); got.State != record.FenceNotSaid {
		t.Fatalf("%+v", got)
	}
	if err := f.end(time.Now().Add(10 * time.Millisecond)); !errors.Is(err, ErrFenceHangs) {
		t.Fatal(err)
	}
	<-f.place
	if err := errors.Join(f.end(time.Now().Add(time.Second)), f.end(time.Now().Add(time.Second))); err != nil {
		t.Fatal(err)
	}
	if got := c.tellFence(t.Context(), h, record.FenceAsk{What: record.FenceJoins}); got.State != record.FenceNotSaid {
		t.Fatalf("behind the end: %+v", got)
	}
}
