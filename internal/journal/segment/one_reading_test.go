package segment

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/workstats"
)

// Task 6m5: ReadVerified and Cursor's rebuild read a stream once where Recover and a second reading
// did it before. For every damage here the one reading must say what the two say, give the same
// frames and leave the same files. The two readings are still in the package: OpenReader with Next,
// and Recover followed by scanAll. Every 13th byte is flipped and is where a file is cut, or with
// HFS_EVERY_BYTE=1 every byte, which takes a minute.

// streamFiles is a stream's directory: names and bytes.
type streamFiles map[string][]byte

func (f streamFiles) put(t *testing.T, s Stream) *vfs.Simulator {
	t.Helper()
	sim := simulator(t, vfs.Config{}, s)
	for name, raw := range f {
		file, err := sim.Open(context.Background(), s.Directory()+"/"+name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) > 0 {
			_, err = file.WriteAt(context.Background(), raw, 0)
		}
		if err = errors.Join(err, file.Close()); err != nil {
			t.Fatal(err)
		}
	}
	return sim
}

func filesOf(t *testing.T, b Backend, s Stream) streamFiles {
	t.Helper()
	d, err := b.OpenDir(context.Background(), s.Directory())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	files := streamFiles{}
	for {
		entries, err := d.ReadDir(context.Background(), 64)
		for _, e := range entries {
			files[e.Name] = fileBytes(t, b, s.Directory()+"/"+e.Name)
		}
		if errors.Is(err, io.EOF) {
			return files
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// reading is what came of one way to read a stream.
type reading struct {
	err     string
	entries []Entry
	files   streamFiles
}

type readWay func(ctx context.Context, b Backend, s Stream, o RecoveryOptions, visit func(Entry) error) error

func readTwice(ctx context.Context, b Backend, s Stream, o RecoveryOptions, visit func(Entry) error) error {
	r, err := OpenReader(ctx, b, s, o, firstOf(s, o))
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	for {
		e, err := r.Next(ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err == nil {
			err = visit(e)
		}
		if err != nil {
			return err
		}
	}
}

func readOnce(ctx context.Context, b Backend, s Stream, o RecoveryOptions, visit func(Entry) error) error {
	return ReadVerified(ctx, b, s, o, firstOf(s, o), visit)
}

func firstOf(s Stream, o RecoveryOptions) record.Position {
	if o.PreviousSeal == nil {
		return s.position(1)
	}
	return s.position(o.PreviousSeal.Position.Sequence + 1)
}

func pinTwice(ctx context.Context, b Backend, s Stream, o RecoveryOptions, visit func(Entry) error) error {
	if _, err := Recover(ctx, b, s, o); err != nil {
		return err
	}
	return NewCursor(b, s, o).scanAll(ctx, func() {}, visit)
}

// tryRead reads a copy of the files. An error of visit comes at frame stop, if that is not 0. For a
// reading that failed the frames do not count: nobody may use them.
func tryRead(t *testing.T, files streamFiles, s Stream, o RecoveryOptions, way readWay, stop int) (r reading) {
	t.Helper()
	b, seen := files.put(t, s), 0
	err := way(context.Background(), b, s, o, func(e Entry) error {
		if seen++; seen == stop {
			return errors.New("stopped by the visit")
		}
		r.entries = append(r.entries, e)
		return nil
	})
	if err != nil {
		r.err, r.entries = fmt.Sprintf("%T %v", err, err), nil
	}
	r.files = filesOf(t, b, s)
	return r
}

// rebuildOnce is the first Refresh of a cursor; the frames are those since the last reset.
func rebuildOnce(t *testing.T, files streamFiles, s Stream, o RecoveryOptions, stop int) (r reading) {
	t.Helper()
	b, seen := files.put(t, s), 0
	err := NewCursor(b, s, o).Refresh(context.Background(), func() { seen, r.entries = 0, nil }, func(e Entry) error {
		if seen++; seen == stop {
			return errors.New("stopped by the visit")
		}
		r.entries = append(r.entries, e)
		return nil
	})
	if err != nil {
		r.err, r.entries = fmt.Sprintf("%T %v", err, err), nil
	}
	r.files = filesOf(t, b, s)
	return r
}

func requireSameReading(t *testing.T, what string, files streamFiles, s Stream, o RecoveryOptions) (refused bool) {
	t.Helper()
	for _, stop := range []int{0, 2} {
		two, one := tryRead(t, files, s, o, readTwice, stop), tryRead(t, files, s, o, readOnce, stop)
		if !reflect.DeepEqual(two, one) {
			t.Fatalf("%s, stop %d: two readings say %q with %d frames, one says %q with %d; same files: %v", what, stop, two.err, len(two.entries), one.err, len(one.entries), reflect.DeepEqual(two.files, one.files))
		}
		two, one = tryRead(t, files, s, o, pinTwice, stop), rebuildOnce(t, files, s, o, stop)
		if !reflect.DeepEqual(two, one) {
			t.Fatalf("%s, stop %d: Recover and a scan say %q with %d frames, Refresh says %q with %d; same files: %v", what, stop, two.err, len(two.entries), one.err, len(one.entries), reflect.DeepEqual(two.files, one.files))
		}
		refused = refused || stop == 0 && one.err != ""
	}
	return refused
}

func damagedStreams(t *testing.T, s Stream) (whole streamFiles, names []string) {
	t.Helper()
	sim := simulator(t, vfs.Config{}, s)
	w := mustWriter(t, sim, s, testOptions(s))
	for range 9 {
		mustAppend(t, w, s)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	whole = filesOf(t, sim, s)
	for name := range whole {
		names = append(names, name)
	}
	slices.Sort(names)
	if len(names) < 3 || !strings.HasSuffix(names[len(names)-1], "-open.hfj") {
		t.Fatalf("want two closed segments and an open one: %v", names)
	}
	return whole, names
}

func (f streamFiles) with(name string, raw []byte) streamFiles {
	c := streamFiles{}
	for n, b := range f {
		c[n] = b
	}
	if raw == nil {
		delete(c, name)
	} else {
		c[name] = raw
	}
	return c
}

func requireFaults(t *testing.T, whole streamFiles, names []string, s Stream, o RecoveryOptions) {
	t.Helper()
	refused, step := 0, 13
	if os.Getenv("HFS_EVERY_BYTE") != "" {
		step = 1
	}
	try := func(what string, f streamFiles) {
		if requireSameReading(t, what, f, s, o) {
			refused++
		}
	}
	try("whole", whole)
	if refused != 0 {
		t.Fatal("the whole stream is refused")
	}
	for i, name := range names {
		raw := whole[name]
		for at := i; at < len(raw); at += step {
			flipped := slices.Clone(raw)
			flipped[at] ^= 1 << (at % 8)
			try(fmt.Sprintf("%s byte %d", name, at), whole.with(name, flipped))
			try(fmt.Sprintf("%s cut at %d", name, at), whole.with(name, slices.Clone(raw[:at])))
		}
		try(name+" gone", whole.with(name, nil))
		try(name+" and more", whole.with(name, append(slices.Clone(raw), 0)))
		try(name+" twice", whole.with(name, append(slices.Clone(raw), raw...)))
		for _, other := range names[i+1:] {
			try(name+" and "+other+" changed places", whole.with(name, whole[other]).with(other, raw))
		}
		if open := name[:21] + "open.hfj"; open != name {
			try(name+" not published", whole.with(name, nil).with(open, raw))
		}
	}
	last, open := names[len(names)-2], names[len(names)-1]
	try("the last SEAL not published", whole.with(open, nil).with(last, nil).with(last[:21]+"open.hfj", whole[last]))
	try("no segments", streamFiles{})
	if refused < 1000/step {
		t.Fatalf("only %d damages were refused", refused)
	}
}

func TestOneReadingRefusesWhatTwoDid(t *testing.T) {
	repair := func(context.Context, Tail) error { return nil }
	for _, kind := range []uint8{1, 2} {
		s := testStream(kind)
		whole, names := damagedStreams(t, s)
		t.Run(fmt.Sprintf("kind %d", kind), func(t *testing.T) {
			t.Parallel()
			requireFaults(t, whole, names, s, RecoveryOptions{})
		})
		t.Run(fmt.Sprintf("kind %d, repaired", kind), func(t *testing.T) {
			t.Parallel()
			requireFaults(t, whole, names, s, RecoveryOptions{Repair: repair})
		})
		t.Run(fmt.Sprintf("kind %d, trimmed", kind), func(t *testing.T) {
			t.Parallel()
			entries := readAll(t, whole.put(t, s), s)
			i := slices.IndexFunc(entries, func(e Entry) bool { _, seal := e.Record.Payload.(record.SegmentSeal); return seal })
			o := RecoveryOptions{PreviousSeal: &entries[i].Reference, Trimmed: true}
			requireSameReading(t, "with what the trim left behind", whole, s, o)
			wrong := *o.PreviousSeal
			wrong.SHA256[0] ^= 1
			other := *o.PreviousSeal
			other.Position.Epoch++
			for _, anchor := range []record.FrameRef{wrong, other} {
				if !requireSameReading(t, "another anchor", whole, s, RecoveryOptions{PreviousSeal: &anchor, Trimmed: true}) {
					t.Fatal("another anchor was taken")
				}
			}
			if !requireSameReading(t, "another anchor and no segments", streamFiles{}, s, RecoveryOptions{PreviousSeal: &other, Trimmed: true}) {
				t.Fatal("the anchor of another stream was taken")
			}
			requireFaults(t, whole.with(names[0], nil), names[1:], s, o)
		})
	}
}

// TestReadingsOfAStream counts them, so that a second one does not come back unseen.
func TestReadingsOfAStream(t *testing.T) {
	s := testStream(1)
	whole, _ := damagedStreams(t, s)
	size := int64(0)
	for _, raw := range whole {
		size += int64(len(raw))
	}
	for name, read := range map[string]func(Backend) error{
		"ReadVerified": func(b Backend) error {
			return readOnce(context.Background(), b, s, RecoveryOptions{}, func(Entry) error { return nil })
		},
		"Refresh": func(b Backend) error {
			return NewCursor(b, s, RecoveryOptions{}).Refresh(context.Background(), func() {}, func(Entry) error { return nil })
		},
	} {
		b := whole.put(t, s)
		before := workstats.Read()
		if err := read(b); err != nil {
			t.Fatal(err)
		}
		did := workstats.Read().Sub(before)
		if did.RecordBytesRead != size || did.EncodedBytes != size || did.HashedBytes > 2*size {
			t.Errorf("%s read %d, encoded %d and hashed %d bytes of a stream of %d: want it once, once and at most twice", name, did.RecordBytesRead, did.EncodedBytes, did.HashedBytes, size)
		}
	}
}
