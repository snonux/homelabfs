package normalnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

func putFile(t *testing.T, disk *vfs.Simulator, name string, raw []byte) {
	t.Helper()
	ctx := t.Context()
	for i := range name {
		if name[i] == '/' {
			_ = disk.Mkdir(ctx, name[:i], 0o700)
		}
	}
	_ = disk.Unlink(ctx, name)
	f, err := disk.Open(ctx, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(ctx, raw, 0); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
}

// The last frame of a copy that a power cut left half written counts as one that never came, if this node confirmed it to
// nobody. The recovery then has the history that it has without that frame. A cut frame that this node confirmed, one
// that its start has, one that is not the last, or another frame's beginning is damage, and the disk stays in doubt.
func TestARecoveryLeavesOutTheCutEndOfACopy(t *testing.T) {
	w := newCutWorld(t, 694, vfs.Lose)
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	w.known(3)
	of := w.svc[roleA].current().own
	var last, confirmed uint64
	w.passes(1) // C confirms what it has. Nobody confirms a frame that only confirms another.
	last = w.svc[roleC].current().receiver.Status(of.Stream()).Through
	for _, x := range w.confirmed(roleC) {
		if x.Stream == of.Stream() {
			confirmed = x.Last.Sequence
		}
	}
	w.aside(roleC)
	w.more() // C has nothing of it yet
	var next []byte
	if err := eachFrame(t.Context(), CheckpointStream{Stream: of.Stream(), Source: of}, func(raw []byte, ref record.NormalRef) (bool, error) {
		if ref.Sequence == last+1 {
			next = append(next, raw...)
		}
		return true, nil
	}); err != nil || next == nil || confirmed == 0 {
		t.Fatal(err, last, confirmed, len(next))
	}
	w.stop2()
	w.cut(true)
	got, whole := w.recovered()
	sameHistory(t, "no cut end", got, whole)

	dir := copyDirectory(of.Stream())
	frame := func(n uint64) string { return copyFrame(of.Stream(), n) }
	other := append([]byte(nil), next...)
	copy(other[40:], "another stream's")
	cut := func(n uint64) func(*vfs.Simulator) {
		return func(d *vfs.Simulator) {
			raw := w.was[roleC][frame(n)]
			putFile(t, d, frame(n), raw[:len(raw)/2])
		}
	}
	for _, x := range []struct {
		what  string
		do    func(*vfs.Simulator)
		start *origintxn.Start
		doubt string
	}{
		{"half of the next frame", func(d *vfs.Simulator) { putFile(t, d, frame(last+1), next[:len(next)/2]) }, nil, ""},
		{"a few bytes of the next frame", func(d *vfs.Simulator) { putFile(t, d, frame(last+1), next[:9]) }, nil, ""},
		{"an empty file", func(d *vfs.Simulator) { putFile(t, d, frame(last+1), nil) }, nil, ""},
		{"an end that the receiver set aside", func(d *vfs.Simulator) {
			putFile(t, d, fmt.Sprintf("%s%s/s%020d.00.partial", replicaAside, strings.TrimPrefix(dir, "replica-v3/"), last+1), next[:9])
		}, nil, ""},
		{"a confirmed frame", func(d *vfs.Simulator) {
			for n := confirmed + 1; n <= last; n++ {
				if err := d.Unlink(t.Context(), frame(n)); err != nil {
					t.Fatal(err)
				}
			}
			cut(confirmed)(d)
		}, nil, "confirmed it"},
		{"a frame within the copy", cut(confirmed - 2), nil, "not left out"},
		{"the beginning of another frame", func(d *vfs.Simulator) { putFile(t, d, frame(last+1), other[:len(other)/2]) }, nil, "not left out"},
		{"garbage", func(d *vfs.Simulator) { putFile(t, d, frame(last+1), []byte(strings.Repeat("x", 300))) }, nil, "not left out"},
		{"a frame that the start has", func(d *vfs.Simulator) { putFile(t, d, frame(last+1), next[:len(next)/2]) }, startWith(t, of.Stream(), next), "has it"},
	} {
		o := w.left(x.what, 1, vfs.Keep)
		x.do(o.disks[roleC])
		l := &diskLook{root: o.disks[roleC], node: w.nodes[roleC].launch.Node, start: x.start, authorities: append(append([]record.NormalAuthority(nil), w.lineage...), w.authority)}
		limits := segment.OriginLimits{Instance: segment.Limits{Segments: 4, Bytes: 1 << 20}}
		if err := l.walk(context.Background()); err != nil {
			t.Fatal(err)
		}
		read := l.bytes
		if err := l.cutCopies(t.Context(), limits); err != nil || l.bytes != read {
			t.Fatal(x.what, err, l.bytes-read)
		}
		if (l.unread == "") != (x.doubt == "") || !strings.Contains(l.unread, x.doubt) {
			t.Errorf("%s: %q, want %q", x.what, l.unread, x.doubt)
		}
		if x.start != nil {
			continue
		}
		s, err := w.recoveredFrom(o)
		if (err == nil) != (x.doubt == "") {
			t.Errorf("%s: %v", x.what, err)
		}
		if err == nil {
			sameHistory(t, x.what, s, whole)
		}
	}
}

// The receiver set the beginning of a frame aside. It says that the origin had that frame: a recovery wants it in the origin's
// journal, or in the copy, or below the start, and else it waits.
func TestAnEndSetAsideShowsWhatItsOriginHad(t *testing.T) {
	c, hash := record.UUID{3}, record.Hash{4}
	w := newCutWorld(t, 696, vfs.Lose)
	w.serve()
	w.more()
	var raw []byte
	var ref record.NormalRef
	w.rounds()
	own := w.svc[roleA].current().own
	if err := eachFrame(t.Context(), CheckpointStream{Stream: own.Stream(), Source: own}, func(b []byte, r record.NormalRef) (bool, error) {
		raw, ref = append([]byte(nil), b...), r
		return false, nil
	}); err != nil || raw == nil {
		t.Fatal(err)
	}
	stream, a := ref.Stream, ref.Stream.Origin
	end := cutEnd{node: c, stream: stream, hash: hash, at: ref.Sequence, begins: raw[:50]}
	other := end
	other.begins = append([]byte("x"), raw[1:50]...)
	hole, long := end, end
	hole.begins = append(append([]byte(nil), raw[:60]...), make([]byte, 30)...)
	long.begins = append(append([]byte(nil), raw...), 0)
	has, no := []origintxn.Journal{{Node: a, Frames: [][]byte{raw}}}, func(record.Hash) bool { return false }
	for _, x := range []struct {
		what   string
		end    cutEnd
		own    []origintxn.Journal
		copies diskCopies
		start  *origintxn.Start
		before bool
		waits  bool
	}{
		{"the origin has it", end, has, nil, nil, false, false},
		{"the origin has another one there", other, has, nil, nil, false, true},
		{"a part was not written back", hole, has, nil, nil, false, false},
		{"it is longer than the frame", long, has, nil, nil, false, true},
		{"the origin does not have it", end, []origintxn.Journal{{Node: a}}, nil, nil, false, true},
		{"the origin's disk is not there", end, nil, nil, nil, false, true},
		{"another node says it", end, []origintxn.Journal{{Node: c, Frames: [][]byte{raw}}}, nil, nil, false, true},
		{"the copy has it by now", end, nil, diskCopies{c: {stream: [][]byte{raw}}}, nil, false, false},
		{"the start has it", end, nil, nil, startWith(t, stream, raw), false, false},
		{"of an authority that is passed over", end, nil, nil, nil, true, false},
	} {
		before := no
		if x.before {
			before = func(h record.Hash) bool { return h == hash }
		}
		if err := atOrigin([]cutEnd{x.end}, x.own, x.copies, x.start, before); errors.Is(err, origintxn.ErrWaiting) != x.waits || !x.waits && err != nil {
			t.Errorf("%s: %v", x.what, err)
		}
	}
}

func startWith(t *testing.T, stream record.OriginStream, last []byte) *origintxn.Start {
	t.Helper()
	ref, err := record.NormalReference(last)
	if err != nil {
		t.Fatal(err)
	}
	s := &origintxn.Start{}
	s.Checkpoint.Manifest.Sources = []record.SourceCut{{Stream: stream, Anchor: 1, Through: ref.Sequence, Last: &ref}}
	return s
}
