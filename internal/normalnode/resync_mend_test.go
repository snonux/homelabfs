package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Nobody orders anything. B finds the damage at its start, says so, writes the file again from the
// stage and confirms again what it has.
func TestAReplicaMendsItsInstalledCheckpoint(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6400).opened()
	w.asked()
	w.until("the resync", func() bool { return len(w.chain()) == 2 })
	<-w.svc[roleB].current().resync.done
	if w.reviewDamage("root-"+w.reviewStage(0)+"/") == 0 {
		t.Fatal("nothing was damaged")
	}
	w.options.storeWait = time.Millisecond
	w.restart(roleB)
	w.tick()
	if w.svc[roleB].current() == nil {
		t.Fatal("no round")
	}
	w.until("the end of the damage", func() bool { return w.installedQuiet(0) && w.svc[roleB].follow.retired })
	w.until("B's word at A", func() bool {
		raw := w.svc[roleA].transport.table.checkpoint(w.w.nodes[roleB].launch, w.own(roleC).Stream())
		f, err := frontierOf(raw)
		return err == nil && f.Durable == w.cut(0).Through
	})
	if !w.reported(roleB, "cannot be read") {
		t.Fatal("the damage was not reported")
	}
}

// forge lets A believe that node m confirmed all of checkpoint i with other frames than A has.
func (w *resyncWorld) forge(m, i int) {
	w.w.t.Helper()
	l, table := w.w.nodes[m].launch, w.svc[roleA].transport.table
	table.keep(func(have record.Launch) bool { return have != l })
	for n, sc := range w.m[i].Sources {
		if sc.Stream.Origin == l.Node || sc.Last == nil {
			continue
		}
		last := *sc.Last
		last.SHA256[0] ^= 1
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: w.own(m).Stream(), Sequence: 1<<40 + uint64(n), Operation: id(9), Creator: l, Observed: record.Time{Seconds: 1},
			Payload: record.NormalFrontier{Stream: sc.Stream, Received: sc.Through, Durable: sc.Through,
				Sources: []record.SourceCoverage{{Stream: sc.Stream, Holder: l, Through: sc.Through, Last: last}}}})
		if err != nil {
			w.w.t.Fatal(err)
		}
		if err := table.take(l, id(8), raw); err != nil {
			w.w.t.Fatal(err)
		}
	}
}

// Both replicas have a request. The end of C's fails, and waits an hour. B's is not held up, and
// neither is it by a policy of C that nobody of this version wrote.
func TestAReplicaThatFailsHoldsUpNoOther(t *testing.T) {
	t.Parallel()
	for i, foreign := range []bool{false, true} {
		t.Run(fmt.Sprintf("foreign %v", foreign), func(t *testing.T) {
			t.Parallel()
			w := newResyncWorld(t, 6410+uint64(i)).opened()
			svc, r := w.svc[roleA], w.svc[roleA].current()
			svc.follow.pause = time.Hour
			<-r.resync.done
			c := w.w.nodes[roleC].launch.Node
			p := w.valid(0)
			hash := p.Authority
			p.Replica, p.Suffix = c, policySuffix(w.m[0], c)
			p.Approval = resyncApproval(operatorApproval, w.w.authority, hash, c, w.d[0], 1)
			want := errOtherHistory
			if foreign {
				p.Approval[0] ^= 1
				want = errResyncPolicy
			}
			w.append(p)
			w.asked()
			w.forge(roleC, 0)
			if err := svc.completeResyncs(t.Context(), r, w.w.authority, hash); !errors.Is(err, want) || !svc.follow.until.IsZero() || foreign == svc.follow.failed[c].until.After(time.Now()) {
				t.Fatalf("%v, %+v", err, svc.follow.failed)
			}
			back := func(of record.UUID) bool {
				return slices.ContainsFunc(w.chain(), func(p record.ReplicaPolicy) bool {
					return p.Policy == record.PolicyIncremental && p.Replica == of
				})
			}
			w.until("the end of B's", func() bool { return back(w.w.nodes[roleB].launch.Node) })
			if back(c) || !w.reported(roleA, want.Error()) {
				t.Fatal("C did not wait, or nobody says why")
			}
		})
	}
}

