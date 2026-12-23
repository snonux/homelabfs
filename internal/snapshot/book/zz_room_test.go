package book

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// roomLink refuses one write the way normalnode.SnapshotLink.Place does when
// the source has no room: with the frame and segment.ErrNoRoom.
type roomLink struct{ *link }

func (l roomLink) Place(_ context.Context, set record.UUID, payload any) ([]byte, error) {
	frame, err := l.a.frame(set, payload)
	return frame, errors.Join(err, segment.ErrNoRoom)
}

// Probe for N1 of REVIEW-bb5-4.md (branch bb5-review-4). A record is refused at
// position 2 of a stream that goes on, because REQUESTED is refused before the
// gate closes. trimmed: a trim then goes past it.
//
// It passes on the faulty code: with trimmed it expects the book to fail until
// the restart. After the fix the book must answer in both cases. roomLink
// copies what SnapshotLink.Place returns today, the frame with ErrNoRoom. If
// the fix is in Place, change roomLink to return no frame as well, and test
// Place itself in normalnode.
//
//	go test -count=1 -v -run TestReviewRefusedForRoom ./internal/snapshot/book/
func TestReviewRefusedForRoom(t *testing.T) {
	for _, trimmed := range []bool{false, true} {
		a, b := newNode(t, 1), newNode(t, 2)
		_, l := join(t, a, b)
		r, err := a.book.Join(t.Context(), roomLink{l}, l.auth)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.place(t.Context(), set, requested()); err != nil { // makes the directory; position 1
			t.Fatal(err)
		}
		src, err := segment.OpenRollingOriginSource(t.Context(), a.sim, a.stream, segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 64 << 10}, Instances: 8})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := try(t, r, requested()); !errors.Is(err, segment.ErrNoRoom) || !errors.Is(err, barrier.ErrUncertain) {
			t.Fatal(err)
		}
		t.Logf("trimmed %v: %d frames in doubt after the refusal", trimmed, len(a.book.doubt))
		refs := map[uint64]record.NormalRef{}
		put := func(payload any) {
			frame, err := record.EncodeNormal(record.NormalRecord{Stream: a.stream, Sequence: a.next, Operation: id(0x66), Creator: a.launch(), Payload: payload})
			if err != nil {
				t.Fatal(err)
			}
			ref, err := src.Append(t.Context(), frame)
			if err != nil {
				t.Fatal(err)
			}
			refs[a.next] = ref
			a.next++
		}
		for a.next <= 8 {
			other := requested()
			other.Set = id(0x66)
			put(other)
		}
		dir := segment.OriginDirectory(a.stream) + "/"
		read := func(name string) []byte {
			f, err := a.sim.Open(t.Context(), dir+name, os.O_RDONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			buf := make([]byte, 4096)
			n, _ := f.ReadAt(t.Context(), buf, 0)
			return buf[:n]
		}
		if trimmed {
			d, err := a.sim.OpenDir(t.Context(), dir[:len(dir)-1])
			if err != nil {
				t.Fatal(err)
			}
			es, _ := d.ReadDir(t.Context(), 64)
			var seals []string
			for _, e := range es {
				if e.Name[len(e.Name)-5:] != ".hfsn" {
					seals = append(seals, e.Name)
				}
			}
			if len(seals) != 2 {
				t.Fatalf("seals %v", seals)
			}
			if seals[0] > seals[1] {
				seals[0], seals[1] = seals[1], seals[0]
			}
			seal, checkpoint := sha256.Sum256(read(seals[1])), record.Hash{7}
			floors := make([]record.CategoryFloor, record.RetentionCategories)
			for i := range floors {
				floors[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorNone}
			}
			put(record.SourceRelease{Authority: record.Hash{8}, Stream: a.stream, Through: 6, Last: refs[6], Index: 1, Seal: seal, Checkpoint: checkpoint, Lease: id(0x31), Floors: floors})
			anchor, err := segment.EncodeOriginAnchor(segment.OriginAnchor{Index: 2, First: 7, PreviousSeal: seal, LastHash: refs[6].SHA256, Basis: segment.AnchorRelease, Ref: refs[9], Checkpoint: checkpoint})
			if err != nil {
				t.Fatal(err)
			}
			f, err := a.sim.Open(t.Context(), dir+segment.OriginAnchorName(2), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteAt(t.Context(), anchor, 0); err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(f.Sync(t.Context()), f.Close(), a.sim.SyncDir(t.Context(), dir[:len(dir)-1])); err != nil {
				t.Fatal(err)
			}
			for _, e := range es {
				if e.Name[0] == 's' && e.Name[len(e.Name)-5:] == ".hfsn" && e.Name <= "s00000000000000000006.hfsn" || e.Name == seals[0] || e.Name == seals[1] {
					if err := a.sim.Unlink(t.Context(), dir+e.Name); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := src.Reopen(t.Context()); err != nil { // the trimmed stream is sound
				t.Fatal(err)
			}
		}
		for range 2 { // the next installs, A as B of the other node
			_, err = (&link{a: b, b: a}).join(t.Context())
			_, own := a.book.Entries(t.Context())
			t.Logf("trimmed %v: next pair %v; own book %v", trimmed, err, own)
		}
		if trimmed == (own(a, t) == nil) {
			t.Errorf("trimmed %v: unexpected", trimmed)
		}
		a.crash()
		t.Logf("trimmed %v: after a restart %v", trimmed, own(a, t))
	}
}

func own(a *node, t *testing.T) error { _, err := a.book.Entries(t.Context()); return err }
