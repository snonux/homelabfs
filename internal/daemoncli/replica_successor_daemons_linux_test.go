//go:build linux

package daemoncli

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/viewdigest"
)

// labHistory has the frames that the daemons A and C wrote to their disks.
type labHistory struct {
	verify.FrameMap
	streams map[record.OriginStream][]recovery.Frame
	a       record.OriginStream
	c       record.OriginStream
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
		if err != nil || len(streams) != 1 {
			t.Fatalf("daemon %d has %d journals: %v", m, len(streams), err)
		}
		s := streams[0]
		scan, err := recovery.ScanStream(t.Context(), disk, s, x.serves[m].opts.journals)
		if err != nil {
			t.Fatal(err)
		}
		if h.streams[s] = scan.Frames; m == 0 {
			h.a = s
		} else {
			h.c = s
		}
		for _, f := range scan.Frames {
			h.FrameMap[f.Ref] = f.Raw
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
		if foreign = foreign || h.unsaved(i); foreign {
			continue // no checkpoint takes such a slot (closure.VerifyFrames), so none is behind it
		}
		// The cut ends with the slot, or with all that C, A or both wrote before the next one:
		// syncs, and reports and seals of returns. A report that came after that one's grant
		// is in no cut before it.
		for later := range 4 {
			a, c := h.ends[i], *h.slots[i].Result
			if i+1 < len(h.slots) && later&1 != 0 && !h.unsaved(i+1) {
				c = h.before(h.slots[i+1].Fragment)
			}
			if i+1 < len(h.slots) && later&2 != 0 {
				a = h.before(h.slots[i+1].Grant)
			}
			m := record.ClosureCheckpoint{Cut: h.cuts[i], IssuedThrough: uint64(i + 1), Slots: h.slots[:i+1], Sources: []record.SourceCut{
				{Stream: h.a, Anchor: 1, Through: a.Sequence, Last: &a}, {Stream: h.c, Anchor: 1, Through: c.Sequence, Last: &c}}}
			check, err := fsservice.CheckReplicaPublications(m, nil, x.auth, h)
			if err != nil {
				t.Fatalf("cut %d at slot %d: %v", later, i+1, err)
			}
			checks = append(checks, check)
		}
	}
	x.sameAsA(h, baseline, suffix)
}

// unsaved reports whether slots[i] was granted to a launch that never saved it.
func (h *labHistory) unsaved(i int) bool {
	g, err := record.DecodeNormal(h.FrameMap[h.slots[i].Grant])
	return err == nil && g.Payload.(record.NormalGrant).OriginLaunch != h.slots[i].Fragment.Creator
}

func (h *labHistory) before(ref record.NormalRef) record.NormalRef {
	return h.streams[ref.Stream][ref.Sequence-2].Ref
}

// noTrust allows what a view that takes no write asks for.
type noTrust struct{}

func (noTrust) Check(context.Context, logicalview.Check) error { return nil }

