package segment

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// statLog also logs every look at a name.
type statLog struct{ recordingBackend }

func (b statLog) Stat(ctx context.Context, name string) (vfs.Info, error) {
	*b.log = append(*b.log, "stat "+name)
	return b.recordingBackend.Stat(ctx, name)
}

// A copy that ends with a whole frame is opened as by the plain open: the same steps in
// the same order, after one look for the place of cut frames (task 9d5, U1).
func TestOpenCutCopyOfAWholeStream(t *testing.T) {
	ctx := context.Background()
	sim, stream, _ := tornFixture(t, 2)
	if err := sim.Unlink(ctx, OriginDirectory(stream)+"/"+originName(3)); err != nil {
		t.Fatal(err)
	}
	var plain, cut []string
	if _, err := OpenRollingOriginSource(ctx, statLog{recordingBackend{sim, &plain}}, stream, OriginLimits{}); err != nil {
		t.Fatal(err)
	}
	s, torn, err := OpenCutCopy(ctx, statLog{recordingBackend{sim, &cut}}, stream, OriginLimits{}, nil)
	if err != nil || torn != nil || s.Next() != 3 {
		t.Fatalf("%v, set aside %+v", err, torn)
	}
	if want := append([]string{"stat origin-v3/torn-evidence"}, plain...); !slices.Equal(cut, want) {
		t.Fatalf("steps:\n%s\nwant:\n%s", strings.Join(cut, "\n"), strings.Join(want, "\n"))
	}
	if _, err := sim.Stat(ctx, "origin-v3/torn-evidence"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a place for cut frames was made: %v", err)
	}
}

// Only a copy can be cut twice at the same byte. The release of an own stream under a seal
// refuses a place that is taken, also by equal bytes, as before.
func TestOriginTornReleaseRefusesEqualEvidence(t *testing.T) {
	ctx := context.Background()
	sim, stream, partial := tornFixture(t, 1)
	sealed := sealedTorn(stream, 2, partial)
	mkdirAll(t, sim, TornEvidenceDirectory(stream))
	writeRaw(t, sim, TornEvidencePath(sealed), partial)
	if _, err := ReleaseOriginTornTail(ctx, sim, stream, TornRelease{Sealed: sealed, Authorize: allowRelease}); !errors.Is(err, ErrTornRefused) {
		t.Fatalf("a taken place: %v", err)
	}
	assertFrameBytes(t, sim, OriginDirectory(stream)+"/"+originName(2), partial)
}

// A lifetime that died after the move and before its syncs: the next one syncs every name
// on the way to the cut frame before it opens the copy, so before a new frame takes the name.
func TestOpenCutCopySyncsAnEarlierMove(t *testing.T) {
	ctx := context.Background()
	sim, stream, partial := tornFixture(t, 1)
	dir := TornEvidenceDirectory(stream)
	b := &failDirSync{Backend: sim, after: dir, armed: true}
	if _, _, err := OpenCutCopy(ctx, b, stream, OriginLimits{}, nil); err == nil {
		t.Fatal("a failed sync of the move went unnoticed")
	}
	b.armed = true
	if _, _, err := OpenCutCopy(ctx, b, stream, OriginLimits{}, nil); err == nil {
		t.Fatal("the copy opens although the earlier move is not durable")
	}
	var log []string
	s, torn, err := OpenCutCopy(ctx, recordingBackend{sim, &log}, stream, OriginLimits{}, nil)
	if err != nil || torn != nil || s.Next() != 2 {
		t.Fatalf("%v, set aside %+v", err, torn)
	}
	var want []string
	parts := strings.Split(dir, "/")
	for i := range parts {
		want = append(want, "syncdir "+strings.Join(parts[:i+1], "/"))
	}
	if len(log) < len(want) || !slices.Equal(log[:len(want)], want) {
		t.Fatalf("first steps:\n%s\nwant:\n%s", strings.Join(log, "\n"), strings.Join(want, "\n"))
	}
	sim.Crash()
	assertFrameBytes(t, sim, TornEvidencePath(record.TornTail{Stream: stream, Sequence: 2, SHA256: sealedTorn(stream, 2, partial).SHA256}), partial)
}
