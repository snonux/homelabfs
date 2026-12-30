package normalnode

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A journal root can have journals of a volume that the authorities of this one do not name (earlierScan.foreign), and a recovery passes over
// them. So it has to pass over the mark that is left once such a journal was removed: the mark is not a word about
// this volume. One that does not say whose it is, or that is of this volume too, still refuses.
func TestReview6e3AMarkOfAnotherVolume(t *testing.T) {
	w := newEndedWorld(t, 6350)
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	w.known(2)
	w.stop2()
	w.cut(true)
	_, whole := w.recovered()

	other := w.lineage[0]
	other.Closure = record.UUID{88}
	other.Volumes = slices.Clone(other.Volumes)
	other.Volumes[0].Volume = record.UUID{89}
	e := endedStream{hash: review6bHash(t, other), volumes: []record.UUID{other.Volumes[0].Volume}, stream: record.OriginStream{Cluster: other.Cluster, Volume: other.Volumes[0].Volume, Generation: other.Volumes[0].Generation,
		Configuration: other.Volumes[0].Configuration, Epoch: other.Volumes[0].Epoch, Origin: w.nodes[roleA].launch.Node, Journal: record.UUID{90}}}
	o := w.left("", 1, vfs.Keep)
	d := o.disks[roleA]
	putFile(t, d, e.directory()+"/s00000000000000000001.hfsn", []byte("of another volume"))
	got, err := w.recoveredFrom(o)
	if err != nil {
		t.Fatalf("beside a journal of another volume: %v", err)
	}
	sameHistory(t, "beside a journal of another volume", got, whole)

	o = w.left("", 1, vfs.Keep)
	d = o.disks[roleA]
	putFile(t, d, e.directory()+"/s00000000000000000001.hfsn", []byte("of another volume"))
	if err := makeReclaimDirectory(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	if err := e.moveAway(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	if err := emptyTrash(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	if got, err = w.recoveredFrom(o); err != nil {
		t.Fatalf("behind its removal: %v", err)
	}
	sameHistory(t, "behind its removal", got, whole)

	mark := string(endedMark(markOfEnded(e.hash), e.volumes))
	for what, text := range map[string]string{
		"an older mark":     endedHead,
		"a cut one":         mark[:len(mark)-1],
		"one with more":     mark + "x",
		"another beginning": "Ended\n" + mark[len(endedHead):],
		"of another name":   string(endedMark(markOfEnded(record.Hash{1}), e.volumes)),
		"empty":             "",
		"of both volumes":   string(endedMark(markOfEnded(e.hash), []record.UUID{e.volumes[0], w.lineage[0].Volumes[0].Volume})),
	} {
		o := w.left("", 1, vfs.Keep)
		putFile(t, o.disks[roleA], markOfEnded(e.hash), []byte(text))
		if _, err := w.recoveredFrom(o); err == nil || !strings.Contains(err.Error(), "that the control root does not name") {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// cancelAt ends the pass at one of its reads.
type cancelAt struct {
	segment.Backend
	left   int
	cancel context.CancelFunc
}

func (b *cancelAt) Open(ctx context.Context, name string, flags int, mode os.FileMode) (vfs.File, error) {
	if b.left--; b.left == 0 {
		b.cancel()
	}
	return b.Backend.Open(ctx, name, flags, mode)
}

// A pass that is stopped at any read of an own journal calls no journal damaged and does not end the round's work.
func TestReview6e3AStoppedPass(t *testing.T) {
	w := newEndedWorld(t, 6360)
	first := w.second()
	c := w.svc[roleA]
	r := c.current()
	disk := r.trims.o.Backend
	stopped := 0
	for n := 1; !r.ended; n++ {
		ctx, cancel := context.WithCancel(t.Context())
		b := &cancelAt{Backend: disk, left: n, cancel: cancel}
		r.trims.o.Backend = b
		err := c.removeEnded(ctx, r)
		cancel()
		r.trims.o.Backend = disk
		switch {
		case b.left > 0 && err != nil:
			t.Fatalf("read %d, not stopped: %v", n, err)
		case b.left <= 0 && !errors.Is(err, context.Canceled):
			t.Fatalf("read %d: stopped, and the pass says %v", n, err)
		case b.left <= 0:
			stopped++
			if strings.Contains(err.Error(), "cannot be read whole") || r.ended || len(r.stays) != 0 {
				t.Fatalf("read %d: ended %v, stays %v, %v", n, r.ended, r.stays, err)
			}
		}
	}
	t.Logf("stopped at %d reads", stopped)
	if stopped == 0 {
		t.Fatal("no pass was stopped")
	}
	if left := w.under(w.disksOf(roleA), first); len(left) != 0 {
		t.Fatalf("the round is ended, and there are still %v", left)
	}
}
