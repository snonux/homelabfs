//go:build linux

package daemoncli

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

// labHistory has the frames that the daemons A and C wrote to their disks.
type labHistory struct {
	verify.FrameMap
	streams map[record.OriginStream][]recovery.Frame
	a       record.OriginStream
	c       []record.OriginStream
	slots   []record.SlotMapping
	cuts    []record.SelectedRef
	ends    []record.NormalRef // A's receipt for the result of each slot
}

func (h *labHistory) After(ref record.NormalRef, match func(record.NormalRecord) bool) ([]byte, bool) {
	for _, f := range h.streams[ref.Stream] {
		if f.Ref.Sequence > ref.Sequence && match(f.Record) {
			return f.Raw, true
		}
	}
	return nil, false
}

func (x *labMounts) history() *labHistory {
	t := x.t
	t.Helper()
	h := &labHistory{FrameMap: verify.FrameMap{}, streams: map[record.OriginStream][]recovery.Frame{}}
	for _, m := range []int{0, 2} {
		disk := x.serves[m].journal
		streams, err := segment.OriginStreams(t.Context(), disk, x.auth.Cluster, x.auth.Volumes[0].Volume, x.serves[m].node.Identity().Node)
		if err != nil || m == 0 && len(streams) != 1 {
			t.Fatalf("daemon %d has %d journals: %v", m, len(streams), err)
		}
		for _, s := range streams {
			scan, err := recovery.ScanStream(t.Context(), disk, s, x.serves[m].opts.journals)
			if err != nil {
				t.Fatal(err)
			}
			if h.streams[s] = scan.Frames; m == 0 {
				h.a = s
			} else {
				h.c = append(h.c, s)
			}
			for _, f := range scan.Frames {
				h.FrameMap[f.Ref] = f.Raw
			}
		}
	}
	for _, f := range h.streams[h.a] {
		switch p := f.Record.Payload.(type) {
		case record.SlotSelection:
			h.cuts = append(h.cuts, record.SelectedRef{Slot: p.Slot, Certificate: f.Ref})
			choice, err := record.DecodeNormal(h.FrameMap[p.Choice])
			if err != nil {
				t.Fatal("choice of slot", p.Slot.Serial, err)
			}
			h.slots = append(h.slots, record.SlotMapping{Serial: p.Slot.Serial, Selection: f.Ref, Grant: p.Grant, Choice: p.Choice, Fragment: choice.Payload.(record.OriginChoice).Fragment[0]})
		case record.MemoryAcceptance:
			if p.Phase == 3 {
				h.slots[len(h.slots)-1].Result = &p.Target
				h.ends = append(h.ends, f.Ref)
			}
		}
	}
	return h
}

