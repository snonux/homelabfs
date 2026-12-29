package takeover

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Found by 9f: the process ends while a command takes the volume from an attempt that stopped both nodes. Between the two
// records of that no attempt has the volume, and the next launch said that there is none, and of no node that it stopped. It
// has to say so after each write, and to name an attempt.
func TestTheNextCommandEndsAtEveryWrite(t *testing.T) {
	points := 0
	for at := 0; ; at++ {
		w := newWorld(t)
		disk := newDisk(t, uint64(at+1), vfs.Keep, vfs.Keep)
		s := w.sit(launch(nodeC, lifeC), disk)
		first := s.start(w.command())
		if got := s.run(first); got != atD5 {
			t.Fatal(got)
		}
		cmd := w.command()
		cmd.Supersedes = append(cmd.Supersedes, first.ID())
		disk.Left, disk.Part = at, 1
		_, err := s.Start(t.Context(), cmd)
		if !disk.Hit {
			if err != nil || points < 12 {
				t.Fatalf("%v after %d writes", err, points)
			}
			return
		}
		points++
		disk.Left = -1
		_ = s.asks.Close()
		w.nodes[id(nodeC)].facts.By = launch(nodeC, 90)
		next := w.sit(launch(nodeC, 90), disk)
		last, ok, err := next.Last(t.Context(), id(volume))
		if err != nil || !ok || last.Name() != "NEEDS_OPERATOR(controller-restarted)" || !last.Attempt.Valid() || len(last.Stopped) != 2 || !last.Person {
			t.Errorf("at %d: %+v %v %v", at, last, ok, err)
		}
		if _, err := next.Start(t.Context(), w.command()); !slices.Contains(names(err), BlockAttempt) {
			t.Errorf("at %d: a command that names nothing: %v", at, err)
		}
		next.again("next process")
		_ = next.asks.Close()
	}
}
