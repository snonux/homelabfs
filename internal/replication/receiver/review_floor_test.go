package receiver

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Second look of the review of the write floor (REVIEW-hb5-floor.md, F2). Hundreds of streams
// have a release at once, on a node that has only what it keeps, while the open write goes on. Each
// checkpoint takes the most that a frame may take, and the disk may answer one frame late.
// The rule is that of internal/normalnode/write_floor.go. All of them together take the second slot
// and no more, whatever the open write still needs stays, and later passes write nothing twice.
func TestReviewManyAwaitedCheckpoints(t *testing.T) {
	const (
		streams = 300
		frame   = 2048 + 128<<10  // CheckpointRoomBytes and floorFrameDisk
		part    = 4<<10 + 256<<10 // one frame of a granted write
		slot    = 8 * part        // floorFrames
		kept    = 2 * slot        // floorSlots
	)
	if segment.CheckpointRoomBytes != 2048 {
		t.Fatal("the numbers of this test are old")
	}
	for _, c := range []struct {
		name string
		late bool  // the disk's answer is one frame old
		goes bool  // the open write goes on between the checkpoints; else it needs all of its slot after them
		most int64 // what the open write may lack in the end
	}{
		{"a current answer", false, false, 0},
		{"a current answer, the write goes on", false, true, 0},
		{"one frame late", true, false, frame},
		{"one frame late, the write goes on", true, true, frame},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newLab(t, segment.OriginLimits{})
			l.mustKeep(l.sim, true)
			var all []*foreign
			for n := range streams {
				f := newForeign(t, origins[n%len(origins)])
				f.stream.Journal = record.UUID{0x40, byte(n >> 8), byte(n), 1}
				all = append(all, f)
				l.ingest(f.next())
				l.ingest(f.release())
			}
			started, extra, open, passes := l.own.Next(), int64(0), int64(8), 0
			free := func() int64 { // what is really left
				return kept + extra - int64(l.own.Next()-started)*frame - (8-open)*part
			}
			lowest, asked, before := int64(kept), 0, int64(kept)
			l.rcv.cfg.OwnRoom = func(awaited bool) bool {
				if !awaited {
					t.Error("not awaited")
				}
				if asked++; c.goes && asked%5 == 0 && open > 0 {
					open-- // the open write goes on between two checkpoints
				}
				says := free()
				if c.late {
					says, before = before, says
				}
				return says >= slot+frame
			}
			pass := func() {
				l.advance(time.Hour)
				l.flush()
				passes++
				if left := free() - open*part; left < lowest {
					lowest = left
				}
			}
			for range 5 {
				pass()
			}
			wrote := l.own.Next() - started
			t.Logf("%d of %d checkpoints, %d frames of the open write left, at least %d bytes beside them", wrote, streams, open, lowest)
			if wrote == 0 || wrote >= streams || lowest < -c.most {
				t.Errorf("%d checkpoints, %d bytes beside what the open write needs", wrote, lowest)
			}
			extra = 1 << 40
			for range 5 {
				pass()
			}
			for _, f := range all {
				if s := l.rcv.Status(f.stream); s.CheckpointThrough != 2 || s.Blocked || s.Pending {
					t.Fatalf("with room: %+v", s)
				}
			}
			if n := l.own.Next() - started; n > streams+1 { // and the open of the stream
				t.Errorf("%d frames for %d streams", n, streams)
			}
		})
	}
}

// A copy with many small checkpoints in front of a release, on a node that has only what it keeps
// (hb5-floor-trim). Each takes the most that a frame may take. The open slot keeps all of its room. The
// checkpoints took the rest, and the release behind them found none. By the rule of write_floor.go
// they leave its room now (T3, closed), and that of its own checkpoint and of a release of this node.
// With more in front than fit the release does not get there: this node must trim for itself first.
func TestReviewManyCopiedCheckpointsBeforeARelease(t *testing.T) {
	const frame, slot = 2048 + 128<<10, 8 * (4<<10 + 256<<10)
	for _, front := range []int{10, 60} {
		l := newLab(t, segment.OriginLimits{})
		l.mustKeep(l.sim, true)
		f := newForeign(t, origins[0])
		l.ingest(f.next())
		free := int64(2 * slot)
		l.rcv.cfg.Room = func(size int, kind CopyFrame) bool {
			need := map[CopyFrame]int64{CopiedRelease: 5, CopiedCheckpoint: 6}[kind]
			if need == 0 || free < slot+need*frame {
				return false
			}
			free -= frame
			return true
		}
		took := 0
		for range front {
			if l.ingest(f.nextCheckpoint()).Action == Appended {
				took++
			}
		}
		last := l.ingest(f.release()).Action
		t.Logf("%d in front: %d taken, the release: %v, %d bytes above the slot", front, took, last, free-slot)
		if free < slot {
			t.Error("the open slot lost room")
		}
		if front == 60 && took == front {
			t.Error("nothing was refused")
		}
		if (last == Appended) != (took == front) {
			t.Errorf("with %d in front the release is %v", front, last)
		}
	}
}