// replays checks all slots as a replica does, from the first one on and behind each of them.
func (x *labMounts) replays(h *labHistory) {
	t := x.t
	t.Helper()
	snapshot, _, err := normalnode.EmptyBaseline{Limits: serveStoreLimits, MaxBytes: 1 << 20, Shared: true}.BaselineFor(t.Context(), x.auth)
	if err != nil {
		t.Fatal(err)
	}
	g, err := record.DecodeNormal(h.FrameMap[h.slots[0].Grant])
	if err != nil {
		t.Fatal(err)
	}
	baseline := g.Payload.(record.NormalGrant).Baseline
	suffix, err := fsservice.GenesisSuffix(baseline, h.cuts[len(h.cuts)-1], 64, h)
	if err != nil {
		t.Fatal(err)
	}
	genesis, err := fsservice.CheckGenesisPublications(x.auth, baseline, h)
	if err != nil {
		t.Fatal(err)
	}
	checks, foreign := []logicalview.CheckPublication{genesis}, false
	for i := range h.slots {
		c, err := suffix.Next(t.Context(), i, snapshot.Image)
		if err != nil {
			t.Fatalf("slot %d: %v", i+1, err)
		}
		for from, check := range checks {
			if err := check(t.Context(), storage.CopyImage(snapshot.Image), c); err != nil {
				t.Fatalf("slot %d behind slot %d: %v", i+1, from, err)
			}
		}
		if !c.Evidence.NoEffect {
			if snapshot, err = storage.Project(t.Context(), snapshot, c.Stage.Operations, storage.Limits{}, 1<<20); err != nil {
				t.Fatal(err)
			}
		}
		if g, err := record.DecodeNormal(h.FrameMap[h.slots[i].Grant]); err != nil {
			t.Fatal(err)
		} else if g.Payload.(record.NormalGrant).OriginLaunch != h.slots[i].Fragment.Creator {
			foreign = true // no checkpoint takes such a slot (closure.VerifyFrames), so none is behind it
		}
		if foreign {
			continue
		}
		m := record.ClosureCheckpoint{Cut: h.cuts[i], IssuedThrough: uint64(i + 1), Slots: h.slots[:i+1]}
		m.Sources = append(m.Sources, record.SourceCut{Stream: h.a, Anchor: 1, Through: h.ends[i].Sequence, Last: &h.ends[i]})
		for _, s := range h.c {
			for j := i; j >= 0; j-- {
				if last := h.slots[j].Result; last.Stream == s {
					m.Sources = append(m.Sources, record.SourceCut{Stream: s, Anchor: 1, Through: last.Sequence, Last: last})
					break
				}
			}
		}
		check, err := fsservice.CheckReplicaPublications(m, nil, x.auth, h)
		if err != nil {
			t.Fatalf("cut at slot %d: %v", i+1, err)
		}
		checks = append(checks, check)
	}
}

// A replica takes the whole history of three real daemons in which node C came back and
// ended what it had left open, and whose new launch then writes on, in a journal of its own.
func TestReplicaTakesTheHistoryOfAReturnedNode(t *testing.T) {
	for name, tc := range map[string]struct {
		kind   uint16
		behind bool
		want   string
	}{
		"not saved": {record.NormalFragmentKind, false, "before"},
		"saved":     {record.NormalFragmentKind, true, "before"},
		"decided":   {record.NormalChoiceKind, true, "during"},
		"selected":  {record.NormalResultKind, false, "during"},
		"finished":  {record.NormalResultKind, true, "during"},
		"open sync": {record.NormalBarrierKind, true, "during"},
	} {
		t.Run(name, func(t *testing.T) {
			x, m, o, c := cutLab(t)
			file := x.create(2, "file")
			if st := x.write(2, file, "before"); st != 0 {
				t.Fatalf("WRITE: %d", st)
			}
			old := x.serves[2].node.Identity().Incarnation
			c.arm(tc.kind, tc.behind)
			x.endAt(c, 2, 7, x.writeArgs(file, "during"))
			x.back(m, o, 8)
			x.goesOn(file, tc.want)
			h := x.history()
			own := 0
			for _, s := range h.slots {
				if g, err := record.DecodeNormal(h.FrameMap[s.Grant]); err != nil {
					t.Fatal(err)
				} else if l := g.Payload.(record.NormalGrant).OriginLaunch; l.Node == h.c[0].Origin && l.Incarnation != old {
					own++
				}
			}
			if own == 0 {
				t.Fatal("C's new launch wrote nothing of its own")
			}
			t.Logf("%d slots, %d of C's new launch: %s", len(h.slots), own, h.order(old))
			x.replays(h)
		})
	}
}

// order names C's frames in their order, those of its new launch with a star.
func (h *labHistory) order(old record.UUID) string {
	names := map[uint16]string{record.NormalFragmentKind: "fragment", record.NormalChoiceKind: "choice", record.NormalResultKind: "result",
		record.NormalLifetimeReportKind: "report", record.NormalBarrierKind: "sync"}
	var out []string
	for _, s := range h.c {
		out = append(out, "\njournal:")
		for _, f := range h.streams[s] {
			n := names[f.Ref.Kind]
			if f.Ref.Creator.Incarnation != old {
				n += "*"
			}
			out = append(out, n)
		}
	}
	return strings.Join(out, " ")
}
