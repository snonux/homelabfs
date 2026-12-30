package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

// oldTakeovers is the store of takeovers of one node of the world, as its removal sees it.
type oldTakeovers struct {
	d    *lockedTakeovers
	role int
}

func (o oldTakeovers) DropOld(ctx context.Context, successor record.Hash) error {
	o.d.mu.Lock()
	defer o.d.mu.Unlock()
	return o.d.on(o.d.disks[o.role], func(s *keepstore.Takeovers) error { return s.DropOld(ctx, successor) })
}

// newEndedWorld is a cutWorld whose nodes remove old takeovers too.
func newEndedWorld(t *testing.T, seed uint64) *cutWorld {
	t.Helper()
	w := newCutWorld(t, seed, vfs.Lose)
	w.edit = func(m int, c *startsConfig) {
		if m == roleA || m == roleB {
			c.old = oldTakeovers{w.takeovers, m}
		}
	}
	return w
}

// under are the files of journals and copies with the epoch of a on a disk.
func (w *cutWorld) under(disk *vfs.Simulator, a record.NormalAuthority) (names []string) {
	w.t.Helper()
	epoch := fmt.Sprintf("/e%020d/", a.Volumes[0].Epoch)
	w.files(disk, ".", func(name string) bool {
		if strings.Contains(name, epoch) {
			names = append(names, name)
		}
		return false
	}, nil)
	return names
}

// inTrash are the files that were moved away and are still there.
func (w *cutWorld) inTrash(disk *vfs.Simulator) (names []string) {
	w.t.Helper()
	w.files(disk, ".", func(name string) bool {
		if strings.HasPrefix(name, reclaimDirectory+"/"+endedTrash) {
			names = append(names, name)
		}
		return false
	}, nil)
	return names
}

func (w *cutWorld) allEndedGone(a record.NormalAuthority) bool {
	return !slices.ContainsFunc([]int{roleA, roleB, roleC}, func(m int) bool {
		return len(w.under(w.disksOf(m), a))+len(w.inTrash(w.disksOf(m))) > 0
	})
}

// Once the nodes agree on a start of the authority that runs, the journals and copies of those before it go, and so do the
// starts and the takeovers that nobody asks for. Each recovery has the history of the full replay all the same. One that is
// handed no start waits by name, and does not take what was removed for a loss.
func TestTheJournalsOfAnEarlierAuthorityGo(t *testing.T) {
	w := newEndedWorld(t, 700)
	w.serve()
	var before []record.NormalAuthority
	for life := range 3 {
		if !w.work(life + 1) {
			t.Fatal("dark")
		}
		if life > 0 {
			w.rounds()
			for m := range w.nodes { // no start of this authority yet
				if err := w.trim(m); !errors.Is(err, errTrimNoStart) {
					t.Fatal(m, err)
				}
				if last := before[life-1]; len(w.under(w.disksOf(m), last)) == 0 {
					t.Fatalf("life %d: node %d removed the journals of the last authority without a start", life, m)
				}
			}
		}
		w.known(4)
		w.trimmedAll(nil)
		for _, a := range before {
			w.until("removal of the journals of an earlier authority", func() bool {
				for m := range w.nodes {
					if err := w.trim(m); err != nil {
						t.Fatal(m, err)
					}
				}
				return w.allEndedGone(a)
			})
		}
		for m := range w.nodes {
			if w.reported(m, "journals of earlier authorities") {
				t.Fatalf("life %d: node %d reported on the removal: %v", life, m, w.reports[m])
			}
			if n := len(w.starts(w.disks[m])); n > 4 {
				t.Errorf("life %d: node %d has %d starts", life, m, n)
			}
		}
		for i, a := range before {
			for _, m := range []int{roleA, roleB} {
				if _, ok := w.takeovers.has(m, a); i > 0 && ok {
					t.Errorf("life %d: node %d has the evidence of takeover %d", life, m, i)
				}
			}
		}
		w.stop2()
		before = append(before, w.authority)
		w.cut(true)
		got, whole := w.recovered()
		sameHistory(t, fmt.Sprintf("life %d", life), got, whole)
		if _, err := w.find(func(e *runEvidence) { e.Starts = nil }); !errors.Is(err, errNoStart) {
			t.Fatalf("life %d: without the stores of starts: %v", life, err)
		}
		w.stop()
		w.serve()
	}
}

