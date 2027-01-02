package daemoncli

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// A takeover beside the snapshot barrier (task cb5): A is lost in the middle of a set. The next sequencer ends that set before it admits a
// write, and then holds sets of its own.

// snapshotLab is a wholeLab with a barrier at every node.
type snapshotLab struct {
	*wholeLab
	s    snapshotClients
	want map[string]bool // the names that clients were told of
}

func newSnapshotLab(t *testing.T) *snapshotLab {
	t.Helper()
	besideTheBarrier(t)
	return newWholeLabWith(t, nil).sets()
}

// sets is l for snapshot sets. The lab came behind besideTheBarrier.
func (w *wholeLab) sets() *snapshotLab {
	l := &snapshotLab{wholeLab: w, want: map[string]bool{}}
	e := &evidenceCluster{snapshotCluster: &snapshotCluster{serveCluster: l.serveCluster, auth: l.auth}, patience: 30 * time.Second}
	e.published = true
	e.buildAllowlist()
	l.s = snapshotClients{e, l.catchUpCluster}
	return l
}

// makes has clients of the daemons in make n names. A daemon whose look at etcd is late, or whose session
// is being renewed, takes no call and says UNAVAILABLE: nothing was done, and the client asks again. If it was, the name exists by then.
func (l *snapshotLab) makes(n int, in ...int) {
	l.t.Helper()
	for i := range n {
		m, name := in[i%len(in)], fmt.Sprint("file ", len(l.want))
		var err error
		l.p.await("daemon "+itoa(m)+" takes a call", func() bool {
			_, err = l.s.c.call(m, clientRoot, createCommand(l.s.c.root(m), name))
			return !errors.Is(err, fsapi.Unavailable)
		})
		if err != nil {
			l.t.Fatalf("daemon %d, %q: %v; the carriers: %v, %v, %v", m, name, err,
				l.serves[0].node.Carrier().LastError(), l.serves[1].node.Carrier().LastError(), l.serves[2].node.Carrier().LastError())
		}
		l.want[name] = true
	}
}

// takenOver runs one whole takeover from a lost A.
func (l *snapshotLab) takenOver() {
	l.t.Helper()
	l.stopOne(0)
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		l.t.Fatalf("%+v", c)
	}
	l.follows(1)
	l.p.await("the first write", func() bool { return l.serves[1].node.Replication().FirstWriteWait() == nil })
	l.p.await("a cut to capture", func() bool { return l.serves[1].node.SnapshotConflict() == nil }) // what was recovered is published a moment later
	if holds := l.serves[1].node.Replication().SnapshotHolds(); len(holds) != 0 {
		l.t.Fatalf("holds %v", holds)
	}
}

// ended is the end that the leading daemon tells of set.
func (l *snapshotLab) ended(set fsapi.UUID) admin.SnapshotBarrierStatus {
	l.t.Helper()
	r, err := l.s.status(l.s.leads, set)
	if err != nil || r.Status == nil || r.Status.Outcome == nil {
		l.t.Fatalf("set %s: %+v, %v", set, r, err)
	}
	return *r.Status
}

func TestATakeoverEndsASetThatWasHeld(t *testing.T) {
	l := newSnapshotLab(t)
	l.makes(6, 1, 2)
	held := l.s.set(0xa1)
	l.s.hold(held.id, l.s.auth)
	l.takenOver()
	if st := l.ended(held.id); *st.Outcome != "INCOMPLETE" || st.AbortReason == nil || *st.AbortReason != "restart" || !st.Pinned {
		t.Fatalf("%+v, %q", st, *st.AbortReason)
	}
	l.makes(6, 2)
	l.takes(0xa2)
}

// takes has the leading daemon hold a set of its own, which restores to all that clients were told of.
func (l *snapshotLab) takes(id byte) {
	l.t.Helper()
	set := l.s.set(id)
	set.streams = slices.DeleteFunc(set.streams, func(x record.OriginStream) bool { // the node that this authority did without has none
		return x.Origin != l.s.auth.Sequencer.Node && x.Origin != l.s.auth.OwnerPartner.Node && l.s.auth.Volumes[0].Epoch != 1
	})
	set.captured()
	got := set.restoredNames()
	for name := range l.want {
		if !got[name] {
			l.t.Fatalf("set %x lacks %q: %d of %d names", id, name, len(got), len(l.want))
		}
	}
	if len(got) != len(l.want) {
		l.t.Fatalf("set %x restores %d names, %d were made: %v", id, len(got), len(l.want), slices.Sorted(maps.Keys(got)))
	}
}

