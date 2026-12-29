package normalnode

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// endedJournal is what one ended lifetime of C left behind.
type endedJournal struct {
	launch record.Launch
	stream record.OriginStream
	frames [][]byte
}

// restartsC ends C's process and starts C again as the daemon does: another
// incarnation and a fresh journal, under the same authority. A has every
// frame of the ended journal. The new journal is on a disk of its own,
// since a daemon with earlier data does not serve clients yet.
func (w *retireWorld) restartsC(incarnation byte) endedJournal {
	t := w.t
	t.Helper()
	w.copies.feedAll()
	was := endedJournal{launch: w.nodes[roleC].launch, stream: w.copies.streamOfC(), frames: w.copies.journal(roleC)}
	for _, i := range []int{roleA, roleC} {
		w.nodes[i].r.CloseSession(w.ac)
	}
	if err := w.clients[roleC].Close(); err != nil {
		t.Fatal(err)
	}
	w.net.settle()
	next := record.Launch{Node: was.launch.Node, Incarnation: id(incarnation)}
	n := w.launchC(next, id(incarnation+1))
	for _, i := range []int{roleA, roleB} {
		if err := w.nodes[i].r.ExpectIncarnation(next); err != nil {
			t.Fatal(err)
		}
	}
	n.startClient()
	w.clients[roleC] = n.client
	t.Cleanup(func() { _ = n.client.Close() })
	w.ac = w.net.open(roleA, roleC)
	if s := w.copies.streamOfC(); s == was.stream || was.launch == next {
		t.Fatal("C goes on in the journal of its earlier lifetime")
	}
	return was
}

// launchC puts a node with empty state in C's place (newClientWorldLimited).
func (w *retireWorld) launchC(l record.Launch, journal record.UUID) *Node {
	t := w.t
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewReplication(l, nil)
	if err != nil {
		t.Fatal(err)
	}
	carrier, err := NewSessionCarrier(CarrierConfig{Replication: r, Observe: w.net.observe, Planner: w.net.plan})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = carrier.Close() })
	rc := RoleConfig{Trust: allowChecks{}, Journals: SegmentJournals{Backend: disk}, Carrier: carrier, Journal: journal, PermissionView: w.view,
		Budget: viewBudget(t), Limits: w.nodes[roleA].r.roles.cfg.Limits, Committed: EmptyBaseline{Limits: storeLimits, MaxBytes: 1 << 20, Shared: true}}
	n := &Node{repl: r, carrier: carrier, journal: disk}
	cfg, err := n.prepareClient(ReplicationConfig{Roles: &rc, Carrier: &CarrierOptions{}, Client: &ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, Retirement: true}})
	if err != nil {
		t.Fatal(err)
	}
	carrier.planner, carrier.observe = cfg.Carrier.Planner, cfg.Carrier.Observe
	if w.nodes[roleA].r.roles.cfg.runs != nil {
		withRuns(cfg.Roles) // as its peers have
	}
	if err := r.AttachRoles(*cfg.Roles); err != nil {
		t.Fatal(err)
	}
	if err := r.Install(w.authority); err != nil {
		t.Fatal(err)
	}
	if err := n.refuseEarlierData(t.Context(), w.authority); err != nil {
		t.Fatal(err)
	}
	w.nodes[roleC].launch, w.nodes[roleC].r = l, r
	w.net.carriers[roleC], w.hosts[roleC], w.disks[roleC] = carrier, n, disk
	return n
}

// A node that restarts within the suffix writes its later publications to
// another journal. Both belong to the history that B rebuilds.
func TestBootstrapOriginRestartsInSuffix(t *testing.T) {
	w, b, own, _, _ := review4m5PinWorld(t, 6701)
	w.writes(roleC, "after1")
	was := w.restartsC(171)
	w.writes(roleC, "after2")
	r, in := bootstrapInput(t, w, b, own, 3, was)
	first, second := in.Published.Claims[0].Stage, in.Published.Claims[1].Stage
	if first.OriginLaunch != was.launch || first.Origin != was.stream || second.OriginLaunch != w.nodes[roleC].launch || second.Origin != w.copies.streamOfC() {
		t.Fatal("wanted two lifetimes of C in the suffix")
	}
	restoresAll(t, w, r, in)
}

// A node that restarted before the cut has two journals in it, each with
// frames. Only the later one goes on after the cut.
func TestBootstrapOriginRestartedBeforeCut(t *testing.T) {
	w := &coveredWorld{retireWorld: newRetireWorld(t, 6702, 3)}
	w.disk = w.copies.disk
	w.again()
	w.fed(3) // slot 2 is C's
	was := w.restartsC(173)
	w.fed(2) // slot 4 is C's, from its new lifetime
	w.mustPass(w.p)
	stopProducer(t, w.p)
	b, own := w.nodes[roleB].r, newStoreDisk(t, vfs.Config{})
	b.roles.cfg.runs, b.roles.cfg.Journals = &runsConfig{}, NewSharedJournals(own, trimLimits)
	w.writes(roleC, "after1")
	w.writes(roleC, "after2")
	r, in := bootstrapInput(t, w, b, own, 5, was)
	cuts, err := closureCuts(t.Context(), w.disk, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	through := map[record.OriginStream]uint64{}
	for _, sc := range cuts {
		through[sc.Stream] = sc.Through
	}
	if through[was.stream] == 0 || through[w.copies.streamOfC()] == 0 {
		t.Fatal("wanted frames of both lifetimes of C in the cut")
	}
	restoresAll(t, w, r, in)
}

func restoresAll(t *testing.T, w *coveredWorld, r *receiver.Receiver, in receiver.RestoreInput) {
	t.Helper()
	s, err := BootstrapReplica(t.Context(), r, in)
	if err != nil {
		t.Fatal(err)
	}
	w.sameAsA(s)
	if end := s.Frontiers().Visible; end == nil || *end != in.Published.Through || len(s.Claims()) != 2 {
		t.Fatal("lost published claims")
	}
}
