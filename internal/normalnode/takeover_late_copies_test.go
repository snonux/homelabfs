package normalnode

import (
	"errors"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// stoppedStore is the answers of node m once it answered D3 of an attempt over the authority of c.
func (c *catchUpWorld) stoppedStore(m int) *participant.Store {
	t := c.w.t
	t.Helper()
	hash, err := record.NormalAuthorityHash(c.w.authority)
	if err != nil {
		t.Fatal(err)
	}
	self := c.w.nodes[m].launch
	key := transition.Key{Attempt: id(93), Code: participant.StepGate, Instance: self.Node}
	raw, err := participant.EncodeAnswer(participant.Answer{Cluster: c.w.authority.Cluster, Key: key, Launch: self, Request: record.Hash{1},
		Results: []participant.Result{{Predecessor: hash, Outcome: participant.Done}}})
	if err != nil {
		t.Fatal(err)
	}
	disk, dir := newSyncDisk(t), participant.Directory
	for _, next := range []string{"", "/" + c.w.authority.Cluster.String(), "/" + key.Attempt.String()} {
		dir += next
		if err := disk.Mkdir(t.Context(), dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f, err := disk.Open(t.Context(), dir+"/s00019.hfsntpa", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt(t.Context(), raw, 0)
	if err = errors.Join(err, f.Sync(t.Context()), f.Close()); err != nil {
		t.Fatal(err)
	}
	s, err := participant.OpenStore(t.Context(), disk, c.w.authority.Cluster, self.Node)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Held(hash); !errors.Is(err, participant.ErrGatesStopped) {
		t.Fatal(err)
	}
	return s
}

// Behind the stop of B a living A goes on to send what the copy is behind. B takes as much as its report has room for and no more, the frames of C
// all the same, and A does not hear that B has what it refused. C, which no step stopped, takes all.
func TestAStoppedNodeTakesNoMoreThanItsReport(t *testing.T) {
	c := newCatchUpWorld(t, 64)
	c.openAll()
	c.write(roleA, 3)
	everywhere := func(from int, n uint64, to ...int) func() bool {
		return func() bool {
			for _, m := range to {
				if c.through(from, m) < n {
					return false
				}
			}
			return true
		}
	}
	c.until("the frames of before", everywhere(roleA, 3, roleB, roleC))
	b := c.service(roleB)
	frame := ownFrameOf(t, c.own(roleA).Stream(), 4, c.w.nodes[roleA].launch)
	store := c.stoppedStore(roleB)
	b.mu.Lock()
	b.takeover = &takeoverStart{answers: store}
	b.lateCopies.most = 5 * record.WorkOf(frame)
	b.mu.Unlock()
	c.write(roleA, 9)
	c.write(roleC, 9)
	c.until("all frames but those", func() bool {
		return everywhere(roleA, 12, roleC)() && everywhere(roleC, 9, roleB)() && c.reported(roleB, "late frames refused")
	})
	for range 50 {
		c.tick()
	}
	b.lateCopies.mu.Lock()
	took := b.lateCopies.took
	b.lateCopies.mu.Unlock()
	if got := c.through(roleA, roleB); got < 3+4 || got >= 12 || took > b.lateCopies.most || took < b.lateCopies.most-record.WorkOf(frame) { // receiver checkpoints are among them
		t.Fatalf("B has %d frames of A, and took %d bytes of %d behind the stop", got, took, b.lateCopies.most)
	}
	n := 0
	for _, r := range c.reports[roleB] {
		if r[:min(len(r), 4)] == "late" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("B says it %d times", n)
	}
}
