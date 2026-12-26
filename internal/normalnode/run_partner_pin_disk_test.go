package normalnode

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// P4 of the review of slice 3c, with a checkpoint that a node wrote: A's own producer, on
// A's disk, over A's own stream. Nothing is injected; the pin's ends are read from B's
// disk by the real reader (closureCuts).

// bringStore puts the files of the closure's checkpoint store of from onto to, byte for
// byte, as a transfer of the checkpoint to that disk would.
func bringStore(t *testing.T, from, to segment.Backend) {
	t.Helper()
	ctx := t.Context()
	files := diskFiles(t, from)
	names := make([]string, 0, len(files))
	for name := range files {
		if strings.HasPrefix(name, closurestore.Root) {
			names = append(names, name)
		}
	}
	slices.Sort(names) // a directory before what is in it
	if len(names) == 0 {
		t.Fatal("the disk has no checkpoint store")
	}
	for _, name := range names {
		if dir, ok := strings.CutSuffix(name, "/"); ok {
			if err := to.Mkdir(ctx, dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				t.Fatal(err)
			}
			continue
		}
		f, err := to.Open(ctx, name, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt(ctx, []byte(files[name]), 0); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(f.Sync(ctx), f.Close()); err != nil {
			t.Fatal(err)
		}
	}
}

// Only a checkpoint on B's own disk ends B's pin. A wrote a checkpoint of the closure that
// covers its own stream, on its own disk. B, whose disk has none, keeps its whole copy of
// A's stream and says that its disk covers frame 0: what A's disk holds is A's word, and
// B keeps what only B can prove. Once the same checkpoint is on B's disk, the pin ends at
// the frame that the checkpoint covers, and a copy that is longer stays pinned.
func TestOnlyACheckpointOnBsOwnDiskEndsBsPin(t *testing.T) {
	w := newCoveredWorld(t, 365)
	a, b := w.nodes[roleA], w.nodes[roleB].r
	if b.local != w.authority.OwnerPartner {
		t.Fatal("node 1 is not B")
	}
	cuts, err := closureCuts(t.Context(), w.disk, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(cuts, func(c record.SourceCut) bool { return c.Stream.Origin == a.launch.Node })
	if at < 0 || cuts[at].Through == 0 {
		t.Fatalf("A's checkpoint does not cover A's own stream: %+v", cuts)
	}
	stream, covered := cuts[at].Stream, cuts[at].Through
	own := newStoreDisk(t, vfs.Config{})
	b.roles.cfg.runs, b.roles.cfg.Journals = &runsConfig{}, NewSharedJournals(own, trimLimits)
	pinned := func(last uint64) (string, bool) {
		t.Helper()
		pins, err := b.partnerPins(t.Context(), stream, last)
		if err != nil || len(pins) > 1 {
			t.Fatalf("%+v, %v", pins, err)
		}
		if len(pins) == 0 {
			return "", false
		}
		return pins[0].ID, true
	}
	if why, held := pinned(covered); !held || !strings.Contains(why, "it covers frame 0") {
		t.Fatalf("A's disk has a checkpoint through frame %d and B's has none: B pins %v (%s)", covered, held, why)
	}
	bringStore(t, w.disk, own)
	if why, held := pinned(covered + 9); held {
		t.Fatalf("B's disk has the checkpoint through frame %d, and the copy that ended there when B first looked is pinned: %s", covered, why)
	}
	b.unlatch(stream)
	if why, held := pinned(covered + 1); !held || !strings.Contains(why, fmt.Sprintf("it covers frame %d)", covered)) {
		t.Fatalf("a copy that ends one frame behind the checkpoint: pinned %v (%s)", held, why)
	}
}
