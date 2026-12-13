package local

import (
	"errors"
	"net/netip"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/emergency/gate"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	"git.buetow.org/homelabfs/internal/fsapi"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/transport"
)

// Sim E02 (Emergency.md "Planned validation and interruption outcomes"):
// survivor restart; old peers boot. Simulator evidence only.

// TestE02SurvivorRestartReplaysDurableOutcomes: the persisted generation and
// designated node win at boot, the protected outcomes are replayed exactly,
// unprotected work is retained as uncertain and never replayed, and the new
// launch's journal refuses frames of the old incarnation.
func TestE02SurvivorRestartReplaysDurableOutcomes(t *testing.T) {
	w := newWorld(t)
	j := w.activate()
	first, err := w.operation(j, 3)
	if err != nil {
		t.Fatal(err)
	}
	second, err := w.operation(j, 4)
	if err != nil {
		t.Fatal(err)
	}
	synced, err := w.write(j, 5) // durable bytes, never protected
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Sync(bg); err != nil {
		t.Fatal(err)
	}
	oldFrame := w.mutation(6) // written, never synced
	if _, err := j.Append(bg, oldFrame); err != nil {
		t.Fatal(err)
	}

	d := w.relaunch()
	if d.Outcome != gate.RecoveringEmergency || d.Generation != id(0x23) || d.Designated != id(nodeA) {
		t.Fatalf("boot decision %+v", d)
	}
	j, r, err := Restart(bg, w.config(), d, w.ctlBytes)
	if err != nil {
		t.Fatal(err)
	}
	w.j = j
	if r.Generation != id(0x23) || r.Designated != id(nodeA) || len(r.Selections) != 1 || r.Selections[0] != w.selRef {
		t.Fatalf("replayed identity %+v", r)
	}
	if len(r.Outcomes) != 2 || r.Outcomes[0] != first || r.Outcomes[1] != second {
		t.Fatalf("replayed outcomes %+v, want %+v %+v", r.Outcomes, first, second)
	}
	if len(r.Uncertain) != 2 || !sameRef(r.Uncertain[1], synced) {
		t.Fatalf("uncertain %+v", r.Uncertain)
	}
	if _, ok := j.Completed(synced); ok {
		t.Fatal("unprotected operation replayed as complete")
	}
	if got, ok := j.Completed(second.Target); !ok || got != second {
		t.Fatalf("replayed completion %+v, %v", got, ok)
	}
	// A frame of the old incarnation carries no right in the new launch's
	// journal. (The old launch's own handle is not fenced by this package:
	// excluding the old process is the fence evidence's job.)
	if _, err := j.Append(bg, oldFrame); !errors.Is(err, ErrIncarnation) {
		t.Fatalf("old incarnation's frame: %v", err)
	}
	third, err := w.operation(j, 7)
	if err != nil {
		t.Fatal(err)
	}
	if third.Index != 3 || third.Target.Frame.Position.Sequence != second.Proof.Frame.Position.Sequence+2 {
		t.Fatalf("third completion %+v", third)
	}
	_, r, err = w.restart()
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Outcomes) != 3 || r.Outcomes[2] != third || len(r.Uncertain) != 0 {
		t.Fatalf("second restart %+v", r)
	}
}

func sameRef(a, b em.RecordRef) bool {
	x, errA := a.Encode(em.Minor20)
	y, errB := b.Encode(em.Minor20)
	return errA == nil && errB == nil && string(x) == string(y)
}

