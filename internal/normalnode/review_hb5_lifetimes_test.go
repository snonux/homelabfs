package normalnode

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// C restarts before the predecessor of the installed checkpoint's slots. The
// manifest then lists slots of the later launch alone. A real history.
func TestReviewHb5RestartBeforeThePredecessorCheckpoint(t *testing.T) {
	w := &coveredWorld{retireWorld: newRetireWorld(t, 6711, 3)}
	w.disk = w.copies.disk
	w.again()
	w.fed(3) // slot 2 is C's
	w.mustPass(w.p)
	was := w.restartsC(175)
	w.fed(3) // slot 4 is C's, from its new lifetime
	w.mustPass(w.p)
	stopProducer(t, w.p)
	w.writes(roleC, "after1")
	w.writes(roleC, "after2")
	_, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil {
		t.Fatal(err)
	}
	if m.Predecessor == nil || slices.ContainsFunc(m.Slots, func(s record.SlotMapping) bool { return s.Fragment.Creator == was.launch }) {
		t.Fatal("wanted a manifest without a slot of the ended lifetime")
	}
	w.net.settle()
	check, err := fsservice.CheckReplicaPublications(m, nil, w.authority, w.closureOfA().frames)
	if err != nil {
		t.Fatal("the checkpoint after a restart is refused:", err)
	}
	suffix := w.everyClaim()[m.Cut.Slot.Serial:]
	last := slices.IndexFunc(m.Sources, func(c record.SourceCut) bool { return c.Stream == was.stream })
	if len(suffix) != 2 || last < 0 || m.Sources[last].Last.Kind != record.NormalResultKind {
		t.Fatal("wanted two later slots, and the ended journal with a result at its end")
	}
	for _, c := range suffix {
		if c.Stage.OriginLaunch == was.launch {
			t.Fatal("the suffix is of the ended lifetime")
		}
		reviewHb5Positions(t, check, c)
	}
}

// reviewHb5Positions wants the order of c's frames to be accepted. The redo
// comes after that and has no image of the predecessor here.
func reviewHb5Positions(t *testing.T, check logicalview.CheckPublication, c logicalview.Claim) {
	t.Helper()
	err := check(t.Context(), storage.Image{}, c)
	if err != nil && strings.Contains(err.Error(), "inconsistent publication") {
		t.Error(err)
	}
}

// The same shape with the lifetimes exchanged: the slots of the cut are of
// another launch of C, and the one that ended before them publishes the
// whole suffix. No later check of the replay notices it.
func TestReviewHb5EndedLifetimePublishesTheSuffix(t *testing.T) {
	checked, err := reviewOpusRestore(t, 6712, func(m record.ClosureCheckpoint, build func(record.ClosureCheckpoint) (logicalview.CheckPublication, error)) (logicalview.CheckPublication, error) {
		at := slices.IndexFunc(m.Slots, func(s record.SlotMapping) bool {
			return slices.ContainsFunc(m.Sources, func(c record.SourceCut) bool {
				return c.Stream == s.Fragment.Stream && c.Last.Kind == record.NormalResultKind && c.Stream.Origin != m.Cut.Slot.Sequencer.Node
			})
		})
		if at < 0 {
			t.Fatal("no slot of an origin whose journal ends in a result")
		}
		ended := m.Slots[at].Fragment.Stream
		later := func(ref record.NormalRef) record.NormalRef {
			ref.Stream.Journal[0] ^= 1
			ref.Creator.Incarnation[0] ^= 1
			return ref
		}
		m.Slots, m.Sources = slices.Clone(m.Slots), slices.Clone(m.Sources)
		for i, s := range m.Slots {
			if s.Fragment.Stream == ended {
				m.Slots[i].Fragment, m.Slots[i].Choice = later(s.Fragment), later(s.Choice)
			}
		}
		for _, c := range m.Sources {
			if c.Stream == ended {
				last := later(*c.Last)
				m.Sources = append(m.Sources, record.SourceCut{Stream: last.Stream, Anchor: c.Anchor, Through: c.Through, Last: &last})
			}
		}
		return build(m)
	})
	if err == nil || checked != 0 {
		t.Fatalf("a lifetime that ended before the slots of the cut published %d slots after it", checked)
	}
}

// B is A's memory recipient for A's own writes. Its receipts are placed in a
// stream of their own (KeptPartners.For), not in the journal of its origin
// role and of its receiver. So one lifetime of B has two journals, and a
// checkpoint that lists B's journal must not block A's own write.
func TestReviewHb5ReceiptsOfBAreNotInItsJournal(t *testing.T) {
	r := newRunWorld(t, 6713)
	r.ready()
	r.create("three")
	w := r.asks("own")
	if err := r.published(w, "own"); err != nil {
		t.Fatal(err)
	}
	cl := r.closure()
	state, err := cl.view.CheckpointState(t.Context(), *cl.view.Frontiers().Visible)
	if err != nil {
		t.Fatal(err)
	}
	claims := bySlot(state.Claims)
	claims = claims[len(claims)-2:]
	if claims[1].Stage.OriginLaunch != r.authority.Sequencer || claims[1].Stage.Recipient != r.authority.OwnerPartner {
		t.Fatal("wanted C's slot and then A's")
	}
	b := r.nodes[roleB]
	own := originStream(r.authority, b.launch.Node, b.r.roles.cfg.Journal)
	last := record.NormalRef{Stream: own, Sequence: 1, Creator: b.launch, Kind: record.NormalFrontierKind, SHA256: record.Hash{1}}
	m := record.ClosureCheckpoint{Cut: claims[0].Evidence.Selected, IssuedThrough: claims[0].Stage.Slot.Serial}
	for name, sources := range map[string][]record.SourceCut{
		"without B's journal": nil,
		"with B's journal":    {{Stream: own, Anchor: 1, Through: 1, Last: &last}},
	} {
		t.Run(name, func(t *testing.T) {
			m.Sources = sources
			check, err := fsservice.CheckReplicaPublications(m, nil, r.authority, cl.frames)
			if err != nil {
				t.Fatal(err)
			}
			reviewHb5Positions(t, check, claims[1])
		})
	}
}
