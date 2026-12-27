//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The write floor on real small disks, with the daemon's own question (task hb5). They need a
// tmpfs, like the tests of archive_review3_test.go.

// floorOf is the write floor that the status of node m names.
func (s *catchUpCluster) floorOf(m int) (floor uint64) {
	s.t.Helper()
	s.await("the floor", func() bool {
		if a := s.retention(m).Archive; a != nil {
			floor = a.Floor
		}
		return floor > 0
	})
	return floor
}

// ownDiskSlots is everyFourSlots with a producer that asks its own disk too. A session that is
// idle for the timeout ends and is dialled again (sessionreturn_test.go), and a call in that gap
// is refused. A full disk stops the copies, so on a slow machine 20 s of nothing do occur here.
func ownDiskSlots() serveOptions {
	opts := retentionServeOptions
	opts.timeout = time.Minute // the maximum
	opts.checkpoints = func(o *normalnode.ClientCheckpoints) { o.Interval, o.Slots = 20*time.Millisecond, 4 }
	return opts
}

// leave fills dir until no more than free bytes are left. It only adds to what an earlier call
// put there, so no look finds more room meanwhile.
func leave(t *testing.T, dir string, free uint64) {
	t.Helper()
	have := freeOf(t, dir)
	if have <= free {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "ballast"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Write(make([]byte, have-free))
	if err := errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
}

// leaveNothing takes the last byte of node m's disk while the node has nothing on its way. No
// client may write meanwhile, and no checkpoint of A may be due.
//
// The floor cannot rule out that somebody else takes the last bytes between a look of the node
// and the write behind it (Checkpoints-W3-daemon-wiring.md, "What still gets past it"). Then the
// journal is closed until a restart. Without clients the node still writes its receiver
// checkpoints and the copies. So first the disk is filled to where each look refuses those, with
// room for one that looked before. Look and write are under one lock (receiver.Receiver), and
// each step of the catch-up takes that lock before it asks for the free space that the status
// shows. So the second, smaller number there says that a whole step ran after the first
// filling: what had looked before has ended.
//
// A restart after the closed journal, to see that nothing is missing, is no way here: over
// clients' data a node refuses the next authority (TestNewAuthorityOverDataOnAllThree).
func (s *catchUpCluster) leaveNothing(m int, dir string) {
	s.t.Helper()
	floor := s.floorOf(m)
	for _, free := range []uint64{floor / 4, floor / 8} { // copies and checkpoints stop at floor/2
		leave(s.t, dir, free)
		s.await("a look at the filled disk", func() bool {
			a := s.retention(m).Archive
			return a != nil && a.Error == "" && a.Free <= free
		})
	}
	if err := s.serves[0].node.Replication().SlotWait(); err != nil {
		s.t.Fatal(err)
	}
	ballast(s.t, dir)
}

func (s *catchUpCluster) try(m int, name string) error {
	_, err := s.call(m, clientRoot, createCommand(s.root(m), name))
	return err
}

func (s *catchUpCluster) sees(m int, name string) error {
	_, err := s.call(m, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: s.root(m), Name: name, Unreferenced: true})
	return err
}

// A, B and C full in turn, below the floor and to the last byte. A full B or C refuses its own
// writes with NO_SPACE and is no reason for the others to stop. A full A refuses everybody's.
// Reads go on everywhere, no slot stays open, and with room again everything goes on by itself,
// the copies too.
func TestWriteFloor(t *testing.T) {
	for full, role := range []string{"A", "B", "C"} {
		for _, last := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s last byte %v", role, last), func(t *testing.T) {
				t.Parallel()
				s := newCheckpointCluster(t)
				dir := s.smallDisk(full, 64<<20)
				s.run(ownDiskSlots())
				s.must(1, createCommand(s.root(1), "one"))
				s.must(2, createCommand(s.root(2), "two"))
				if last {
					s.leaveNothing(full, dir)
				} else {
					leave(t, dir, s.floorOf(full)-4096)
				}
				before := freeOf(t, dir)
				for n := range 4 {
					for m := 1; m <= 2; m++ {
						err := s.try(m, fmt.Sprint("full ", m, n))
						if refused := full == 0 || full == m; refused && !errors.Is(err, fsapi.NoSpace) || !refused && err != nil {
							t.Errorf("node %d: %v", m, err)
						}
						if err := s.sees(m, "one"); err != nil {
							t.Errorf("node %d reads: %v", m, err)
						}
					}
				}
				if err := s.serves[0].node.Replication().SlotWait(); err != nil {
					t.Error(err)
				}
				if last && freeOf(t, dir) != before {
					t.Errorf("%d bytes free, %d before", freeOf(t, dir), before)
				}
				if err := os.Remove(filepath.Join(dir, "ballast")); err != nil {
					t.Fatal(err)
				}
				for m := 1; m <= 2; m++ {
					if err := s.try(m, fmt.Sprint("again ", m)); err != nil {
						t.Errorf("node %d with room again: %v", m, err)
					}
				}
				for m := 1; m <= 2; m++ {
					s.converged(m, s.own(m), s.lastResult(m))
				}
			})
		}
	}
}