// The set of the lost authority is ended in the journal of the next sequencer before its first write. The pair, or one of it, goes down
// there, and nobody was ever served: that record is no word to a client, so the next takeover ends as it does without a barrier.
func TestTheEndOfASetBeforeTheFirstWrite(t *testing.T) {
	for _, down := range [][]int{{2, 1}, {2}} {
		t.Run(fmt.Sprint(down), func(t *testing.T) {
			besideTheBarrier(t)
			l := &coldAgain{from: 1, to: 2, coldLab: newColdLab(t), names: []string{"of1", "of2"}}
			next, ended, goesOn := l.node(1), make(chan struct{}), make(chan struct{})
			var once sync.Once
			l.serves[1].snapshot.admits = func(node record.UUID) { // it runs only behind an install as the sequencer, so not yet
				if node == next {
					once.Do(func() { close(ended) })
					<-goesOn
				}
			}
			s := l.sets()
			held := s.s.set(0xa3)
			s.s.hold(held.id, s.s.auth)
			l.stopOne(0)
			attempt := l.begins(2)
			l.approves(l.waitsForAPerson(), attempt)
			l.p.await("the end of the set at the next sequencer", func() bool {
				select {
				case <-ended:
					return true
				default:
					return false
				}
			})
			if phases := s.s.bookPhases(1, held.id); phases[len(phases)-1] != "ABORTED" {
				t.Fatalf("%v", phases)
			}
			_, l.second, _ = l.serves[1].node.Replication().InstalledAuthority()
			l.endsHere(2)
			close(goesOn)
			if len(down) > 1 {
				l.endsHere(1)
			}
			l.p.ends()
			l.lost = l.node(1)
			for i, m := range down {
				l.rises(m, byte(51+i))
			}
			l.settled2(down...)
			l.joins(0, 2, 60)
			l.goesOver(2, "--cold")
			l.has(0)
			s.s.leads = 2
			if st := s.ended(held.id); *st.Outcome != "INCOMPLETE" {
				t.Fatalf("%+v", st)
			}
		})
	}
}

// Two takeovers, each with a set that was captured before it and one that was held. What a hold tool was told of stays so under every later
// authority, and each authority holds sets of its own.
func TestSetsOverTwoTakeovers(t *testing.T) {
	besideTheBarrier(t)
	l := &coldAgain{from: 1, to: 2, coldLab: newColdLab(t)}
	s := l.sets()
	s.want = map[string]bool{"of1": true, "of2": true}
	s.takes(0xb1)
	first := s.s.set(0xb2)
	s.s.hold(first.id, s.s.auth)
	second, copied := l.comesBack()
	s.want["of the second authority"] = true
	for _, name := range copied {
		l.brings(name)
	}
	l.p.startsOnCopy(0)
	l.p.await("A under the successor", func() bool { return l.follows(second) })
	l.second = second
	s.follows(1)
	s.kept(map[byte]string{0xb1: "CAPTURED", 0xb2: "INCOMPLETE"}, 0xb1, 0xb2)
	s.discards(0xb2, "INCOMPLETE") // no more than two sets are kept
	s.makes(4, 2)
	s.takes(0xb3)
	s.discards(0xb1, "CAPTURED")
	next := s.s.set(0xb4)
	s.s.hold(next.id, s.s.auth)
	l.lost = l.node(1)
	l.copied()
	l.endsHere(1)
	l.goesOver(0, "--stops-recorded")
	l.p.await("a write at daemon 0", func() bool {
		_, err := l.p.call(0, clientRoot, createCommand(l.root, "of the third authority"))
		return err == nil
	})
	s.want["of the third authority"] = true
	s.follows(2)
	s.kept(map[byte]string{0xb1: "CAPTURED", 0xb2: "INCOMPLETE", 0xb3: "CAPTURED", 0xb4: "INCOMPLETE"}, 0xb3, 0xb4)
	s.discards(0xb4, "INCOMPLETE")
	s.makes(4, 0)
	s.takes(0xb5)
}

// follows has the sets go on at daemon m, the sequencer of the authority that it has now.
func (l *snapshotLab) follows(m int) {
	l.t.Helper()
	l.p.await("the barrier's service at daemon "+itoa(m), func() bool { v, _ := l.serves[m].snapshot.current(); return v != nil })
	in, _ := l.serves[m].node.Replication().SnapshotInstalled()
	l.s.leads, l.s.auth = m, in.Authority
}

// kept: the leading daemon tells these ends, and the sets in pinned, and no other, still have their pins.
func (l *snapshotLab) kept(ends map[byte]string, pinned ...byte) {
	l.t.Helper()
	for id, end := range ends {
		if st := l.ended(uuidN(id)); *st.Outcome != end || st.Pinned != slices.Contains(pinned, id) {
			l.t.Fatalf("set %x: %+v, %s", id, st, *st.Outcome)
		}
	}
	if pins, err := l.serves[l.s.leads].snapshot.Pins(); err != nil || len(pins) == 0 {
		l.t.Fatalf("%d pins, %v", len(pins), err)
	}
}

func (l *snapshotLab) discards(id byte, outcome string) {
	l.t.Helper()
	if out, err := l.s.snapshotCluster.release(l.s.leads, l.s.discard(uuidN(id), outcome)); err != nil || out.Status.Pinned {
		l.t.Fatalf("%+v, %v", out, err)
	}
}

func TestDamageBesideTheBarrier(t *testing.T) {
	besideTheBarrier(t)
	TestAColdStartBehindOtherDamage(t)
}

// staysDown is rises for a daemon that does not start, and why.
func (l *coldLab) staysDown(m int, n byte) error {
	l.t.Helper()
	l.mu.Lock()
	l.rig.Boot(l.node(m), n, true)
	l.mu.Unlock()
	l.boots(m, l.configs[m].AllOriginTakeoverGuestLaunch)
	c, err := loadConfig(l.t.Context(), filepath.Join(filepath.Dir(l.configs[m].ControlDir), "config.json"))
	if err != nil {
		l.t.Fatal(err)
	}
	serve, err := startReplicationServe(l.t.Context(), c, slog.New(slog.DiscardHandler), l.opts())
	if err == nil {
		l.t.Fatal("it started: ", serve.run(l.t.Context()))
	}
	return err
}
