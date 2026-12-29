package takeover

import (
	"context"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/vfs"
)

// again is the way on after whatever happened: a new command that names every attempt that has the
// volume. It has to come to D5.
func (s *seat) again(where string) *Attempt {
	s.w.t.Helper()
	cmd := s.w.command()
	last, ok, err := s.Last(s.w.t.Context(), id(volume))
	if err != nil {
		s.w.t.Fatalf("%s: %v", where, err)
	}
	if ok {
		cmd.Supersedes = append(cmd.Supersedes, last.Attempt)
	}
	if by, _ := s.w.reservedBy(); by.Valid() && !slices.Contains(cmd.Supersedes, by) {
		cmd.Supersedes = append(cmd.Supersedes, by)
	}
	a, err := s.Start(s.w.t.Context(), cmd)
	if err != nil {
		s.w.t.Fatalf("%s: naming %v: %v", where, cmd.Supersedes, err)
	}
	if got := s.run(a); got != atD5 {
		s.w.t.Fatalf("%s: the next command: %s", where, got)
	}
	return a
}

// The process of the controller ends before each write to its disk, with and without the power. What
// it began goes no further. Nobody was asked for an attempt whose reservation the log does not have,
// and the next command comes to D5.
func TestTheControllerEndsAtEveryWrite(t *testing.T) {
	for _, loss := range []struct {
		power       bool
		data, names vfs.LossMode
	}{{false, vfs.Keep, vfs.Keep}, {true, vfs.Lose, vfs.Lose}, {true, vfs.Tear, vfs.Random}, {true, vfs.Keep, vfs.Lose}} {
		points, begun := 0, 0
		for at := 0; ; at++ {
			w := newWorld(t)
			disk := newDisk(t, uint64(at+1), loss.data, loss.names)
			s := w.sit(launch(nodeC, lifeC), disk)
			disk.Left, disk.Part = at, 1
			a, err := s.Start(t.Context(), w.command())
			if err == nil {
				_, err = a.Run(t.Context())
			}
			if disk.Hit != (err != nil) {
				t.Fatalf("%+v at %d: %v", loss, at, err)
			}
			if !disk.Hit {
				break
			}
			points++
			disk.Left = -1
			_ = s.asks.Close()
			if loss.power {
				disk.Crash()
			}
			w.nodes[id(nodeC)].facts.By = launch(nodeC, 90)
			next := w.sit(launch(nodeC, 90), disk)
			asks := len(w.asked)
			if a != nil {
				begun++
				last, ok, err := next.Last(t.Context(), id(volume))
				if err != nil || !ok || last.String() != "NEEDS_OPERATOR(controller-restarted)" || last.Attempt != a.ID() {
					t.Fatalf("%+v at %d: %v %v %v", loss, at, last, ok, err)
				}
				if _, err := next.Start(t.Context(), w.command()); !slices.Contains(names(err), BlockAttempt) {
					t.Fatalf("%+v at %d: a command that names nothing: %v", loss, at, err)
				}
			}
			known, err := next.asks.Attempts()
			for _, x := range w.asked {
				if !slices.ContainsFunc(known, func(k participant.AskedAttempt) bool { return k.Attempt == x.attempt && k.Reserved != nil }) {
					t.Fatalf("%+v at %d: %+v was asked, and the log has %+v %v", loss, at, x, known, err)
				}
			}
			if len(w.asked) != asks {
				t.Fatalf("%+v at %d: the next process asked for the old attempt", loss, at)
			}
			next.again("next process")
			if len(w.asked) != asks+4 {
				t.Fatalf("%+v at %d: %d asks for the new attempt", loss, at, len(w.asked)-asks)
			}
			_ = next.asks.Close()
		}
		if points < 40 || begun < 30 {
			t.Fatalf("only %d writes, %d of them of an attempt", points, begun)
		}
	}
}

// The same at B. Its launch had the RAM of the old authority, so nothing goes on after it: at both nodes a
// command is refused by that name, wherever the process ended, and nobody is asked any more.
func TestAControllerAtBEndsAtEveryWrite(t *testing.T) {
	for _, power := range []bool{false, true} {
		points, begun := 0, 0
		for at := 0; ; at++ {
			w := newWorld(t)
			disk := newDisk(t, uint64(at+1), vfs.Tear, vfs.Random)
			s := w.sit(launch(nodeB, lifeB), disk)
			disk.Left, disk.Part = at, 1
			a, err := s.Start(t.Context(), w.command())
			if err == nil {
				_, err = a.Run(t.Context())
			}
			if disk.Hit != (err != nil) {
				t.Fatalf("at %d: %v", at, err)
			}
			if !disk.Hit {
				break
			}
			points++
			disk.Left = -1
			_ = s.asks.Close()
			if power {
				disk.Crash()
			}
			w.nodes[id(nodeB)].facts.By = launch(nodeB, 90)
			next, asks, cmd := w.sit(launch(nodeB, 90), disk), len(w.asked), w.command()
			last, ok, err := next.Last(t.Context(), id(volume))
			if err != nil || ok && last.String() != "NEEDS_OPERATOR(controller-restarted)" || a != nil && !ok {
				t.Fatalf("at %d: %v %v %v", at, last, ok, err)
			}
			if ok {
				begun++
				cmd.Supersedes = []record.UUID{last.Attempt}
			}
			if _, err := next.Start(t.Context(), cmd); !slices.Equal(names(err), []string{BlockOwnLaunch}) {
				t.Fatalf("at %d, at B: %v", at, err)
			}
			cmd.NodesGone = []record.UUID{id(nodeB)}
			if _, err := w.atC().Start(t.Context(), cmd); !slices.Contains(names(err), BlockOtherLaunch) {
				t.Fatalf("at %d, at C: %v", at, err)
			}
			if len(w.asked) != asks {
				t.Fatalf("at %d: somebody was asked after the restart", at)
			}
			_ = next.asks.Close()
		}
		if points < 40 || begun < 30 {
			t.Fatalf("only %d writes, %d of them of an attempt", points, begun)
		}
	}
}