// A request reads A's journal, which takes long. The end of the round does not wait for it.
func TestTheEndOfARoundDoesNotWaitForARequest(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6402).opened()
	svc := w.svc[roleA]
	r := svc.current()
	<-r.resync.done
	hash, err := record.NormalAuthorityHash(w.w.authority)
	if err != nil {
		t.Fatal(err)
	}
	svc.resync.mu.Lock()
	defer svc.resync.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	svc.follow.idle.Store(0)
	go func() { done <- svc.completeResyncs(ctx, r, w.w.authority, hash) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || !svc.follow.until.IsZero() {
			t.Fatal(err)
		}
	case <-time.After(time.Minute):
		t.Fatal("it waits")
	}
}

// The admin socket is told whether an append began: only then is the outcome unknown.
func TestTheAdminSocketLearnsWhetherAnOrderCanBeThere(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6404)
	volume, b := w.w.authority.Volumes[0].Volume.String(), w.w.nodes[roleB].launch.Node.String()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := w.svc[roleA].AdminRequestResync(ctx, volume, b); !errors.Is(err, context.Canceled) || !errors.Is(err, admin.ErrNotOrdered) {
		t.Fatal(err)
	}
	dir := segment.OriginDirectory(w.own(roleA).Stream())
	step := func(op string) error {
		if strings.HasPrefix(op, "syncdir "+dir) {
			return errInjected
		}
		return nil
	}
	w.disks[roleA].step.Store(&step)
	if _, err := w.svc[roleA].AdminRequestResync(t.Context(), volume, b); !errors.Is(err, admin.ErrUncertain) || errors.Is(err, admin.ErrNotOrdered) {
		t.Fatal(err)
	}
}

// C's copy at B is damaged, and B had confirmed a frame of it above the checkpoint. The new copy is
// lost until C has sent that frame again, and the old one is kept.
func TestADamagedCopyIsKeptAndLostUntilItsFramesAreBack(t *testing.T) {
	t.Parallel()
	w := newResyncWorld(t, 6403).opened()
	w.asked()
	w.until("the first one", func() bool { return len(w.chain()) == 2 })
	w.open(roleC, roleB)
	w.publish(1)
	w.write(roleC, 1)
	end := w.own(roleC).Next() - 1
	if end <= w.cut(1).Through {
		t.Fatal("no frame above the cut")
	}
	w.until("C's tail at B", func() bool { return w.ofC().CheckpointThrough >= end })
	<-w.svc[roleB].current().resync.done
	stream := w.own(roleC).Stream()
	dir := strings.Replace(segment.OriginDirectory(stream), "origin-v3/", "replica-v3/", 1)
	if w.reviewDamage(dir+"/") == 0 {
		t.Fatal("no file")
	}
	w.restart(roleB) // no session with C
	w.svc[roleA].transport.table.keep(func(l record.Launch) bool { return l != w.w.nodes[roleB].launch })
	w.tick()
	w.asked()
	w.until("the install", func() bool { return w.installed(1) && w.ofC().State == receiver.StateLost })
	kept := 0
	for name := range diskFiles(t, w.disks[roleB].Simulator) {
		if strings.HasPrefix(name, strings.Replace(dir, "replica-v3/", "replica-v3/divergent-evidence/", 1)+"/") {
			kept++
		}
	}
	if kept == 0 {
		t.Fatal("the damaged copy is gone")
	}
	if err := w.svc[roleB].current().receiver.Holds(t.Context(), *w.cut(1).Last); !errors.Is(err, receiver.ErrCopyUnusable) {
		t.Fatal("somebody may rest on the new copy:", err)
	}
	if _, err := w.disks[roleB].Stat(t.Context(), receiver.LostRoot); err != nil {
		t.Fatal("no note of the loss:", err)
	}
	w.open(roleC, roleB)
	w.until("the frames that C sends again", func() bool { return w.ofC().Through >= end })
	if st := w.ofC(); st.State != receiver.StateLost {
		t.Fatalf("the launch that confirmed the lost frame forgets the loss: %+v", st)
	}
	w.restart(roleB) // the world has one launch of B; the next start looks again
	w.tick()
	if st := w.ofC(); st.State != receiver.StateOK || st.Through < end {
		t.Fatalf("all frames are back: %+v", st)
	}
}
