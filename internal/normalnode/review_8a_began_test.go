package normalnode

import (
	"errors"
	"fmt"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// B's copy ends in the beginning of a frame that A's disk does not have any more. Part 19, item 8: B looks for that in its own copies. It
// is found as the cut write left it, and has to be found also behind a start that opened the copies, which sets that end aside.
func TestReview8aTheBeginningInBsCopy(t *testing.T) {
	for _, opened := range []bool{false, true} {
		t.Run(fmt.Sprint("copies opened before ", opened), func(t *testing.T) {
			k := lives(t, 9850, 2)
			k.allDown()
			ctx := t.Context()
			stream, frames := k.ofA7b()
			n := len(frames)
			k.puts7b(roleB, stream, frames[:n-1])
			name := fmt.Sprintf("%s/s%020d.hfsn", receiver.CopyDirectory(stream), n)
			f, err := k.disks[roleB].Open(ctx, name, os.O_CREATE|os.O_RDWR, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.WriteAt(ctx, frames[n-1][:len(frames[n-1])/2], 0)
			if err := errors.Join(err, f.Sync(ctx), f.Close(), k.disks[roleB].SyncDir(ctx, receiver.CopyDirectory(stream))); err != nil {
				t.Fatal(err)
			}
			if err := k.disks[roleA].Unlink(ctx, fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(stream), n)); err != nil {
				t.Fatal(err)
			}
			saved, err := k.saves()
			if err != nil {
				t.Fatal(err)
			}
			if opened { // as the catch-up of a daemon does at its start, and the first take of a file too
				r := k.reportOf(roleB)
				in, err := r.openCopies(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := in(ctx, stream.Origin, frames[n-2]); err != nil {
					t.Fatal(err)
				}
				k.boot(roleB)
			}
			if err := k.takes(saved.File); err != nil {
				t.Log("B refuses:", err)
				return
			}
			r := k.reportOf(roleB)
			began, err := r.began(ctx, r.look(ctx).streams)
			t.Logf("what B tells of beginnings at S2: %+v, %v", began, err)
			b, err := k.both()
			t.Errorf("B took it, though its own disk has the beginning of frame %d of %d: lost %v, the survey says %v, %+v", n, n-1, k.looksAt(roleB, k.old).runs.lost, err, b.Basis)
		})
	}
}