// One write fails and the process lives. It reads both logs again and goes on with the same attempt,
// with one reservation and the same requests.
func TestOneWriteFails(t *testing.T) {
	for part := range 3 {
		resumed := 0
		for at := 0; ; at++ {
			w := newWorld(t)
			s := w.atB()
			s.disk.Left, s.disk.Part = at, part
			a, err := s.Start(t.Context(), w.command())
			if err == nil {
				_, err = a.Run(t.Context())
			}
			if !s.disk.Hit {
				if err != nil {
					t.Fatal(err)
				}
				break
			}
			if err == nil {
				t.Fatalf("a failed write at %d was no error", at)
			}
			s.disk.Left = -1
			if a == nil {
				s.again("a start that failed")
				continue
			}
			resumed++
			if got := s.run(a); got != atD5 {
				t.Fatalf("write %d, part %d: %s", at, part, got)
			}
			if by, epoch := w.reservedBy(); by != a.ID() || epoch != 2 {
				t.Fatalf("write %d: %v has epoch %d", at, by, epoch)
			}
			first := map[string]record.Hash{}
			for i, x := range w.asked {
				step := w.steps(a.ID())[i]
				if old, ok := first[step]; ok && old != x.digest {
					t.Fatalf("write %d: %s was asked with other bytes", at, step)
				}
				first[step] = x.digest
			}
			if len(first) != 4 {
				t.Fatalf("write %d: %v", at, first)
			}
		}
		if resumed < 30 {
			t.Fatalf("only %d writes failed", resumed)
		}
	}
}

// Etcd goes away at each call that an attempt makes, and comes back later. The attempt waits and comes
// to D5, with one reservation.
func TestEtcdGoesAwayAtEveryCall(t *testing.T) {
	for at := 1; ; at++ {
		w := newWorld(t)
		s := w.atB()
		a := s.start(w.command())
		calls := 0
		s.client.before = func(string) {
			if calls++; calls == at {
				w.etcd.SetQuorum(false)
			}
		}
		s.clock.onWait = func(n int) { w.etcd.SetQuorum(n%3 == 0) }
		got := s.run(a)
		w.etcd.SetQuorum(true)
		if by, epoch := w.reservedBy(); got != atD5 || by != a.ID() || epoch != 2 || !slices.Equal(w.steps(a.ID()), fourAsks) {
			t.Fatalf("call %d: %s, %v has epoch %d, %v", at, got, by, epoch, w.steps(a.ID()))
		}
		if calls < at {
			if at < 20 {
				t.Fatalf("only %d calls", calls)
			}
			return
		}
	}
}

// An etcd from an old copy comes at each call. The attempt ends, or it was over before.
func TestAnOldCopyAtEveryCall(t *testing.T) {
	for at := 1; ; at++ {
		w := newWorld(t)
		s := w.atB()
		a := s.start(w.command())
		before := w.etcd.SaveRevision()
		calls, asks, reserved := 0, -1, false
		s.client.before = func(call string) {
			if calls++; calls == at {
				by, _ := w.reservedByNow()
				reserved, asks = by.Valid(), len(w.asked)
				if err := w.etcd.RestoreRevision(before); err != nil {
					t.Error(err)
				}
			}
		}
		got := s.run(a)
		if calls < at {
			return
		}
		want := atD5 // it was the copy of now
		if reserved {
			want = "NEEDS_OPERATOR(etcd-restored)"
		}
		if got != want || reserved && len(w.asked) > asks+1 {
			t.Fatalf("call %d, reserved %v: %s, %d asks before it and %d in all", at, reserved, got, asks, len(w.asked))
		}
	}
}

// Whoever runs the attempt leaves at each call to etcd and at each ask. The attempt is only interrupted.
func TestRunIsInterruptedAtEveryCall(t *testing.T) {
	for at := 1; ; at++ {
		w := newWorld(t)
		s := w.atB()
		a := s.start(w.command())
		ctx, leave := context.WithCancel(t.Context())
		calls := 0
		call := func() {
			if calls++; calls == at {
				leave()
			}
		}
		s.client.before = func(string) { call() }
		for _, n := range w.nodes {
			n.onAsk = func(participant.Request) { call() }
		}
		got, err := a.Run(ctx)
		leave()
		if err == nil {
			if got.String() != atD5 || at < 20 {
				t.Fatalf("call %d: %v, %d calls", at, got, calls)
			}
			return
		}
		if got := s.run(a); got != atD5 {
			t.Fatalf("call %d: %s", at, got)
		}
		if by, epoch := w.reservedBy(); by != a.ID() || epoch != 2 {
			t.Fatalf("call %d: %v has epoch %d", at, by, epoch)
		}
	}
}
