package origintxn

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Keep every field except origin identical, including the journal ID.
// Both disks have two real sealed instances and an open tail.
func reviewTwoDisks(t *testing.T) (RecoverInput, []Journal) {
	t.Helper()
	in := RecoverInput{Checkpoint: &record.MixedClosureCheckpoint{}, Archives: map[record.ArtifactRef][]byte{},
		ArchiveThrough: map[record.OriginStream]uint64{}}
	m := &in.Checkpoint.Manifest
	m.Authority = record.Hash{17}
	v := closure.View{Authority: record.NormalAuthority{Cluster: id(1), Closure: id(9)}}
	var full []Journal
	for _, node := range []record.UUID{id(10), id(11)} {
		stream := record.OriginStream{Cluster: id(1), Volume: id(2), Generation: id(3), Configuration: id(4), Epoch: 1, Origin: node, Journal: id(5)}
		s := closure.Stream{Stream: stream, Anchor: 1}
		end := selection.End{Stream: stream, First: 1, Through: 5, Frames: map[uint64]record.NormalRef{}}
		for i := uint64(1); i <= 5; i++ {
			rec := record.NormalRecord{Stream: stream, Sequence: i, Operation: id(7),
				Creator: record.Launch{Node: node, Incarnation: id(8)}, Payload: record.OriginOpen{Segment: id(9), MaximumBytes: 1024}}
			if i > 1 {
				rec.Payload = record.NormalFrontier{Stream: stream, Received: i - 1, Durable: i - 1}
			}
			raw, err := record.EncodeNormal(rec)
			if err != nil {
				t.Fatal(err)
			}
			if end.Frames[i], err = record.NormalReference(raw); err != nil {
				t.Fatal(err)
			}
			s.Frames = append(s.Frames, raw)
		}
		a, b := reviewArchivePair(t, v, s)
		m.Archive = append(m.Archive, a.ref, b.ref)
		in.Archives[a.ref.Artifact], in.Archives[b.ref.Artifact] = a.data, b.data
		in.ArchiveThrough[stream] = 4
		in.Witnesses = append(in.Witnesses, Witness{Authority: m.Authority, Disk: selection.Disk{Node: node, Ends: []selection.End{end}}})
		in.Journals = append(in.Journals, Journal{Node: node, Frames: s.Frames[4:]})
		full = append(full, Journal{Node: node, Frames: s.Frames})
	}
	return in, full
}

func TestReviewArchiveOriginsIndependent(t *testing.T) {
	in, full := reviewTwoDisks(t)
	slices.Reverse(in.Journals)
	slices.Reverse(full)
	got, err := in.replayArchive()
	if err != nil || !reflect.DeepEqual(got, full) {
		t.Fatalf("reversed sources did not reconstruct their own histories, %v", err)
	}
	a, b := in.Journals[0], in.Journals[1]
	saved := slices.Clone(in.Journals)
	for name, journals := range map[string][]Journal{
		"missing second":          {a},
		"same suffix":             {a, {Node: b.Node, Frames: a.Frames}},
		"duplicate after both":    {a, b, a},
		"duplicate before second": {a, a, b},
	} {
		trial := in
		trial.Journals = journals
		if out, err := trial.replayArchive(); !errors.Is(err, ErrContradiction) || out != nil {
			t.Errorf("%s returned %d journals, %v", name, len(out), err)
		}
		if !reflect.DeepEqual(journals[0], saved[0]) || len(journals[0].Frames) != 1 {
			t.Errorf("%s changed the earlier suffix", name)
		}
	}
}

// Use a small remaining budget to hit both sides of the byte boundary
// without allocating 64 MiB in a unit test. Count archive headers too.
func TestReviewArchiveOriginsSharedBytes(t *testing.T) {
	in, _ := reviewTwoDisks(t)
	total := 0
	for _, raw := range in.Archives {
		total += len(raw)
	}
	for _, extra := range []int{0, -1} {
		room := total + extra
		for i, w := range in.Witnesses {
			end := w.Disk.Ends[0]
			frames, err := in.replayPrefix(end, 4, &room)
			if extra < 0 && i == 1 {
				if !errors.Is(err, ErrContradiction) || frames != nil {
					t.Fatalf("shared room exceeded, %v", err)
				}
			} else if err != nil || len(frames) != 4 {
				t.Fatalf("prefix %d refused, %v", i, err)
			}
		}
		if room < 0 || extra == 0 && room != 0 {
			t.Fatalf("unused room %d, extra %d", room, extra)
		}
	}
}

// Deliberately omit the journals. Only a request within both bounds
// should get past validation and reach the missing journal check.
func TestReviewArchiveOriginsLimits(t *testing.T) {
	in := RecoverInput{Checkpoint: &record.MixedClosureCheckpoint{}, Archives: map[record.ArtifactRef][]byte{},
		ArchiveThrough: map[record.OriginStream]uint64{}}
	for i := byte(1); i <= 32; i++ {
		in.ArchiveThrough[record.OriginStream{Origin: id(i)}] = 128
	}
	check := func(want string) {
		t.Helper()
		if out, err := in.replayArchive(); out != nil || !errors.Is(err, ErrContradiction) || !strings.Contains(err.Error(), want) {
			t.Fatalf("wanted %q, got %v", want, err)
		}
	}
	s := record.OriginStream{Origin: id(32)}
	check("without the origin journal")
	in.ArchiveThrough[s]++
	check("total archive replay length")
	in.ArchiveThrough[s] = ^uint64(0)
	check("total archive replay length")
	in.ArchiveThrough[s] = 1
	in.ArchiveThrough[record.OriginStream{Origin: id(33)}] = 1
	check("1 to 32 prefixes")
	delete(in.ArchiveThrough, s)
	delete(in.ArchiveThrough, record.OriginStream{Origin: id(33)})
	in.ArchiveThrough[record.OriginStream{Origin: id(1), Journal: id(77)}] = 1
	check("duplicate origin")
}
