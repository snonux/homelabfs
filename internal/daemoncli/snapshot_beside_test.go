package daemoncli

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Snapshot sets from the producer beside clients (task cb5): all_origin_snapshot_holder with all_origin_checkpoints and
// all_origin_retirement, which a takeover needs. Everything goes through the client path of a daemon.

func besideProducer(c *Config) {
	withRetention(c)
	c.AllOriginSnapshotHolder, c.AllOriginSnapshotCheckpoints = testHolder, false
	c.AllOriginClientIO, c.AllOriginCheckpoints, c.AllOriginRetirement = true, true, true
}

// fill makes changes until the producer published k checkpoints more. One in four is a new name, the others fill "file 0" again: the volume
// of this test is small.
func (s snapshotClients) fill(want map[string]bool, k uint64) {
	s.t.Helper()
	node := s.serves[0].node
	o, _ := node.CheckpointObservation()
	for end, n := o.Published+k, 0; ; n++ {
		if o, _ = node.CheckpointObservation(); o.Published >= end {
			return
		}
		if n > 400 {
			s.t.Fatalf("no %d checkpoints: %+v", end, o)
		}
		m := 1 + n%2
		root := s.c.root(m)
		if n%4 == 0 {
			name := fmt.Sprint("file ", len(want))
			s.roomy(m, createCommand(root, name))
			want[name] = true
			continue
		}
		file := s.c.must(m, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "file 0", Unreferenced: true}).Attr.Object
		s.roomy(m, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(fmt.Sprint("write ", n))})
	}
}

// roomy makes a change, and tries again while it hears "later": a node that has just started, or a full view that waits for a checkpoint.
// NO_SPACE is no such answer. The observation names its reason, as a disk that is too full for a checkpoint.
func (s snapshotClients) roomy(m int, c fsapi.Command) {
	s.t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		_, err := s.c.call(m, clientRoot, c)
		if err == nil {
			return
		}
		if !errors.Is(err, fsapi.Unavailable) || time.Now().After(end) {
			s.t.Fatalf("daemon %d, operation %d: %v; %+v", m, c.Operation, err, s.observed())
		}
	}
}

// Each set restores to all that was acknowledged before it, though most of its claims left the view long before. While a set is held the
// loop publishes nothing, however often it looks; after the release it goes on, and so do the clients.
func TestSnapshotFromTheProducerBesideClients(t *testing.T) {
	old := evidenceLimits
	evidenceLimits = retentionServeOptions.journals
	defer func() { evidenceLimits = old }()
	s := clientsBesideSnapshotsWith(t, 20*time.Millisecond, true, besideProducer)
	want := map[string]bool{}
	s.fill(want, 3)
	for id := byte(0x91); id < 0x93; id++ { // nothing is written before the second one, so both are of the same checkpoint
		set := s.set(id)
		s.hold(set.id, s.auth)
		s.awaitPhase(set.id, "HELD")
		held := s.names()
		o := s.observed()
		time.Sleep(300 * time.Millisecond) // 15 looks of the loop
		if now := s.observed(); now.Published != o.Published || now.Current != o.Current {
			t.Fatalf("the loop went on under HELD: %+v, then %+v", o, now)
		}
		if _, err := s.c.call(1, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: s.c.root(1), Name: "file 0", Unreferenced: true}); err != nil {
			t.Fatalf("a read under HELD: %v", err)
		}
		for _, x := range s.allow.Entries {
			if err := set.ack(x); err != nil {
				t.Fatal(err)
			}
		}
		if st := s.awaitPhase(set.id, "RELEASED"); *st.Outcome != "CAPTURED" || !st.Pinned {
			t.Fatalf("%+v", st)
		}
		got := set.restoredNames()
		for name := range want {
			if !got[name] || !held[name] {
				t.Fatalf("set %x lacks %q: restored %d, held %d of %d names", id, name, len(got), len(held), len(want))
			}
		}
		if len(got) != len(want) {
			t.Fatalf("set %x restores %d names, %d were made", id, len(got), len(want))
		}
	}
	s.fill(want, 3)
	t.Logf("%d names in the end, %+v", len(want), s.observed())
	if r := s.serves[0].node.Replication().SnapshotHolds(); len(r) != 0 {
		t.Fatalf("holds %v", r)
	}
}

// Writes from both origins that do not stop: every set restores to what was acknowledged before it.
func TestSnapshotsFromTheProducerBesideClientsUnderLoad(t *testing.T) {
	snapshotsUnderLoad(t, clientsBesideSnapshotsWith(t, time.Millisecond, false, besideProducer))
}