func unlinkAll(t *testing.T, w *world, dir string) int {
	t.Helper()
	names, err := listDir(bg, w.disk, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if err := w.disk.Unlink(bg, dir+"/"+n); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.disk.SyncDir(bg, dir); err != nil {
		t.Fatal(err)
	}
	return len(names)
}

func plant(t *testing.T, w *world, name string) {
	t.Helper()
	if err := w.disk.Mkdir(bg, "applied", 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := w.disk.Open(bg, name, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(bg, []byte("applied tree"), 0); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestE02RestartNeverUsesAShorterStreamOrAnAppliedTree: with the witness
// naming two protected outcomes, a journal that lost its last proof, all
// frames or the selected manifest refuses, whatever applied state exists,
// and the refusal changes nothing on disk.
func TestE02RestartNeverUsesAShorterStreamOrAnAppliedTree(t *testing.T) {
	prepare := func(t *testing.T) (*world, Completion) {
		w := newWorld(t)
		j := w.activate()
		if _, err := w.operation(j, 3); err != nil {
			t.Fatal(err)
		}
		second, err := w.operation(j, 4)
		if err != nil {
			t.Fatal(err)
		}
		plant(t, w, "applied/tree")
		return w, second
	}
	t.Run("last proof lost", func(t *testing.T) {
		w, second := prepare(t)
		name := framesDir + "/" + hexName(second.Proof.Frame.SHA256)
		if err := w.disk.Unlink(bg, name); err != nil {
			t.Fatal(err)
		}
		if err := w.disk.SyncDir(bg, framesDir); err != nil {
			t.Fatal(err)
		}
		w.disk.reset()
		if _, _, err := w.restart(); !errors.Is(err, ErrShortStream) {
			t.Fatalf("restart: %v", err)
		}
		if n := w.disk.count(); n != 0 {
			t.Fatalf("refused restart wrote: %v", w.disk.log)
		}
	})
	t.Run("all frames lost", func(t *testing.T) {
		w, _ := prepare(t)
		if n := unlinkAll(t, w, framesDir); n != 6 {
			t.Fatalf("%d frames", n)
		}
		if _, _, err := w.restart(); !errors.Is(err, ErrShortStream) {
			t.Fatalf("restart: %v", err)
		}
	})
	t.Run("manifest lost", func(t *testing.T) {
		w, _ := prepare(t)
		if err := w.disk.Unlink(bg, objectsDir+"/"+hexName(w.selRef.SHA256)); err != nil {
			t.Fatal(err)
		}
		if err := w.disk.SyncDir(bg, objectsDir); err != nil {
			t.Fatal(err)
		}
		if _, _, err := w.restart(); !errors.Is(err, ErrManifest) {
			t.Fatalf("restart: %v", err)
		}
	})
	t.Run("witness lost", func(t *testing.T) {
		w, _ := prepare(t)
		w.control = newFaultFS(t)
		if _, _, err := w.restart(); !errors.Is(err, ErrWitness) {
			t.Fatalf("restart: %v", err)
		}
	})
	t.Run("witness of another journal", func(t *testing.T) {
		w, _ := prepare(t)
		other := newWorld(t)
		oj := other.activate()
		for op := byte(8); op < 11; op++ {
			if _, err := other.operation(oj, op); err != nil {
				t.Fatal(err)
			}
		}
		w.control = other.control
		if _, _, err := w.restart(); !errors.Is(err, ErrShortStream) {
			t.Fatalf("restart: %v", err)
		}
	})
	t.Run("corrupt witness", func(t *testing.T) {
		w, _ := prepare(t)
		f, err := w.control.Open(bg, witnessName, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(bg, []byte{0xff}, 20); err != nil {
			t.Fatal(err)
		}
		if err := f.Sync(bg); err != nil {
			t.Fatal(err)
		}
		if _, _, err := w.restart(); !errors.Is(err, ErrWitness) {
			t.Fatalf("restart: %v", err)
		}
	})
}

// TestE02RestartBindsTheBootDecision: only the boot gate's designated
// current launch restarts the journal, under the persisted generation.
func TestE02RestartBindsTheBootDecision(t *testing.T) {
	w := newWorld(t)
	j := w.activate()
	if _, err := w.operation(j, 3); err != nil {
		t.Fatal(err)
	}
	d := w.relaunch()
	for _, o := range []gate.Outcome{gate.Refuse, gate.Normal, gate.Barred} {
		bad := d
		bad.Outcome = o
		if _, _, err := Restart(bg, w.config(), bad, w.ctlBytes); !errors.Is(err, ErrNotDesignated) {
			t.Fatalf("outcome %v: %v", o, err)
		}
	}
	stale := w.config()
	stale.Launch = launchOf(1)
	if _, _, err := Restart(bg, stale, d, w.ctlBytes); !errors.Is(err, ErrIncarnation) {
		t.Fatalf("previous launch: %v", err)
	}
	c := w.ctl()
	c.Generation = id(0x24)
	b, err := em.EncodeControlObject(c, em.Minor20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Restart(bg, w.config(), d, b); !errors.Is(err, ErrLineage) {
		t.Fatalf("control other than the boot decision's: %v", err)
	}
	ref, err := registry.ObjectRefOf(b)
	if err != nil {
		t.Fatal(err)
	}
	other := d
	other.Control, other.Generation = ref, id(0x24)
	if _, _, err := Restart(bg, w.config(), other, b); !errors.Is(err, ErrLineage) {
		t.Fatalf("another generation over this witness: %v", err)
	}
	if _, _, err := Restart(bg, w.config(), d, w.ctlBytes); err != nil {
		t.Fatal(err)
	}
}

// crashCase runs one protected operation, a second operation that crashes
// at storage step n of one disk, a restart and a third operation.
func crashCase(t *testing.T, onControl bool, n int) {
	w := newWorld(t)
	j := w.activate()
	first, err := w.operation(j, 3)
	if err != nil {
		t.Fatal(err)
	}
	target := w.disk
	if onControl {
		target = w.control
	}
	target.arm(n, errCrash)
	done, err := w.operation(j, 4)
	if err == nil {
		t.Fatalf("step %d: operation survived the crash: %+v", n, done)
	}
	j, r, err := w.restart()
	if err != nil {
		t.Fatalf("step %d: restart: %v", n, err)
	}
	if len(r.Outcomes) == 0 || r.Outcomes[0] != first {
		t.Fatalf("step %d: protected outcome lost: %+v", n, r.Outcomes)
	}
	switch len(r.Outcomes) {
	case 1:
		// Not protected: at most its frames survive, as uncertain.
		if len(r.Uncertain) > 2 {
			t.Fatalf("step %d: uncertain %+v", n, r.Uncertain)
		}
	case 2:
		// The proof was durable before the crash: replayed, not uncertain.
		if r.Outcomes[1].Index != 2 || len(r.Uncertain) != 0 {
			t.Fatalf("step %d: replay %+v", n, r)
		}
		if !onControl {
			t.Fatalf("step %d: a crash on the journal disk left a durable proof", n)
		}
	default:
		t.Fatalf("step %d: outcomes %+v", n, r.Outcomes)
	}
	want := len(r.Outcomes) + 1
	next, err := w.operation(j, 5)
	if err != nil || next.Index != uint64(want) {
		t.Fatalf("step %d: operation after restart: %+v, %v", n, next, err)
	}
	_, r, err = w.restart()
	if err != nil || len(r.Outcomes) != want || r.Outcomes[want-1] != next || len(r.Uncertain) != 0 {
		t.Fatalf("step %d: second restart %+v, %v", n, r, err)
	}
}

// TestE02CrashAfterEachSyncBoundary crashes the survivor at every storage
// step of an operation (every write, file sync, directory sync and the
// witness publication). No acknowledged outcome is ever lost, nothing
// unprotected is replayed, and the journal keeps working after restart.
func TestE02CrashAfterEachSyncBoundary(t *testing.T) {
	diskSteps, controlSteps := operationSteps(t)
	for n := 1; n <= diskSteps; n++ {
		crashCase(t, false, n)
	}
	for n := 1; n <= controlSteps; n++ {
		crashCase(t, true, n)
	}
	// A crash right after the reply: the outcome is replayed.
	w := newWorld(t)
	j := w.activate()
	done, err := w.operation(j, 3)
	if err != nil {
		t.Fatal(err)
	}
	_, r, err := w.restart()
	if err != nil || len(r.Outcomes) != 1 || r.Outcomes[0] != done {
		t.Fatalf("replay after reply: %+v, %v", r, err)
	}
}

// TestE02CrashWithRandomLoss replays under random data and namespace loss:
// whatever survives, every acknowledged outcome is replayed in order.
func TestE02CrashWithRandomLoss(t *testing.T) {
	for seed := uint64(1); seed <= 40; seed++ {
		w := newWorld(t)
		for _, d := range []*faultFS{w.disk, w.control} {
			s, err := newRandomSimulator(seed)
			if err != nil {
				t.Fatal(err)
			}
			d.Simulator = s
		}
		j := w.activate()
		var acked []Completion
		for round := 0; round < 3; round++ {
			for op := byte(3); op < 6; op++ {
				done, err := w.operation(j, op+byte(round)*8)
				if err != nil {
					t.Fatalf("seed %d: %v", seed, err)
				}
				acked = append(acked, done)
			}
			if _, err := w.write(j, 0x60+byte(round)); err != nil { // unsynced tail
				t.Fatal(err)
			}
			var r Replayed
			var err error
			j, r, err = w.restart()
			if err != nil {
				t.Fatalf("seed %d round %d: restart: %v", seed, round, err)
			}
			if len(r.Outcomes) != len(acked) {
				t.Fatalf("seed %d round %d: %d outcomes, %d acknowledged", seed, round, len(r.Outcomes), len(acked))
			}
			for i := range acked {
				if r.Outcomes[i] != acked[i] {
					t.Fatalf("seed %d round %d: outcome %d differs", seed, round, i)
				}
			}
		}
	}
}

func ident(node, incarnation byte) cluster.Identity {
	return cluster.Identity{Cluster: fsapi.UUID(id(1)), Node: fsapi.UUID(id(node)), Incarnation: fsapi.UUID(id(incarnation))}
}

func clusterConfig() cluster.Config {
	f := func(b byte) fsapi.UUID { return fsapi.UUID(id(b)) }
	return cluster.Config{Cluster: f(1), Revision: 1, Nodes: []cluster.Node{
		{ID: f(nodeA), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.2")}},
		{ID: f(nodeB), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.3")}},
		{ID: f(nodeC), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr("127.0.0.4")}},
	}, Volumes: []cluster.Volume{{ID: f(0x11), History: cluster.History{Generation: f(6), Configuration: f(7), Epoch: 1, CoordinatorTerm: 1},
		Members: []cluster.Member{{Node: f(nodeA), Role: cluster.Primary}, {Node: f(nodeB), Role: cluster.Sync}, {Node: f(nodeC), Role: cluster.Async}}}}}
}

type allowAll struct{}

func (allowAll) Check(cluster.Identity, transport.Frame, transport.Direction) error { return nil }

type pins map[fsapi.UUID]fsapi.UUID

func (p pins) Revoke(fsapi.UUID) {}
func (p pins) ExpectIncarnation(node, incarnation fsapi.UUID) error {
	p[node] = incarnation
	return nil
}

// TestE02OldPeersAreRefusedAndDoNotAutojoin: after the survivor's restart
// the deny policy is the persisted Control's. An old peer that reads the
// registry boots barred, one that restores its old control is refused as a
// rollback, none can restart the survivor's journal, and a peer that
// decided "normal" from old state alone still gets no session and no frame
// from the survivor.
func TestE02OldPeersAreRefusedAndDoNotAutojoin(t *testing.T) {
	w := newWorld(t)
	j := w.activate()
	if _, err := w.operation(j, 3); err != nil {
		t.Fatal(err)
	}
	enrolled := w.ctl()
	enrolled.Revision, enrolled.Phase, enrolled.Current, enrolled.Evidence = 1, em.PhaseEnrolled, nil, nil
	enrolled.Previous, enrolled.Plan, enrolled.Approval = nil, nil, nil
	oldControl, err := em.EncodeControlObject(enrolled, em.Minor20)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.restart(); err != nil {
		t.Fatal(err)
	}

	for _, node := range []byte{nodeB, nodeC} {
		self := em.NodeLaunch{Node: id(node), Incarnation: id(node + 1), Launch: id(node + 2)}
		ev := gate.BootEvidence{Self: self, Cluster: id(1), Members: members(), Minor: em.Minor20,
			Control: w.ctlBytes, Guard: registry.Guard{Revision: w.revision}}
		d := gate.Decide(ev)
		if d.Outcome != gate.Barred || d.Generation != id(0x23) || d.Designated != id(nodeA) {
			t.Fatalf("peer %x with the current registry: %+v", node, d)
		}
		cfg := w.config()
		cfg.Launch = self
		if _, _, err := Restart(bg, cfg, d, w.ctlBytes); !errors.Is(err, ErrNotDesignated) {
			t.Fatalf("barred peer restarts the journal: %v", err)
		}
		// Old state: the pre-emergency Control against a newer witness.
		ev.Control, ev.Witness = oldControl, d.Witness
		if d := gate.Decide(ev); d.Outcome != gate.Refuse || !errors.Is(d.Err, gate.ErrRollback) {
			t.Fatalf("peer %x with restored old control: %+v", node, d)
		}
		// Old state and no witness: the peer believes it is normal.
		ev.Witness = gate.Witness{}
		believed := gate.Decide(ev)
		if believed.Outcome != gate.Normal {
			t.Fatalf("peer %x from old state alone: %+v", node, believed)
		}
		if _, _, err := Restart(bg, cfg, believed, oldControl); !errors.Is(err, ErrNotDesignated) {
			t.Fatalf("peer %x restarts from old state: %v", node, err)
		}
	}

	// The survivor's deny policy after restart comes from the same Control.
	f := func(b byte) fsapi.UUID { return fsapi.UUID(id(b)) }
	cur := launchOf(w.launch)
	a, err := gate.New(gate.Config{Local: ident(nodeA, cur.Incarnation[0]), Peers: []fsapi.UUID{f(nodeB), f(nodeC)}, Normal: allowAll{}})
	if err != nil {
		t.Fatal(err)
	}
	closed := pins{}
	mirror := &coord.Policy{Format: 1, Registry: clusterConfig(), Mode: coord.Emergency, EmergencyGeneration: f(0x23), ServingNode: f(nodeA)}
	if err := a.Install(gate.Policy{Minor: em.Minor20, Control: w.ctlBytes, Mirror: mirror}, closed); err != nil {
		t.Fatal(err)
	}
	if a.Mode() != gate.EmergencyMode {
		t.Fatalf("mode %v after restart", a.Mode())
	}
	for _, node := range []byte{nodeB, nodeC} {
		if closed[f(node)] != fsapi.UUID(gate.BarredIncarnation) {
			t.Fatalf("peer %x is not pinned to the barred incarnation: %x", node, closed[f(node)])
		}
		for _, kind := range []transport.Kind{transport.Data, transport.Accepted, transport.Receipt, transport.Need} {
			in := transport.Frame{Kind: kind, Class: transport.Control, Session: f(0xc0), Connection: f(0xc1),
				Source: f(node), SourceIncarnation: f(node + 1), Destination: f(nodeA), DestinationIncarnation: fsapi.UUID(cur.Incarnation),
				Correlation: f(0xc2), Binding: f(0x77)}
			if err := a.Check(ident(node, node+1), in, transport.Incoming); !errors.Is(err, gate.ErrDenied) {
				t.Fatalf("peer %x kind %v admitted: %v", node, kind, err)
			}
		}
	}
}