// Writes alone fill a small disk of each node in turn until the floor refuses. What was granted
// is done, nothing is in doubt, and the disk keeps the room that is kept for granted writes.
func TestWriteFloorIsReachedByWriting(t *testing.T) {
	for full, role := range []string{"A", "B", "C"} {
		t.Run(role, func(t *testing.T) {
			t.Parallel()
			s := newCheckpointCluster(t)
			dir := s.smallDisk(full, 64<<20)
			s.run(ownDiskSlots())
			file := s.must(2, createCommand(s.root(2), "file")).Attr.Object
			floor := s.floorOf(full)
			leave(t, dir, floor+2<<20)
			writer, refused, end := max(1, full), 0, time.Now().Add(10*time.Minute) // for a hang only
			for n := 0; refused < 5 && time.Now().Before(end); n++ {
				_, err := s.call(writer, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: make([]byte, 16<<10)})
				if errors.Is(err, fsapi.NoSpace) {
					refused++
				} else if err != nil {
					t.Fatalf("write %d: %v", n, err)
				}
			}
			free := freeOf(t, dir)
			t.Logf("%d bytes free of a floor of %d", free, floor)
			if refused < 5 || free >= floor || free < floor/2 {
				t.Errorf("refused %d times, %d bytes free, the floor is %d", refused, free, floor)
			}
			if err := s.serves[0].node.Replication().SlotWait(); err != nil {
				t.Error(err)
			}
		})
	}
}

// While a node does not know how much is free it begins nothing either, but a client may try
// again. With an answer it goes on. A node that is not asked for a write stops nobody.
func TestWriteFloorWithoutAnAnswer(t *testing.T) {
	s := newCheckpointCluster(t)
	var silent atomic.Int32
	silent.Store(-1)
	opts := everyFourSlots()
	opts.assemble = func(c Config, disk *vfs.OS, r *normalnode.ReplicationConfig) {
		me := slices.IndexFunc(s.configs[:], func(o Config) bool { return o.NodeID == c.NodeID })
		r.Client.Space = func(ctx context.Context) (vfs.Space, error) {
			if int(silent.Load()) == me {
				return vfs.Space{}, syscall.EIO
			}
			return disk.Space(ctx)
		}
	}
	s.run(opts)
	for mute := range s.configs {
		silent.Store(int32(mute))
		for m := 1; m <= 2; m++ {
			err := s.try(m, fmt.Sprint("mute ", mute, m))
			if refused := mute == 0 || mute == m; refused && !errors.Is(err, fsapi.Unavailable) || !refused && err != nil {
				t.Errorf("node %d while %d is mute: %v", m, mute, err)
			}
		}
		silent.Store(-1)
		for m := 1; m <= 2; m++ {
			if err := s.try(m, fmt.Sprint("after ", mute, m)); err != nil {
				t.Errorf("node %d after %d was mute: %v", m, mute, err)
			}
		}
	}
}

// What one granted write really puts on the disk of each node, against what the floor keeps for
// it: the largest write, the longest name and the longest link.
func TestWriteFloorHoldsASlot(t *testing.T) {
	s := newCheckpointCluster(t)
	s.run(everyFourSlots())
	file := s.must(2, createCommand(s.root(2), strings.Repeat("n", 255))).Attr.Object
	s.must(1, fsapi.Command{Operation: fsapi.Write, Object: file, Data: make([]byte, 16<<10)})
	s.must(1, fsapi.Command{Operation: fsapi.SymlinkOp, Parent: s.root(1), Name: strings.Repeat("l", 255), Data: []byte(strings.Repeat("t", 4095))})
	s.must(2, fsapi.Command{Operation: fsapi.Write, Object: file, Offset: 16 << 10, Data: make([]byte, 16<<10)})
	floor := s.floorOf(0)
	streams := []record.OriginStream{s.own(0), s.own(1), s.own(2)}
	for m := 1; m <= 2; m++ {
		s.converged(m, s.own(m), s.lastResult(m))
	}
	s.stop()
	const slots, frames, overhead = 4, 8, 128 << 10 // floorSlots (twice, for the copies), floorFrames, floorFrameDisk
	most := floor/slots/frames - overhead
	for m := range s.configs {
		count, size := map[record.NormalRef]int{}, 0
		for _, stream := range streams {
			for _, raw := range s.framesOf(m, stream) {
				if grant, ok := grantOf(t, raw); ok {
					count[grant]++
					size = max(size, len(raw))
				}
			}
		}
		n := slices.Max(slices.Collect(maps.Values(count)))
		t.Logf("node %d: %d slots, %d frames at most, the largest of %d bytes of %d", m, len(count), n, size, most)
		if len(count) != 4 || n > frames || uint64(size) > most {
			t.Errorf("node %d: more than the floor keeps", m)
		}
	}
}

// grantOf names the slot of a frame.
func grantOf(t *testing.T, raw []byte) (grant record.NormalRef, ok bool) {
	t.Helper()
	r, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	switch p := r.Payload.(type) {
	case record.NormalGrant:
		grant, err = record.NormalReference(raw)
	case record.OriginFragment:
		grant, err = record.NormalReference(p.GrantBytes)
	case record.OriginChoice:
		grant = p.Grant
	case record.SlotSelection:
		grant = p.Grant
	case record.NormalResult:
		grant = p.Grant
	case record.MemoryAcceptance:
		grant = p.Grant
	default:
		return grant, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return grant, true
}
