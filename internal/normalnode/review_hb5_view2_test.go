package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// behindTheRebuild calls f once for each file of a copy that the part of the inspection behind
// the rebuild reads.
func (v *viewWorld) behindTheRebuild(i int, f func()) {
	c := v.svc[i]
	v.hook[i].reads.set(nil)
	c.viewer = func(ctx context.Context, slot uint64) (*logicalview.Store, record.SelectedRef, error) {
		v.hook[i].reads.set(nil)
		s, cut, err := c.replicaView(ctx, slot)
		v.hook[i].reads.set(f)
		return s, cut, err
	}
}

func (v *viewWorld) inspects(i int, slot uint64, what string) ReplicaInspection {
	v.t.Helper()
	got, err := v.svc[i].InspectReplica(v.t.Context(), v.volume(), slot)
	if err != nil || got.Digest != v.want[slot] || got.Received != slot || got.JournalReceived < got.JournalDurable {
		v.t.Fatalf("%s: %+v, %v", what, got, err)
	}
	return got
}

// notYetFed are the frames that node i lacks of node j.
func (v *viewWorld) notYetFed(i, j int) (out [][]byte) {
	v.t.Helper()
	for {
		raw, _, err := v.read[[2]int{i, j}].Next(v.t.Context())
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			v.t.Fatal(err)
		}
		out = append(out, raw)
	}
}

// Frames, checkpoints and an exclusive user of the round come between any two reads: so no lock
// is held over one, and a healthy node whose copies grow is not refused.
func TestReview2InspectionOfAGrowingCopy(t *testing.T) {
	v, last := mixedViews(t, 9201)
	for n := range 3 {
		v.writes(roleC, fmt.Sprint("later ", n))
	}
	v.net.settle()
	c := v.svc[roleB]
	type pending struct {
		from int
		raw  []byte
	}
	var todo []pending
	for _, j := range []int{roleA, roleC} {
		for _, raw := range v.notYetFed(roleB, j) {
			todo = append(todo, pending{j, raw})
		}
	}
	all, reads := len(todo), 0
	v.behindTheRebuild(roleB, func() {
		reads++
		if len(todo) == 0 {
			return
		}
		p := todo[0]
		todo = todo[1:]
		c.mu.Lock()
		c.mu.Unlock() //nolint:staticcheck // only that nobody holds it
		if _, err := c.ingest(t.Context(), v.nodes[p.from].launch.Node, p.raw); err != nil {
			t.Error(err)
		}
		if err := c.current().receiver.Flush(t.Context()); err != nil {
			t.Error(err)
		}
	})
	v.inspects(roleB, last, "a copy that grows")
	if all == 0 || len(todo) != 0 {
		t.Fatalf("%d of %d frames did not arrive in %d reads", len(todo), all, reads)
	}
	v.unused(roleB)
}

// A stop at each read behind the rebuild: an error of the context, no answer, the memory is back.
func TestReview2InspectionCancelledAtEachRead(t *testing.T) {
	v, last := mixedViews(t, 9202)
	for at := 0; ; at++ {
		ctx, cancel := context.WithCancel(t.Context())
		n := 0
		v.behindTheRebuild(roleB, func() {
			if n == at {
				cancel()
			}
			n++
		})
		got, err := v.svc[roleB].InspectReplica(ctx, v.volume(), last)
		cancel()
		if n <= at {
			if err != nil || at < 20 {
				t.Fatal(at, err)
			}
			return
		}
		if !errors.Is(err, context.Canceled) || got != (ReplicaInspection{}) {
			t.Fatalf("read %d: %+v, %v", at, got, err)
		}
		v.unused(roleB)
		at += 3
	}
}

