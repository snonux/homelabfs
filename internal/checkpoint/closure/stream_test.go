package closure

import (
	"reflect"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/simtest"
)

// read is v with every stream read frame by frame; keep says of which the bytes stay.
func read(t *testing.T, v View, keep func(record.NormalRef) bool) View {
	t.Helper()
	streams := v.Streams
	v.Streams = nil
	for _, s := range streams {
		out := Stream{Stream: s.Stream, Anchor: s.Anchor}
		for _, raw := range s.Frames {
			ref, err := record.NormalReference(raw)
			if err == nil {
				err = out.Take(ref, raw, keep(ref))
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if out.Through() != s.Through() {
			t.Fatalf("the stream ends at %d, read at %d", s.Through(), out.Through())
		}
		v.Streams = append(v.Streams, out)
	}
	return v
}

// The manifest of streams that were read frame by frame is that of the whole streams. A
// needed frame that was not kept fails the capture, and so does a gap.
func TestCaptureOfReadStreams(t *testing.T) {
	w := simtest.New(t, 1)
	w.Submit(simtest.NodeC, "w1", write("XY"))
	w.Run()
	w.Submit(simtest.NodeD, "w2", write("ZW"))
	w.Run()
	v := simView(t, w)
	want, err := Capture(v, simMeta())
	if err != nil {
		t.Fatal(err)
	}
	named := map[record.NormalRef]bool{}
	for _, s := range want.Slots {
		for _, ref := range []record.NormalRef{s.Selection, s.Grant, s.Choice, s.Fragment, *s.Result} {
			named[ref] = true
		}
	}
	for _, ref := range want.Unresolved {
		named[ref] = true
	}
	got, err := Capture(read(t, v, func(ref record.NormalRef) bool { return named[ref] }), simMeta())
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("another manifest: %+v, %v", got, err)
	}
	for without := range named {
		if without.Kind == record.NormalResultKind {
			continue // a slot may have none: the producer's own test holds it to keep them
		}
		if _, err := Capture(read(t, v, func(ref record.NormalRef) bool { return named[ref] && ref != without }), simMeta()); err == nil {
			t.Errorf("captured without the bytes of a frame of kind %d", without.Kind)
		}
	}

	first, _ := record.NormalReference(v.Streams[0].Frames[0])
	third, _ := record.NormalReference(v.Streams[0].Frames[2])
	s := Stream{Stream: v.Streams[0].Stream, Anchor: 1}
	if err := s.Take(first, v.Streams[0].Frames[0], true); err != nil {
		t.Fatal(err)
	}
	if err := s.Take(third, v.Streams[0].Frames[2], false); err == nil || !strings.Contains(err.Error(), "not contiguous") {
		t.Fatalf("a gap: %v", err)
	}
	s.Frames = v.Streams[0].Frames
	if _, err := (View{Streams: []Stream{s}}).Frames(); err == nil {
		t.Fatal("a stream both whole and read")
	}
}
