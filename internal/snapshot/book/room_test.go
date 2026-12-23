package book

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/vfs"
)

// roomLink refuses every write as normalnode.SnapshotLink.Place does when the
// stream has no room (TestSnapshotPlaceWithoutRoom there).
type roomLink struct{ *link }

func (roomLink) Place(context.Context, record.UUID, any) ([]byte, error) {
	return nil, fmt.Errorf("position 2: %w", segment.ErrNoRoom)
}

// N1 and N2 of the fourth bb5 review. A record that is refused for want of room
// was not written. The book has no doubt then, also once the stream went on and
// a trim passed the position, and the error does not speak of a doubt.
func TestRefusedForRoomLeavesNoDoubt(t *testing.T) {
	for _, trimmed := range []bool{false, true} {
		t.Run(fmt.Sprintf("trimmed=%v", trimmed), func(t *testing.T) {
			a, b := newNode(t, 1), newNode(t, 2)
			_, l := join(t, a, b)
			r, err := a.book.Join(t.Context(), roomLink{l}, l.auth)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.place(t.Context(), set, requested()); err != nil { // position 1
				t.Fatal(err)
			}
			for range 2 { // no set began, so the service goes on
				if _, err := try(t, r, requested()); !errors.Is(err, segment.ErrNoRoom) || !errors.Is(err, barrier.ErrNoSetRoom) || errors.Is(err, barrier.ErrRefused) || errors.Is(err, barrier.ErrUncertain) {
					t.Errorf("request: %v", err)
				}
				if err := r.Settle(t.Context()); err != nil {
					t.Errorf("settle after a refused request: %v", err)
				}
			}
			end := requested()
			end.Phase, end.Previous, end.Reason = record.SnapshotAborted, &record.NormalRef{Stream: a.stream, Sequence: 1, Creator: a.book.self, Kind: record.NormalSnapshotBarrierKind}, 4
			for range 2 { // the service stops at the first refusal
				if _, err := try(t, r, end); !errors.Is(err, segment.ErrNoRoom) || !errors.Is(err, barrier.ErrRefused) || errors.Is(err, barrier.ErrUncertain) {
					t.Errorf("append: %v", err)
				}
			}
			if err := r.Settle(t.Context()); !errors.Is(err, barrier.ErrRefused) {
				t.Errorf("settle: %v", err)
			}
			fillAndTrim(t, a, trimmed)
			for range 2 { // the next installs, A as B of the other node
				if _, err := (&link{a: b, b: a}).join(t.Context()); err != nil {
					t.Errorf("the next pair: %v", err)
				}
				if _, err := a.book.Entries(t.Context()); err != nil {
					t.Errorf("A's own book: %v", err)
				}
			}
			a.crash()
			if _, err := a.book.Entries(t.Context()); err != nil {
				t.Errorf("after a restart: %v", err)
			}
		})
	}
}

// fillAndTrim appends the positions 2 to 8 to a's stream, in instances of three
// frames, and with trim removes the first two instances as retention.Trim does.
func fillAndTrim(t *testing.T, a *node, trim bool) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	src, err := segment.OpenRollingOriginSource(ctx, a.sim, a.stream, segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 64 << 10}, Instances: 8})
	must(err)
	refs := map[uint64]record.NormalRef{}
	put := func(payload any) {
		t.Helper()
		frame, err := a.frame(id(0x66), payload)
		must(err)
		refs[a.next], err = src.Append(ctx, frame)
		must(err)
		a.next++
	}
	for a.next <= 8 {
		other := requested()
		other.Set = id(0x66)
		put(other)
	}
	if !trim {
		return
	}
	dir := segment.OriginDirectory(a.stream)
	d, err := a.sim.OpenDir(ctx, dir)
	must(err)
	entries, _ := d.ReadDir(ctx, 64)
	must(d.Close())
	var frames, seals []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name, ".hfsn") {
			frames = append(frames, e.Name)
		} else {
			seals = append(seals, e.Name)
		}
	}
	slices.Sort(frames)
	slices.Sort(seals)
	if len(frames) != 8 || len(seals) != 2 {
		t.Fatalf("frames %v, seals %v", frames, seals)
	}
	seal, checkpoint := sha256.Sum256(readFile(t, a.sim, dir+"/"+seals[1])), record.Hash{7}
	floors := make([]record.CategoryFloor, record.RetentionCategories)
	for i := range floors {
		floors[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorNone}
	}
	put(record.SourceRelease{Authority: record.Hash{8}, Stream: a.stream, Through: 6, Last: refs[6], Index: 1, Seal: seal, Checkpoint: checkpoint, Lease: id(0x31), Floors: floors})
	anchor, err := segment.EncodeOriginAnchor(segment.OriginAnchor{Index: 2, First: 7, PreviousSeal: seal, LastHash: refs[6].SHA256, Basis: segment.AnchorRelease, Ref: refs[9], Checkpoint: checkpoint})
	must(err)
	f, err := a.sim.Open(ctx, dir+"/"+segment.OriginAnchorName(2), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	must(err)
	_, err = f.WriteAt(ctx, anchor, 0)
	must(errors.Join(err, f.Sync(ctx), f.Close(), a.sim.SyncDir(ctx, dir)))
	for _, name := range append(frames[:6:6], seals...) {
		must(a.sim.Unlink(ctx, dir+"/"+name))
	}
	must(a.sim.SyncDir(ctx, dir))
	must(src.Reopen(ctx)) // the trimmed stream is sound
}

func readFile(t *testing.T, fsys vfs.FS, name string) []byte {
	t.Helper()
	f, err := fsys.Open(t.Context(), name, os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 4096)
	n, _ := f.ReadAt(t.Context(), b, 0)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return b[:n]
}