// Healthy states that must not be refused: a gap behind the slot, a copy that is still empty, an
// older slot, and on each node.
func TestReview2HealthyNodesAreNotRefused(t *testing.T) {
	v := newViewWorld(t, 9203)
	v.writes(roleB, "one") // C wrote nothing
	v.seen()
	v.writes(roleB, "two")
	last := v.seen()
	for i := range v.nodes {
		v.fed(i)
		if i != roleC {
			if _, err := v.svc[i].current().receiver.Need(t.Context(), v.svc[roleC].current().own.Stream()); err != nil {
				t.Fatal(err)
			}
		}
	}
	v.flushed()
	for i := range v.nodes {
		v.inspects(i, last, fmt.Sprint("node ", i))
		v.inspects(i, 1, fmt.Sprint("an older slot, node ", i))
	}
	v.writes(roleC, "three")
	v.net.settle()
	raws := v.notYetFed(roleB, roleA)
	if len(raws) < 2 {
		t.Fatal(len(raws))
	}
	if _, err := v.svc[roleB].ingest(t.Context(), v.nodes[roleA].launch.Node, raws[len(raws)-1]); err != nil {
		t.Fatal(err)
	}
	if v.svc[roleB].current().receiver.Status(v.svc[roleA].current().own.Stream()).HoleAt == 0 {
		t.Fatal("no gap")
	}
	v.inspects(roleB, last, "a gap behind the slot")
}

// A wrong byte at several places of every frame, in the copies and in the own journal, on B and
// on A: no answer for any of them now.
func TestReview2NoAnswerWithAWrongByte(t *testing.T) {
	v, last := mixedViews(t, 9204)
	for _, i := range []int{roleB, roleA} {
		disk, files := v.hook[i].Simulator, diskFiles(t, v.hook[i].Simulator)
		write := func(name string, at int, b byte) {
			f, err := disk.Open(t.Context(), name, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.WriteAt(t.Context(), []byte{b}, int64(at))
			if err := errors.Join(err, f.Close()); err != nil {
				t.Fatal(err)
			}
		}
		view := v.svc[i].replicaView // only the reading behind it is attacked
		s, cut, err := view(t.Context(), last)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		for n, f := range v.framesOnDisk(i) {
			raw := files[f.name]
			for _, at := range []int{0, 9 + n%7, len(raw) / 3, len(raw) - 1} {
				write(f.name, at, raw[at]^0x20)
				_, _, err := v.svc[i].certified(t.Context(), v.svc[i].current(), cut, nil)
				write(f.name, at, raw[at])
				if err == nil {
					t.Errorf("node %d: byte %d of frame %d (kind %d) of %s", i, at, f.ref.Sequence, f.ref.Kind, f.name)
				}
			}
		}
		v.inspects(i, last, "healed")
	}
}

// The own journal of an earlier lifetime is a journal of the volume on this disk, too. The
// document says that every one is read; one of its frames is gone.
func TestReview2EarlierOwnJournal(t *testing.T) {
	v, last := mixedViews(t, 9205)
	c := v.svc[roleB]
	own := c.current().own
	cur, err := own.Cursor(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _, err := cur.Next(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	f.Stream.Journal = fsapi.UUID{0x92, 5, 6: 0x40, 8: 0x80, 15: 1}
	f.Creator.Incarnation[0] ^= 1
	if raw, err = record.EncodeNormal(f); err != nil {
		t.Fatal(err)
	}
	j, err := c.journals.Journal(t.Context(), f.Stream)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.Append(t.Context(), raw); err != nil {
		t.Fatal(err)
	}
	if err := c.end(); err != nil {
		t.Fatal(err)
	}
	v.begins(roleB)
	if n := len(c.current().earlier); n != 1 || c.current().unknown != nil {
		t.Fatal(n, c.current().unknown)
	}
	v.inspects(roleB, last, "with an earlier journal")
	for _, h := range v.framesOnDisk(roleB) {
		if h.ref.Stream == f.Stream {
			if err := v.hook[roleB].Rename(t.Context(), h.name, h.name+".gone"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got, err := c.InspectReplica(t.Context(), v.volume(), last); err == nil {
		t.Error("an answer although a frame of an earlier own journal is gone", got.Slot)
	} else if !strings.Contains(err.Error(), "journal") {
		t.Error(err)
	}
}
