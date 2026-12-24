package normalnode

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// Task 9d5, slice 6c6: receipts leave the volume's bytes.

// image is that of A's visible version, and its size.
func (w *claimWorld) image() (storage.Image, int) {
	w.t.Helper()
	o, err := w.closureOfA().view.Begin(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	image, err := o.Image(w.t.Context(), w.authority.Volumes[0].Volume)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := o.Close(); err != nil {
		w.t.Fatal(err)
	}
	raw, err := storage.EncodeFloored(image, storage.Limits{})
	if err != nil {
		w.t.Fatal(err)
	}
	return image, len(raw)
}

// fill writes at the end of file until the volume has no room for another 256 bytes, and
// returns the file's size.
func (w *retireWorld) fill(file fsapi.ObjectID, size int64) int64 {
	w.t.Helper()
	for _, step := range []int{12 << 10, 2 << 10, 256} {
		for code := fsapi.OK; ; {
			if code = w.done(roleC, fsapi.Command{Operation: fsapi.Write, Object: file, Offset: size, Data: bytes.Repeat([]byte{byte(size>>8) | 1}, step)}).Code; code == fsapi.NoSpace {
				break
			} else if code != fsapi.OK {
				w.t.Fatalf("a write at %d: %v", size, code)
			}
			size += int64(step)
		}
	}
	return size
}

// D3 of the review. A retired up to a checkpoint, a client then used the room, and A is gone
// before the next one. The files in the checkpoint still have the receipts that A gave up,
// and a replay on them takes every acknowledged write.
func TestReceiptFloorReplayFits(t *testing.T) {
	w := newRetireWorld(t, 10600, 16)
	file := w.file(roleC, "file")
	w.file(roleB, "of B") // A lists a copy only once its origin has a frame
	for _, n := range []int{22, 24} {
		for range n {
			if code := w.write(file); code != fsapi.OK {
				t.Fatal(code)
			}
		}
		w.net.settle()
		w.copies.feedAll()
		w.mustPass(w.p)
	}
	w.keeps("retired up to the checkpoint")
	k := w.newest()
	if at := k.files.Image; at.ReceiptFloor != 24 || len(at.Receipts) != 24 || k.whole.ReplayFloor() != 48 {
		t.Fatalf("the checkpoint has a floor of %d and %d receipts", at.ReceiptFloor, len(at.Receipts))
	}
	size := w.fill(file, 0)
	if image, _ := w.image(); image.ReceiptFloor != 48 {
		t.Fatalf("A's floor is %d", image.ReceiptFloor)
	}
	view, err := w.restore(k.whole)
	if err != nil {
		t.Fatal(err)
	}
	after := w.claims()
	for _, c := range after {
		if _, err := view.Stage(t.Context(), c.Stage); err != nil {
			t.Fatalf("the acknowledged write of slot %d: %v", c.Stage.Slot.Serial, err)
		}
		if err := view.Select(t.Context(), *c.Evidence); err != nil {
			t.Fatal(err)
		}
		if err := view.Publish(t.Context(), *c.Evidence); err != nil {
			t.Fatal(err)
		}
	}
	w.sameAsA(view)
	t.Logf("%d writes after the checkpoint, the file has %d bytes", len(after), size)
}

// sameAsA wants the files of view to be A's, whatever receipts either has.
func (w *claimWorld) sameAsA(view *logicalview.Store) {
	w.t.Helper()
	newest, _ := w.closureOfA().published.Newest()
	var hashes [2]string
	for i, v := range []*logicalview.Store{w.closureOfA().view, view} {
		state, err := v.CheckpointState(w.t.Context(), newest)
		if err != nil {
			w.t.Fatal(err)
		}
		files := state.Versions[0].Images[0]
		if files.Image, err = storage.RaiseReceiptFloor(files.Image, files.Image.Position.Sequence); err != nil {
			w.t.Fatal(err)
		}
		raw, err := storage.EncodeFloored(files.Image, storage.Limits{})
		if err != nil {
			w.t.Fatal(err)
		}
		hashes[i] = string(raw) + string(bytes.Join(files.Data, nil))
	}
	if hashes[0] != hashes[1] {
		w.t.Fatal("the replayed files are not A's")
	}
}

// rolls gives a node the daemon's kind of journals, with instances of 128 frames.
func rolls(c *RoleConfig) {
	c.Journals = NewSharedJournals(c.Journals.(SegmentJournals).Backend, segment.OriginLimits{Instance: trimLimits.Instance})
}

// 600 mutations with the volume of the daemon's size, where 460 used to be the end. Every
// file is right at any time, in the last checkpoint and in a view restored from it, and
// neither the image nor a write grows with the history. The journals roll over,
// as the daemon's do with this key: one that does not is full after about 820 mutations.
func TestClientBeyond460(t *testing.T) {
	const mutations, some = 600, 12
	w := newRetireWorld(t, 10610, 16, rolls)
	if limit := w.nodes[roleA].r.roles.cfg.Limits.MaxSnapshotBytes; limit != 64<<10 {
		t.Fatalf("a volume of %d bytes", limit)
	}
	want, files, early, largest := map[fsapi.ObjectID]string{}, []fsapi.ObjectID(nil), 0, 0
	var took [2]time.Duration // of the mutations 101 to 300, and of the last 200
	for n := 1; n <= mutations; n++ {
		node, start := []int{roleB, roleC}[n%2], time.Now()
		if len(files) < some {
			f := w.file(node, fmt.Sprint("file ", n))
			files, want[f] = append(files, f), ""
		} else {
			f, data := files[(n*7)%some], fmt.Sprintf("write %04d", n)
			if code := w.done(node, fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte(data)}).Code; code != fsapi.OK {
				t.Fatalf("mutation %d: %v", n, code)
			}
			want[f] = data
		}
		if n > 100 && n <= 300 {
			took[0] += time.Since(start)
		} else if n > mutations-200 {
			took[1] += time.Since(start)
		}
		if n%16 == 0 {
			w.net.settle()
			w.copies.feedAll()
			w.mustPass(w.p)
			if _, size := w.image(); n <= 200 {
				early = max(early, size)
			} else {
				largest = max(largest, size)
			}
		}
		if n%100 == 0 {
			w.reads(want)
		}
	}
	image, size := w.image()
	t.Logf("the image: %d receipts over floor %d, %d bytes; at most %d in the first 200 and %d after; 200 mutations took %v early and %v late", len(image.Receipts), image.ReceiptFloor, size, early, largest, took[0], took[1])
	if w.published() != mutations || image.Position.Sequence != mutations || image.ReceiptFloor < mutations-63 || largest > early+512 {
		t.Fatalf("slot %d, position %d", w.published(), image.Position.Sequence)
	}
	w.net.settle()
	w.copies.feedAll()
	w.lastHolds(want)
	k := w.newest()
	view, err := w.restore(k.whole)
	if err != nil {
		t.Fatal(err)
	}
	w.sameAsA(view)
	w.crashed(mutations)
}

// reads wants a client on either node to read these files.
func (w *retireWorld) reads(want map[fsapi.ObjectID]string) {
	w.t.Helper()
	for f, data := range want {
		for _, node := range []int{roleB, roleC} {
			if r := w.done(node, fsapi.Command{Operation: fsapi.Read, Object: f, Size: 64}); r.Code != fsapi.OK || string(r.Data) != data {
				w.t.Fatalf("after slot %d, %v: %v %q, want %q", w.published(), f, r.Code, r.Data, data)
			}
		}
	}
}
