package takeover

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// nextC is the daemon of C started again. C3 knows the launch before, and has a proof of its end.
func (w *world) nextC(b *broker, s *seat, life byte) *seat {
	w.t.Helper()
	b.knows, b.proofs = append(b.knows, s.self), append(b.proofs, proof(s.self, life))
	_ = s.asks.Close()
	w.nodes[id(nodeC)].facts.By = launch(nodeC, life)
	return w.sit(launch(nodeC, life), s.disk)
}

func (s *seat) toldOf(a *Attempt) []record.Launch {
	s.w.t.Helper()
	x, ok, err := s.asked(a.ID())
	if err != nil || !ok {
		s.w.t.Fatal(ok, err)
	}
	return x.Told
}

// A session is there for one look only, and then the process ends. Whichever look of the attempt that was, the log has the launch, and the
// attempt of the next process misses it. The power is lost too.
func TestALaunchOfOneLookIsKept(t *testing.T) {
	later := launch(nodeA, 77)
	for at := 1; ; at++ { // the looks of B: of the command, D1, D5, before C3, and at C4
		w, b := fenced(t)
		s, looks := w.atC(), 0
		w.nodes[id(nodeB)].look = func(context.Context) {
			w.mu.Lock()
			defer w.mu.Unlock()
			if looks++; looks == at {
				w.nodes[id(nodeB)].facts.Launches = []record.Launch{later}
			} else {
				w.nodes[id(nodeB)].facts.Launches = nil
			}
		}
		a := s.start(w.command())
		got := s.waits(a)
		if looks < at {
			if at < 6 || got != atC4 {
				t.Fatalf("%d looks: %s", looks, got)
			}
			return
		}
		if got != BlockDiscovery || !slices.Equal(s.toldOf(a), []record.Launch{later}) {
			t.Fatalf("look %d: %s, %v", at, got, s.toldOf(a))
		}
		w.nodes[id(nodeB)].look, w.nodes[id(nodeB)].facts.Launches = nil, nil
		s.disk.Crash()
		s = w.nextC(b, s, 90)
		cmd := w.command()
		cmd.Supersedes = []record.UUID{a.ID()}
		s.missed(b, s.start(cmd), later)
	}
}

// Nodes told a command of a launch, and it was refused, so there is no attempt that could have it in its log. The next one of this process
// has it from its begin on: in both logs, so that either directory can be moved away.
func TestARefusedCommandHandsOnWhatItWasTold(t *testing.T) {
	w, b := fenced(t)
	s, later := w.atC(), launch(nodeA, 77)
	x := w.nodes[id(nodeB)]
	x.facts.Launches, x.facts.Room = []record.Launch{later}, false
	if _, err := s.Start(t.Context(), w.command()); !slices.Equal(names(err), []string{BlockRoom}) {
		t.Fatal(err)
	}
	x.facts.Launches, x.facts.Room = nil, true
	a := s.start(w.command())
	if got := s.waits(a); got != BlockDiscovery {
		t.Fatal(got)
	}
	asked, err := s.asks.Attempts()
	if err != nil {
		t.Fatal(err)
	}
	none, err := transition.NewStore(newDisk(t, 9, vfs.Lose, vfs.Lose), id(theCluster))
	if err != nil {
		t.Fatal(err)
	}
	for what, only := range map[string]struct {
		attempts *transition.Store
		asked    []participant.AskedAttempt
	}{"the attempt log": {s.cfg.Attempts, nil}, "the log of the asks": {none, asked}} {
		got, err := Begun(t.Context(), only.attempts, only.asked, id(volume), w.hash)
		if err != nil || !slices.Equal(got, Distinct([]record.Launch{later, launch(nodeB, lifeB), launch(nodeC, lifeC)})) {
			t.Fatalf("%s alone: %v, %v", what, got, err)
		}
	}
	s.missed(b, a, later)
}

// A healthy attempt writes no record of what it was told: each launch is one that it names anyway. And what a node tells that runs under another
// authority is not about this one.
func TestNothingIsKeptThatTheAttemptNames(t *testing.T) {
	w, _ := fenced(t)
	s := w.atC()
	w.nodes[id(nodeB)].facts.Launches = Distinct([]record.Launch{launch(nodeA, lifeA), launch(nodeB, lifeB), launch(nodeC, lifeC)})
	a := s.start(w.command())
	if got := s.run(a); got != atC4 || len(s.told[w.hash]) != 3 {
		t.Fatal(got, s.told)
	}
	if told := s.toldOf(a); len(told) != 0 {
		t.Fatal(told)
	}
	for k := range s.closedBy(t, a) {
		if k.Kind == fence.View {
			t.Fatal(k)
		}
	}
	other := w.nodes[id(nodeB)]
	other.facts.Authority.ManifestVersion++
	other.facts.Launches = []record.Launch{launch(nodeA, 78)}
	if _, err := s.Start(t.Context(), w.command()); !slices.Contains(names(err), BlockAuthority) || slices.Contains(s.told[w.hash], launch(nodeA, 78)) {
		t.Fatal(err, s.told)
	}
}

// A log of a build that did not write the pair holds every attempt, and no time ends that. The line says what does: the
// directory that it names, moved away.
func TestTheWayOutOfALogWithoutItsPair(t *testing.T) {
	w, _ := fenced(t)
	s := w.atC()
	x, err := s.cfg.Attempts.Create(t.Context(), id(199), s.self, headerOf(w))
	if err != nil {
		t.Fatal(err)
	}
	cmd := w.command()
	cmd.Supersedes = []record.UUID{x.Attempt()}
	_, err = s.Start(t.Context(), cmd)
	refused, dir := new(Refused), transition.Directory+"/"+id(theCluster).String()+"/attempts/"+x.Attempt().String()
	if !errors.As(err, &refused) || len(refused.Lines) != 1 || !strings.Contains(refused.Lines[0].Reason, dir) || !strings.Contains(refused.Lines[0].Needs, "moved out of the control root") {
		t.Fatal(err)
	}
	if err := s.disk.Simulator.Rename(t.Context(), dir, "kept"); err != nil {
		t.Fatal(err)
	}
	if got := s.run(s.start(w.command())); got != atC4 { // etcd never had it, so there is nothing to name
		t.Fatal(got)
	}
}