// starts are the files that commit a start.
func (w *cutWorld) starts(disk *vfs.Simulator) (names []string) {
	w.t.Helper()
	w.files(disk, "starts/digests", func(name string) bool {
		if strings.HasSuffix(name, ".kept") {
			names = append(names, name)
		}
		return false
	}, nil)
	return names
}

// second is a world in its second authority, whose nodes know of an agreed start of it and removed nothing yet.
func (w *cutWorld) second() (first record.NormalAuthority) {
	w.t.Helper()
	w.serve()
	if !w.work(1) {
		w.t.Fatal("dark")
	}
	w.known(4)
	w.trimmedAll(nil)
	first = w.authority
	w.stop2()
	w.cut(true)
	w.stop()
	w.serve()
	if !w.work(2) {
		w.t.Fatal("dark")
	}
	w.known(4)
	return first
}

// The power goes before each sync of the removal: of one node, or of all. No reader finds a part of a journal, and
// the recovery has the history of the full replay.
func TestPowerCutInTheRemovalOfAnEarlierAuthority(t *testing.T) {
	w := newEndedWorld(t, 701)
	first := w.second()
	var cuts []outage
	was := [roles]int{}
	for m := range w.nodes {
		w.aside(m)
		was[m] = len(w.under(w.disksOf(m), first))
	}
	for victim := range roles {
		p := w.power[victim]
		p.mu.Lock()
		from := p.syncs
		p.each = func(sync int) {
			n := sync - from
			for i, loss := range []vfs.LossMode{vfs.Lose, vfs.Random, vfs.Keep} {
				cuts = append(cuts, w.left(fmt.Sprintf("node %d, sync %d, mode %d", victim, n, loss), uint64(10*n+i), loss, [][]int{{victim}, {roleA, roleB, roleC}}[(n+i)%2]...))
			}
		}
		p.mu.Unlock()
		r := w.svc[victim].current()
		if err := w.svc[victim].removeEnded(t.Context(), r); err != nil {
			t.Fatal(victim, err)
		}
		p.mu.Lock()
		p.each = nil
		p.mu.Unlock()
	}
	if !w.allEndedGone(first) {
		t.Fatal("something is left")
	}
	w.stop2()
	w.cut(true)
	_, whole := w.recovered()
	parts, trash := 0, 0
	for _, o := range cuts {
		got, err := w.recoveredFrom(o)
		if err != nil {
			t.Fatalf("%s: %v", o.what, err)
		}
		sameHistory(t, o.what, got, whole)
		for m, d := range o.disks {
			w.wholeJournals(o.what, d, first)
			if n := len(w.under(d, first)); n > 0 && n < was[m] {
				parts++
			}
			if len(w.inTrash(d)) > 0 {
				trash++
				if err := emptyTrash(t.Context(), d); err != nil || len(w.inTrash(d)) > 0 {
					t.Fatalf("%s: the next start: %v", o.what, err)
				}
			}
		}
	}
	t.Logf("%d outages: %d disks without some of the journals, %d with files that were moved away", len(cuts), parts, trash)
	if parts == 0 || trash == 0 {
		t.Error("the outages are not all around the removal")
	}
}

// wholeJournals wants each journal and copy of a on disk without a gap.
func (w *cutWorld) wholeJournals(what string, disk *vfs.Simulator, a record.NormalAuthority) {
	w.t.Helper()
	dirs := map[string][]string{}
	for _, name := range w.under(disk, a) {
		at := strings.LastIndex(name, "/")
		dirs[name[:at]] = append(dirs[name[:at]], name[at+1:])
	}
	for dir, names := range dirs {
		slices.Sort(names)
		seq := uint64(0)
		for _, name := range names {
			var n uint64
			if _, err := fmt.Sscanf(name, "s%020d.hfsn", &n); err != nil || !strings.HasSuffix(name, ".hfsn") {
				continue
			}
			if seq > 0 && n != seq+1 {
				w.t.Fatalf("%s: %s lacks frame %d", what, dir, seq+1)
			}
			seq = n
		}
	}
}

