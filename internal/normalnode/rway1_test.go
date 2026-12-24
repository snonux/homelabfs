package normalnode

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/tornwitness"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of 9d5-lost-way1, finding 2, cured: the closure checkpoint alone shows that A lost a
// covered frame, and its store cannot be read while the round opens, each time that it is tried. The
// copy takes the frame again and the next lifetime finds everything whole, but the note is
// there, as with a store that can be read. Before that the witness sees the loss by itself.
// (The test stated the fault before.)
func TestRway1StoreUnreadableAtTheOpen(t *testing.T) {
	for i, unreadable := range []bool{false, true} {
		w := newCoveredWorld(t, 9990+uint64(i))
		stream, current := w.copies.streamOfC(), w.root+"CURRENT"
		scan := func() tornwitness.Result {
			r, err := tornwitness.Scan(t.Context(), w.disk, tornwitness.Question{Stream: stream, Sequence: w.covered.Sequence + 1}, nil)
			if err != nil {
				t.Fatal(err)
			}
			// This world keeps A's own stream on another disk than its copies.
			r.Short = slices.DeleteFunc(r.Short, func(c tornwitness.ShortCopy) bool { return c.Journal != tornwitness.StreamText(stream) })
			return r
		}
		if r := scan(); r.Lost != "" || len(r.Short) != 0 {
			t.Fatalf("nothing is lost: %+v", r)
		}
		if unreadable {
			if err := w.disk.Simulator.Rename(t.Context(), current, current+"-away"); err != nil {
				t.Fatal(err)
			}
		}
		w.whole(w.covered.Sequence-1, false)
		if unreadable { // the next read works
			if err := w.disk.Simulator.Rename(t.Context(), current+"-away", current); err != nil {
				t.Fatal(err)
			}
		}
		if r := scan(); len(r.Short) != 1 || r.Short[0].Held != w.covered.Sequence-1 || r.Short[0].Confirmed != w.covered.Sequence {
			t.Fatalf("store unreadable %v: %+v", unreadable, r.Short)
		}
		w.copies.feedAll()
		w.copies.knows("the next lifetime", w.copies.lifetime(153), w.covered.Sequence)
		if r := scan(); !r.Clear() || r.Held != w.covered.Sequence || len(r.Short) != 0 || r.Lost == "" {
			t.Fatalf("store unreadable %v: %+v", unreadable, r)
		}
	}
}

// failingStore fails the first reads of the store's pointer.
type failingStore struct {
	segment.Backend
	fails, asked int
	failed       func()
}

func (d *failingStore) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if strings.HasSuffix(name, "/CURRENT") {
		if d.asked++; d.asked <= d.fails {
			if d.failed != nil {
				d.failed()
			}
			return nil, errors.New("an I/O error")
		}
	}
	return d.Backend.Open(ctx, name, flag, mode)
}

// Finding 7 of the second look: a read of the closure store that fails at the open is repeated.
// If it then works, a disk that lost nothing gets no note, and a loss that only the store shows
// is noted as such. If it fails to the end, every journal is noted.
func TestStoreReadAgainAtTheOpen(t *testing.T) {
	for i, k := range []struct {
		name         string
		fails        int
		lost, wanted bool
	}{
		{"one failed read", 1, false, false},
		{"all but the last", storeReads - 1, false, false},
		{"every one", storeReads, false, true},
		{"a loss behind failed reads", storeReads - 1, true, true},
	} {
		t.Run(k.name, func(t *testing.T) {
			w := newCoveredWorld(t, 9970+uint64(i))
			stream := w.copies.streamOfC()
			if k.lost {
				w.copies.drops(w.covered.Sequence, w.covered.Sequence)
			}
			w.nodes[roleA].r.retired = retiredState{} // it is in RAM
			disk := &failingStore{Backend: w.c.journals.backend, fails: k.fails}
			w.c.journals.backend = disk
			w.copies.opens(w.c)
			if disk.asked <= min(k.fails, storeReads-1) {
				t.Fatalf("asked %d times", disk.asked)
			}
			r, err := tornwitness.Scan(t.Context(), w.disk, tornwitness.Question{Stream: stream, Sequence: w.covered.Sequence + 1}, nil)
			if err != nil || (r.Lost != "") != k.wanted {
				t.Fatalf("lost %q, %v", r.Lost, err)
			}
		})
	}
}

// A stop during the wait ends the open at once, and marks nothing.
func TestStoreReadAgainEndsWithTheDaemon(t *testing.T) {
	w := newCoveredWorld(t, 9975)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	w.c.journals.backend = &failingStore{Backend: w.c.journals.backend, fails: storeReads, failed: stop}
	w.c.o.storeWait = time.Hour
	r := &catchUpRound{volume: w.authority.Volumes[0], own: w.c.round.own}
	if err := w.c.openReceiver(ctx, w.authority, r); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for name := range diskFiles(t, w.disk) {
		if strings.HasPrefix(name, "replica-lost-v3") {
			t.Fatal("a stop left ", name)
		}
	}
}
