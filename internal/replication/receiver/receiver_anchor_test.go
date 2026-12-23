package receiver

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// TestAnchoredCopyLoads: a copy whose prefix 1..6 was released under a RELEASE
// anchor (basis in the holder's own stream) loads through the anchored opener,
// reports the suffix it holds and keeps ingesting contiguously. Receiver
// checkpoints that name released refs and empty RESYNC copies are RC20/RC21.
func TestAnchoredCopyLoads(t *testing.T) {
	ctx := context.Background()
	l := newLab(t, segment.OriginLimits{})
	f := newForeign(t, id(21))
	l.copyLimit = segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 64 << 10}, Instances: 8}
	mkdirs(t, l.sim, replicaDirectory(f.stream))
	copySrc, err := segment.OpenRollingOriginSource(ctx, replicaBackend{l.sim}, f.stream, l.copyLimit)
	if err != nil {
		t.Fatal(err)
	}
	for range 9 {
		if _, err := copySrc.Append(ctx, f.next()); err != nil {
			t.Fatal(err)
		}
	}
	dir := replicaDirectory(f.stream)
	readAll := func(name string) []byte {
		file, err := l.sim.Open(ctx, dir+"/"+name, os.O_RDONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := file.Close(); err != nil {
				t.Error(err)
			}
		}()
		b := make([]byte, 4096)
		n, err := file.ReadAt(ctx, b, 0)
		if err != nil && err != io.EOF {
			t.Fatal(err)
		}
		return b[:n]
	}
	holder := streamOf(id(77))
	basis := record.NormalRef{Stream: holder, Sequence: 3, Creator: launchOf(id(77)), Kind: record.NormalSourceReleaseKind, SHA256: sha256.Sum256([]byte("release"))}
	anchor, err := segment.EncodeOriginAnchor(segment.OriginAnchor{Index: 2, First: 7, PreviousSeal: sha256.Sum256(readAll(fmt.Sprintf("x%020d.seal", 1))), LastHash: sha256.Sum256(f.frames[5]), Basis: segment.AnchorRelease, Ref: basis, Checkpoint: sha256.Sum256([]byte("checkpoint"))})
	if err != nil {
		t.Fatal(err)
	}
	file, err := l.sim.Open(ctx, dir+"/"+segment.OriginAnchorName(2), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteAt(ctx, anchor, 0); err != nil {
		t.Fatal(err)
	}
	if err := file.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := l.sim.SyncDir(ctx, dir); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= 6; n++ {
		if err := l.sim.Unlink(ctx, fmt.Sprintf("%s/s%020d.hfsn", dir, n)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i <= 1; i++ {
		if err := l.sim.Unlink(ctx, fmt.Sprintf("%s/x%020d.seal", dir, i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.sim.SyncDir(ctx, dir); err != nil {
		t.Fatal(err)
	}
	l.open()
	if rep := l.ingest(f.next()); rep.Action != Appended || rep.Through != 10 {
		t.Fatalf("anchored copy ingest: %+v", rep)
	}
	if st := l.rcv.Status(f.stream); st.State != StateOK || st.Through != 10 {
		t.Fatalf("anchored copy status: %+v", st)
	}
	// A replay below the anchored base cannot be compared any more. It is
	// refused by name and changes nothing.
	if _, err := l.rcv.Ingest(ctx, id(30), f.frames[3]); !errors.Is(err, ErrReleased) {
		t.Fatalf("frame below the anchored base: %v", err)
	}
	if rep := l.ingest(f.next()); rep.Action != Appended || rep.Through != 11 {
		t.Fatalf("the next frame after a replay: %+v", rep)
	}
}