// What keeps a journal of an authority that is over: a pin on it, a category that nobody surveyed, a window, a start that
// this node cannot read, a journal with records of its own, and a node with a copy that is not in the authority.
func TestWhatKeepsTheJournalsOfAnEarlierAuthority(t *testing.T) {
	w := newEndedWorld(t, 702)
	var stores [roles]*tampered
	surveyed := restSurveyed()
	w.options = func(m int, o *CatchUpOptions) {
		stores[m] = &tampered{Starts: w.stores[m]}
		o.Retention = &CatchUpRetention{Leases: &startLeaser{starts: stores[m], holds: gcNoHolds{}, survey: func(context.Context, record.UUID) ([]retention.Pin, []retention.Category, error) {
			return w.pins, surveyed, nil
		}}}
	}
	first := w.second()
	for m := range w.nodes {
		w.aside(m)
	}
	c, r := w.svc[roleC], w.svc[roleC].current()
	was := w.under(w.disksOf(roleC), first)
	stays := func(what string, want int, wantErr bool) {
		t.Helper()
		err := c.removeEnded(t.Context(), r)
		if (err != nil) != wantErr || len(w.under(w.disksOf(roleC), first)) != want {
			t.Fatalf("%s: %v, and %d of %d files are there", what, err, len(w.under(w.disksOf(roleC), first)), len(was))
		}
	}
	surveyed = nil
	stays("nobody surveyed the rest", len(was), true)
	surveyed = restSurveyed()

	stores[roleC].bad = errors.New("a bad block")
	stays("a start that cannot be read", len(was), true)
	stores[roleC].bad = nil

	one, _ := w.stores[roleC].Agreed()
	one.Authority = review6bHash(t, first)
	stores[roleC].held = &one
	stays("a start of the authority before", len(was), false)
	stores[roleC].held = nil

	r.trims.o.WindowFrames = 1
	stays("a window", len(was), false)
	r.trims.o.WindowFrames = 0

	w.pins = []retention.Pin{{Category: retention.CategorySnapshot, From: 1, ID: "of the whole volume"}}
	stays("a pin on the volume", len(was), false)

	// A node that has a copy and no part in the authority agreed on no start.
	w.pins = nil
	a, _, _, err := r.trims.installed()
	if err != nil {
		t.Fatal(err)
	}
	lease, err := r.trims.o.Leases.Acquire(t.Context(), r.trims.o.Stream.Volume)
	if err != nil {
		t.Fatal(err)
	}
	trim := &gcTrim{g: r.trims, authority: a, lease: lease, ev: lease.Evidence()}
	if pins, err := trim.pinsOfEnded(); err != nil || len(pins) != 0 {
		t.Fatal(pins, err)
	}
	trim.authority.Admitted = slices.DeleteFunc(slices.Clone(a.Admitted), func(node record.UUID) bool { return node == a.Volumes[0].Replicas[0] })
	if _, err := trim.pinsOfEnded(); err == nil || !strings.Contains(err.Error(), "no part in the agreed start") {
		t.Fatalf("a copy outside of the authority: %v", err)
	}
	if err := lease.Release(t.Context()); err != nil {
		t.Fatal(err)
	}

	own := segment.OriginDirectory(record.OriginStream{Cluster: first.Cluster, Volume: first.Volumes[0].Volume, Generation: first.Volumes[0].Generation, Configuration: first.Volumes[0].Configuration, Epoch: first.Volumes[0].Epoch, Origin: w.nodes[roleC].launch.Node, Journal: record.UUID{}})
	own = own[:strings.LastIndex(own, "/")+1]
	var ofC []string
	for _, name := range was {
		if strings.HasPrefix(name, own) {
			ofC = append(ofC, name)
		}
	}
	if len(ofC) == 0 {
		t.Fatal("C has no journal of its own")
	}
	stream, _, ok := (&diskLook{node: w.nodes[roleC].launch.Node, authorities: []record.NormalAuthority{first}}).own(strings.TrimPrefix(ofC[0][:strings.LastIndex(ofC[0], "/")], "origin-v3/"), []record.Hash{{1}})
	if !ok {
		t.Fatal(ofC[0])
	}
	w.pins = []retention.Pin{{Category: retention.CategorySnapshot, Stream: stream, From: 1, ID: "a snapshot"}}
	stays("a pin on C's own journal", len(ofC), false)
	w.pins = nil
	r.stays = map[record.OriginStream]bool{stream: true}
	stays("records of its own", len(ofC), false)
	if !r.ended {
		t.Fatal("this round would look again")
	}
	r.stays, r.ended = nil, false // as the next round
	stays("nothing", 0, false)
}