// sameAsA rebuilds the view as a replica does and compares it with the one that A serves:
// the files, and for each slot the evidence with its sources and receipts.
func (x *labMounts) sameAsA(h *labHistory, baseline record.Hash, suffix logicalview.PublishedSuffix) {
	t := x.t
	t.Helper()
	// No other package can ask A's node for its view.
	field := reflect.ValueOf(x.serves[0].node).Elem()
	for _, name := range []string{"repl", "roles", "closure"} {
		field = field.FieldByName(name).Elem()
	}
	theirs := *(**logicalview.Store)(unsafe.Pointer(field.FieldByName("view").UnsafeAddr()))
	view, recovery, err := serveViewLimits.WithDefaults().Room()
	if err != nil {
		t.Fatal(err)
	}
	var room admission.Config
	for class, bytes := range map[admission.Class]uint64{admission.Memory: view, admission.Recovery: recovery} {
		r := admission.Resources{Bytes: bytes, OwnerRAM: bytes, Operations: 1}
		room.Pools[class] = admission.Limits{Global: r, PerPeer: r, PerVolume: r}
	}
	budget, err := admission.New(room)
	if err != nil {
		t.Fatal(err)
	}
	check, err := fsservice.CheckGenesisPublications(x.auth, baseline, h)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := verify.New(verify.Config{Authority: x.auth, Frames: h, Delegate: noTrust{}, Journals: h})
	if err != nil {
		t.Fatal(err)
	}
	empty, _, err := normalnode.EmptyBaseline{Limits: serveStoreLimits, MaxBytes: 1 << 20, Shared: true}.BaselineFor(t.Context(), x.auth)
	if err != nil {
		t.Fatal(err)
	}
	ours, err := logicalview.ReplayGenesis(t.Context(), logicalview.Config{Authority: x.auth, Generation: record.UUID{1}, Baseline: []storage.Snapshot{empty}, Budget: budget,
		Verifier: verifier, Limits: serveViewLimits}, logicalview.GenesisReplay{Suffix: suffix, Check: check, Confirm: func(context.Context) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := ours.Close(); err != nil {
			t.Error(err)
		}
	}()
	digest := func(s *logicalview.Store) viewdigest.Inspection {
		got, err := viewdigest.Inspect(t.Context(), s, x.auth.Volumes[0].Volume, h.cuts[len(h.cuts)-1])
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if a, b := digest(theirs), digest(ours); a != b {
		t.Errorf("A has %+v, the replay %+v", a, b)
	}
	claims := func(s *logicalview.Store) map[uint64]logicalview.Claim {
		out := map[uint64]logicalview.Claim{}
		for _, c := range s.Claims() {
			out[c.Stage.Slot.Serial] = c
		}
		return out
	}
	a, b := claims(theirs), claims(ours)
	if len(a) != len(h.slots) || len(b) != len(h.slots) {
		t.Fatalf("%d slots, A has %d, the replay %d", len(h.slots), len(a), len(b))
	}
	for i := range a {
		before, after := a[i].Stage, b[i].Stage
		before.Intent, after.Intent = nil, nil // A has the request there, a replica only the grant's name
		a, b := *a[i].Evidence, *b[i].Evidence
		for what, same := range map[string]bool{"outcome": a.NoEffect == b.NoEffect && a.Selected == b.Selected && bytes.Equal(a.Result, b.Result), "stage": reflect.DeepEqual(before, after),
			"sources": reflect.DeepEqual(a.Sources, b.Sources), "receipts": slices.Equal(a.Acceptances, b.Acceptances)} {
			if !same {
				t.Errorf("slot %d: A has other %s than the replay", i, what)
			}
		}
	}
}

// A replica takes the whole history of three real daemons in which node C came back and
// ended what it had left open, and whose new launch then writes on in the same journal.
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
				} else if l := g.Payload.(record.NormalGrant).OriginLaunch; l.Node == h.c.Origin && l.Incarnation != old {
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

// C comes back many times and goes on in its one journal: with and without writes of its own
// between two returns, and with a write that the next launch ends in several of them.
func TestReplicaTakesTheHistoryOfManyReturns(t *testing.T) {
	x, m, o, c := cutLab(t)
	file := x.create(0, "file")
	has := "before"
	if st := x.write(0, file, has); st != 0 {
		t.Fatalf("WRITE: %d", st)
	}
	returns := []struct {
		kind    uint16 // where C ends, 0: nothing is under way
		behind  bool
		happens bool
		writes  bool // C's new launch writes, too
	}{
		{record.NormalChoiceKind, true, true, false},
		{record.NormalFragmentKind, true, false, false}, // the write after a return that ended one
		{0, false, false, false},
		{0, false, false, true}, // three returns after one another, then a write
		{record.NormalResultKind, false, true, true},
		{record.NormalResultKind, true, true, false},
		{0, false, false, false},
		{record.NormalChoiceKind, true, true, false}, // two returns, then a write that a third ends
		{0, false, false, true},
		{record.NormalFragmentKind, false, false, false}, // no cut from here on
		{0, false, false, false},                         // the next grant goes to a launch that then never writes
		{record.NormalFragmentKind, false, false, true},
	}
	for i, tc := range returns {
		if data := fmt.Sprintf("open%02d", i); tc.kind == 0 {
			x.reviewGone()
		} else {
			c.again(tc.kind, tc.behind)
			x.endAt(c, i%2*2, 7, x.writeArgs(file, data))
			if tc.happens {
				has = data
			}
		}
		x.back(m, c.of(o), 8+i)
		if tc.writes {
			has = x.reviewServes(i, file, has)
			continue
		}
		x.await("C's return", x.allReady)
		x.dial(2)
	}
	h := x.history()
	reports := 0
	for _, f := range h.streams[h.c] {
		if f.Ref.Kind == record.NormalLifetimeReportKind {
			reports++
		}
	}
	if reports != len(returns) { // sent again at each return, but written once
		t.Fatalf("%d reports for %d returns", reports, len(returns))
	}
	t.Logf("%d slots: %s", len(h.slots), h.order(h.streams[h.c][0].Ref.Creator.Incarnation))
	x.replays(h)
}

// order names C's frames in their order, those of a later launch than old with a star.
func (h *labHistory) order(old record.UUID) string {
	names := map[uint16]string{record.NormalFragmentKind: "fragment", record.NormalChoiceKind: "choice", record.NormalResultKind: "result",
		record.NormalLifetimeReportKind: "report", record.NormalBarrierKind: "sync"}
	var out []string
	for _, f := range h.streams[h.c] {
		n := names[f.Ref.Kind]
		if f.Ref.Creator.Incarnation != old {
			n += "*"
		}
		out = append(out, n)
	}
	return strings.Join(out, " ")
}
