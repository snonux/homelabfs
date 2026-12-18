package segment

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task b65 review: each guard of abandonedOpen has a case that reaches it
// alone, and a corrupt complete OPEN is never taken for an abandoned file.

// reencode decodes a complete frame, lets change alter it and encodes it
// again with valid checksums.
func reencode(t *testing.T, frame []byte, change func(*record.Record)) []byte {
	t.Helper()
	r, err := record.Decode(frame)
	if err != nil {
		t.Fatal(err)
	}
	change(&r)
	out, err := record.Encode(r)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// refusedTail plants data as the newest segment after a sealed stream and
// requires recovery and a writer to refuse it, leaving it unchanged.
func refusedTail(t *testing.T, s Stream, data []byte) {
	t.Helper()
	ctx := context.Background()
	sim, next := sealedStream(t, s, 3)
	name := openName(s, next)
	putFile(t, sim, name, data)
	if _, err := Recover(ctx, sim, s, RecoveryOptions{}); err == nil {
		t.Fatal("recovered a corrupt stream")
	}
	if _, err := NewWriter(ctx, sim, s, laterOptions(s)); err == nil {
		t.Fatal("opened a writer on a corrupt stream")
	}
	if got := fileBytes(t, sim, name); !bytes.Equal(got, data) {
		t.Fatal("refused newest segment was changed or removed")
	}
}

// TestCorruptCompleteOpenWithRecordsRefused (M8): the newest segment's
// complete first frame is its OPEN with a damaged byte, and acknowledged
// records follow. It is corruption, never an abandoned rotation.
func TestCorruptCompleteOpenWithRecordsRefused(t *testing.T) {
	s := testStream(1)
	open, rec := nextSegmentFrames(t, s, 3)
	for _, at := range []int{150, len(open) / 2, len(open) - 5} {
		data := append(bytes.Clone(open), rec...)
		data = append(data, reencode(t, rec, func(r *record.Record) { r.Header.Sequence++ })...)
		data[at] ^= 0x40
		// The damage is a complete-frame error, not a torn frame.
		_, err := record.Decode(data[:len(open)])
		var frameErr *record.Error
		if !errors.As(err, &frameErr) || frameErr.Kind == record.Torn {
			t.Fatalf("byte %d: damaged OPEN decodes as %v, want a complete-frame error", at, err)
		}
		refusedTail(t, s, data)
	}
}

// TestTornFirstFrameGuards reaches each header guard alone: a torn first
// frame that differs from the expected OPEN in exactly one of kind, stream
// or sequence.
func TestTornFirstFrameGuards(t *testing.T) {
	s := testStream(1)
	open, rec := nextSegmentFrames(t, s, 3)
	o, err := record.Decode(open)
	if err != nil {
		t.Fatal(err)
	}
	seq := o.Header.Sequence
	cases := map[string][]byte{
		// A record (not kind 67) at the OPEN's sequence in this stream.
		"kind": reencode(t, rec, func(r *record.Record) { r.Header.Sequence = seq }),
		// The OPEN at its sequence, but of another epoch of the volume.
		// (The codec wants its predecessor in the same epoch, so that moves
		// too; the guard reads only the header.)
		"stream": reencode(t, open, func(r *record.Record) {
			r.Header.Epoch++
			p := r.Payload.(record.SegmentOpen)
			p.PreviousSeal.Position.Epoch++
			r.Payload = p
		}),
		// The OPEN of this stream, one sequence later than the file's.
		"sequence": reencode(t, open, func(r *record.Record) {
			r.Header.Sequence++
			p := r.Payload.(record.SegmentOpen)
			p.First++
			p.PreviousSeal.Position.Sequence++
			r.Payload = p
		}),
	}
	for name, frame := range cases {
		t.Run(name, func(t *testing.T) {
			h, err := record.Decode(frame)
			if err != nil {
				t.Fatal(err)
			}
			_, isOpen := h.Payload.(record.SegmentOpen)
			if differs := map[string]bool{"kind": !isOpen, "stream": !s.matches(h.Header), "sequence": h.Header.Sequence != seq}; !differs[name] || len(differsBut(differs, name)) != 0 {
				t.Fatalf("case does not differ in %s alone: %v", name, differs)
			}
			for _, cut := range []int{144, 200, len(frame) - 1} {
				refusedTail(t, s, frame[:cut])
			}
		})
	}
}

func differsBut(d map[string]bool, name string) []string {
	var out []string
	for k, v := range d {
		if v && k != name {
			out = append(out, k)
		}
	}
	return out
}

// TestEmptySegmentAfterAnchorRefused (M5): an empty first retained segment
// after a caller's PreviousSeal anchor is not an interrupted rotation (no
// SEAL was verified in this scan); it is refused and kept.
func TestEmptySegmentAfterAnchorRefused(t *testing.T) {
	ctx := context.Background()
	s := testStream(1)
	sealed, next := sealedStream(t, s, 3)
	entries := readAll(t, sealed, s)
	anchor := entries[len(entries)-1].Reference
	if _, ok := entries[len(entries)-1].Record.Payload.(record.SegmentSeal); !ok {
		t.Fatal("stream does not end in its SEAL")
	}
	sim := simulator(t, vfs.Config{}, s)
	name := openName(s, next)
	putFile(t, sim, name, nil)
	if _, err := Recover(ctx, sim, s, RecoveryOptions{PreviousSeal: &anchor}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("empty segment after an anchor: %v, want corruption", err)
	}
	if _, err := sim.Stat(ctx, name); err != nil {
		t.Fatalf("refused segment not preserved: %v", err)
	}
}