// Damage in a journal or a copy of an authority before the start holds no recovery up, nor does a gap or the size of what is
// left there. In the authority of the start it does.
func TestDamageBeforeTheStartHoldsNoRecovery(t *testing.T) {
	w := newEndedWorld(t, 703)
	first := w.second()
	for m := range w.nodes {
		w.aside(m)
	}
	of := w.authority
	w.stop2()
	w.cut(true)
	_, whole := w.recovered()
	for _, c := range []struct {
		what  string
		of    record.NormalAuthority
		fails bool
	}{{"before the start", first, false}, {"in the start's authority", of, true}} {
		for _, tree := range []string{"origin-v3/", "replica-v3/"} {
			for _, gap := range []bool{false, true} {
				o := w.left(c.what, 1, vfs.Keep)
				for _, d := range o.disks {
					var frames []string
					for _, name := range w.under(d, c.of) {
						if strings.HasPrefix(name, tree) && strings.HasSuffix(name, ".hfsn") {
							frames = append(frames, name)
						}
					}
					slices.Sort(frames)
					for i, name := range frames {
						if i == 0 || i == len(frames)-1 || frames[i-1][:strings.LastIndex(name, "/")] != frames[i+1][:strings.LastIndex(name, "/")] {
							continue // within a journal
						}
						if err := d.Unlink(t.Context(), name); err != nil {
							t.Fatal(err)
						}
						if !gap {
							(&begunWorld{powerWorld: w.powerWorld}).put(d, name, []byte("no frame"))
						}
					}
				}
				got, err := w.recoveredFrom(o)
				if (err != nil) != c.fails {
					t.Fatalf("%s in %s, gap %v: %v", c.what, tree, gap, err)
				}
				if err == nil {
					sameHistory(t, c.what, got, whole)
				}
			}
		}
	}
}

// An own journal stays if it has what no start has: a replica policy, or records of the snapshot barrier that are not all in
// the node's book.
func TestAJournalWithRecordsOfItsOwnStays(t *testing.T) {
	for _, c := range []struct {
		what   string
		frames []record.NormalRecord
		held   SnapshotRecords
		stays  bool
	}{
		{"nothing of the kind", []record.NormalRecord{ownCheckpointOf(id(3), id(99), 1)}, nil, false},
		{"a policy", []record.NormalRecord{ownPolicy(id(3))}, &heldRecords{n: 9}, true},
		{"records and no book", []record.NormalRecord{ownSnapshotRecord()}, nil, true},
		{"records of which the book lacks one", []record.NormalRecord{ownSnapshotRecord(), ownSnapshotRecord()}, &heldRecords{n: 1}, true},
		{"records in the book", []record.NormalRecord{ownSnapshotRecord(), ownSnapshotRecord()}, &heldRecords{n: 2}, false},
	} {
		f := newGCFixture(t, 3, 1)
		for _, r := range c.frames {
			f.writeOwn(r)
		}
		g := &retentionGC{o: RetentionOptions{Backend: f.disk, Records: c.held}}
		stays, err := g.holdsRecords(t.Context(), gcLimits, deliveryStream(id(2)))
		if err != nil || stays != c.stays {
			t.Errorf("%s: stays %v, %v", c.what, stays, err)
		}
	}
}
