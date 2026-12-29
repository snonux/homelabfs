package daemoncli

import (
	"math/rand/v2"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// Attacks of the durability review of a Sync that loses its session (9b5, R2).

// barriersOf counts the barrier frames in the own stream of the running daemon m.
func (s snapshotClients) barriersOf(m int) (n int) {
	s.t.Helper()
	stream := s.c.own(m)
	j, err := s.serves[m].roles.Journals.(*normalnode.SharedJournals).Journal(s.t.Context(), stream)
	if err != nil {
		s.t.Fatal(err)
	}
	var frames [][]byte
	if err := j.Exclusive(s.t.Context(), func() error { frames = s.c.framesOf(m, stream); return nil }); err != nil {
		s.t.Fatal(err)
	}
	for _, raw := range frames {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			s.t.Fatal(err)
		}
		if _, ok := r.Payload.(record.NormalBarrier); ok {
			n++
		}
	}
	return n
}

// syncsUnderCuts cuts B's session at a random moment of each Sync, and wants B to come back
// with its origin open each time. It returns how many of them succeeded.
func (s snapshotClients) syncsUnderCuts(n int, within time.Duration) (good int) {
	s.t.Helper()
	q := fsapi.Command{Operation: fsapi.Sync, Object: s.c.root(1), Durability: fsapi.DirectoryDurability}
	for i := range n {
		done := make(chan error, 1)
		go func() { _, err := s.c.call(1, clientRoot, q); done <- err }()
		time.Sleep(time.Duration(rand.Int64N(int64(within))))
		old := s.sessionOf(1, 0)
		s.cut(1, 0)
		s.next(1, 0, old)
		if err := <-done; err == nil {
			good++
		}
		s.await("three daemons READY", s.allReady)
		o, err := s.serves[1].node.Replication().Origin()
		if err != nil {
			s.t.Fatal(err)
		}
		if err := o.Blocked(); err != nil {
			s.t.Fatalf("cut %d: B's origin on a READY session: %v", i, err)
		}
	}
	return good
}

// At the closed gate, where one Sync asks many times.
func TestReviewLostSyncsAtTheGate(t *testing.T) {
	s := clientsBesideSnapshots(t, time.Hour, true)
	root := s.c.root(1)
	s.c.must(1, createCommand(root, "file"))
	set := s.held(0x85)
	if good := s.syncsUnderCuts(8, 40*time.Millisecond); good != 0 {
		t.Fatalf("%d Syncs succeeded at a closed gate", good)
	}
	s.release(set)
	s.c.again(1, root, "later")
}

// Frames of barriers that nobody attested stay in B's stream. Later writes and Syncs, A's
// copies, a set over them and its restore must take them as they are.
func TestReviewLostSyncsLeaveFrames(t *testing.T) {
	old := evidenceLimits
	evidenceLimits = retentionServeOptions.journals
	defer func() { evidenceLimits = old }()
	s := clientsBesideSnapshots(t, time.Hour, true)
	root := s.c.root(1)
	file := s.c.must(1, createCommand(root, "file")).Attr.Object
	left := 0
	for range 3 {
		good := s.syncsUnderCuts(8, 6*time.Millisecond)
		if left = s.barriersOf(1) - good; left > 0 {
			break
		}
	}
	t.Logf("%d barrier frames without a success", left)
	s.await("a Sync of B", func() bool {
		_, err := s.c.call(1, clientRoot, fsapi.Command{Operation: fsapi.Sync, Object: file, Durability: fsapi.FileDurability})
		return err == nil
	})
	s.c.again(1, root, "of-b")
	s.c.must(2, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("by C")})
	s.c.must(2, fsapi.Command{Operation: fsapi.Sync, Object: file, Durability: fsapi.FileDurability})
	set := s.set(0x86)
	set.captured()
	if _, out, err := set.restored(0); err != nil {
		t.Fatalf("restore: %+v %v", out, err)
	}
	if got := s.names(); !got["file"] || !got["of-b"] {
		t.Fatalf("the set has %v", got)
	}
}
