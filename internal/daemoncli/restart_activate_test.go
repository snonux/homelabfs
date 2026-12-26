package daemoncli

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

func TestOrderedActivateFirstReplica(t *testing.T) {
	s, opts, a := orderedThree(t, true)
	old := s.serves[2].node.Identity()
	journal := s.serves[2].roles.Journal
	s.stopOne(2)
	r := s.serves[0].node.Replication()
	s.await("previous launch drained", func() bool { _, ok := r.SessionWith(old.Node); return !ok })
	opts.restart = true
	opts.activations = &passPeer{a: a}
	opts.replicaBoot = func() string { return fmt.Sprintf("%032x", 8) }
	s.startOne(2, opts)
	next := s.serves[2].node
	st, known := next.Readiness().Status(a.Closure)
	if !known || st.Phase != recovery.Serving || !st.Readiness().ServingReady {
		t.Fatalf("restart %+v\nA %s\nC %s", st, s.logs[0].String(), s.logs[2].String())
	}
	s.await("rejoined over ordinary sessions", s.allReady)
	want := record.Launch{Node: old.Node, Incarnation: next.Identity().Incarnation}
	if got, ok := r.Authorizer().Expected(old.Node); !ok || got != want {
		t.Fatalf("expected launch %v %v", got, ok)
	}
	hello, err := r.Authorizer().Advertise()
	if err != nil || r.Open(old, uuidN(201), hello) == nil {
		t.Fatalf("stale launch admitted: %v", err)
	}
	v := a.Volumes[0]
	stream := record.OriginStream{Cluster: a.Cluster, Origin: old.Node, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Journal: journal}
	report := readRestartFrame(t, s.configs[2], stream)
	stream.Origin, stream.Journal = a.Sequencer.Node, s.serves[0].roles.Journal
	seal := readRestartFrame(t, s.configs[0], stream)
	ref, err := record.NormalReference(report)
	if err != nil {
		t.Fatal(err)
	}
	f, err := record.DecodeNormal(seal)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := f.Payload.(record.LifetimeSeal)
	if !ok || p.Successor != want || p.Old.Incarnation != old.Incarnation || len(p.Reports) != 1 || p.Reports[0] != ref {
		t.Fatal("seal does not bind the exact continued frame")
	}
}

func readRestartFrame(t *testing.T, c Config, stream record.OriginStream) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(c.ControlDir, "normal-journal", segment.OriginDirectory(stream), segment.FrameName(1)))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
