package normalnode

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Task qb5: what holds an own stream although nothing is written to it any
// more.

// heldRecords is a record book that holds the first n records, or all.
type heldRecords struct {
	n     int
	asked []record.NormalRef
}

func (h *heldRecords) Durable(_ context.Context, refs []record.NormalRef) int {
	h.asked = slices.Clone(refs)
	if h.n < 0 {
		return len(refs)
	}
	return h.n
}

// Snapshot records at 2 and 5 of 8 hold the stream from the first one on that
// the book does not have. A count that makes no sense holds everything or
// nothing more than there is.
func TestSnapshotRecordsInTheBookLetGo(t *testing.T) {
	for held, want := range map[int]uint64{-1: 0, 0: 2, 1: 5, 2: 0, 9: 0} { // 0: no pin
		t.Run(fmt.Sprint(held), func(t *testing.T) {
			t.Parallel()
			f := newGCFixture(t, 1, 1)
			for n := uint64(2); n <= 8; n++ {
				if n == 2 || n == 5 {
					f.writeOwn(ownSnapshotRecord())
				} else {
					f.write(1)
				}
			}
			frames, _ := ownFrames(t, f.src)
			book := &heldRecords{n: held}
			pins, err := ownEvidencePins(t.Context(), id(2), deliveryStream(id(2)), frames, f.src, elsewhere{records: book})
			if err != nil {
				t.Fatal(err)
			}
			if len(book.asked) != 2 || book.asked[0].Sequence != 2 || book.asked[1].Sequence != 5 {
				t.Fatalf("asked for %+v", book.asked)
			}
			if want == 0 && len(pins) != 0 || want != 0 && (len(pins) != 1 || pins[0].From != want) {
				t.Fatalf("pins %+v, want one from %d", pins, want)
			}
		})
	}
}

// The whole service: a snapshot record in the first instance of B's own stream
// goes, in this lifetime's stream and in that of an earlier one, when B's book
// has it.
func TestTrimPassesSnapshotRecordsInTheBook(t *testing.T) {
	for _, relaunch := range []bool{false, true} {
		t.Run(fmt.Sprint(relaunch), func(t *testing.T) {
			w := newTrimWorld(t, 392)
			own := w.own(roleB)
			at := w.writeSnapshotRecord()
			w.write(roleB, 2*trimFrames)
			past := at + trimFrames // in the next instance; not the tail, which may be a checkpoint that nobody owes
			// All frames first, without a tick: each tick with new ones costs A and C one of
			// the few checkpoints that their streams have room for (trimLimits).
			w.await("B's frames at the others", func() bool {
				for _, m := range []int{roleA, roleC} {
					if w.svc[m].current().receiver.Status(own.Stream()).Through < at+2*trimFrames {
						return false
					}
				}
				return true
			})
			w.until("B's frames elsewhere", func() bool { return w.through(roleB, roleA) >= past && w.through(roleB, roleC) >= past })
			book := &heldRecords{n: -1}
			w.options.Retention.Records = book
			w.published = nil
			if relaunch {
				w.relaunch(true)
			} else {
				w.svc[roleB].current().trims.o.Records = book
			}
			w.finishPast(own.Stream(), at)
			if len(book.asked) != 1 || book.asked[0].Sequence != at {
				t.Fatalf("asked for %+v", book.asked)
			}
		})
	}
}

// writeSnapshotRecord appends one to B's own stream and returns its position.
func (w *trimWorld) writeSnapshotRecord() (at uint64) {
	t, j := w.w.t, w.own(roleB)
	t.Helper()
	err := j.Exclusive(t.Context(), func() error {
		at = j.Next()
		r := ownSnapshotRecord()
		p := r.Payload.(record.BackupRelease)
		p.Barrier.Stream, p.Barrier.Creator, p.Released[0].Stream = j.Stream(), w.w.nodes[roleB].launch, j.Stream()
		r.Payload = p
		r.Stream, r.Sequence, r.Operation, r.Creator = j.Stream(), at, p.Set, w.w.nodes[roleB].launch
		b, err := record.EncodeNormal(r)
		if err != nil {
			return err
		}
		_, err = j.Append(t.Context(), b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// leave takes n out of S: a new authority is installed at the others, and
// nobody delivers n's stream any more.
func (m *fullModel) leave(n *fullNode) {
	m.t.Helper()
	m.left = append(m.left, n.id)
	m.nodes = slices.DeleteFunc(m.nodes, func(o *fullNode) bool { return o == n })
	for _, o := range m.nodes {
		m.open(o)
	}
}

// One node writes, one is silent and one has left S, for more than five times
// the frames the writer's stream can hold and over two restarts with a new
// journal. The writer is trimmed on and on, and nothing but new checkpoints
// proves what it holds of the other two: no earlier stream is pinned by them.
func TestStreamGoesOnWithQuietAndDepartedOrigins(t *testing.T) {
	for _, instances := range []int{6, 8} {
		t.Run(fmt.Sprint(instances), func(t *testing.T) {
			t.Parallel()
			m := newFullModel(t, segment.OriginLimits{Instance: segment.Limits{Segments: 16, Bytes: 1 << 20}, Instances: instances})
			busy, quiet, gone := m.nodes[0], m.nodes[1], m.nodes[2]
			for _, n := range []*fullNode{quiet, gone} {
				m.write(n)
				m.write(n)
			}
			for range 3 {
				m.round()
			}
			last := nextSeq(gone.src) - 1
			m.leave(gone)
			for i := range 5 * 16 * instances {
				if i == 100 || i == 200 {
					m.newJournal(busy)
				}
				if !m.takesWork(busy, 4) {
					t.Fatalf("no room for frame %d after %d trims: %+v", i, busy.trims, busy.src.Reserve())
				}
				if i%8 == 7 {
					m.round()
				}
			}
			if busy.trims < 10 {
				t.Fatalf("%d trims", busy.trims)
			}
			m.wantEarlierFree(busy)

			m.left = nil // it comes back under the same stream
			m.open(busy)
			if st := busy.rcv.Status(gone.stream); st.State != receiver.StateOK || st.CheckpointThrough == 0 || st.CheckpointThrough > last {
				t.Fatalf("back in S: %+v, its last frame is %d", st, last)
			}
		})
	}
}

// wantEarlierFree fails when a checkpoint pins a stream of an earlier lifetime.
func (m *fullModel) wantEarlierFree(n *fullNode) {
	m.t.Helper()
	ctx := context.Background()
	frames, _ := ownFramesFrom(m.t, n.src)
	present, err := ownCheckpoints(ctx, n.id, n.stream, frames, n.src)
	if err != nil {
		m.t.Fatal(err)
	}
	for _, src := range n.earlier {
		frames, _ := ownFramesFrom(m.t, src)
		pins, err := ownEvidencePins(ctx, n.id, frames[0].Ref.Stream, frames, src, elsewhere{checkpoints: present})
		if err != nil || len(pins) != 0 {
			m.t.Fatalf("an earlier stream is pinned: %+v %v", pins, err)
		}
	}
}
