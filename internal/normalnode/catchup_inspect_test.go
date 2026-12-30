package normalnode

import (
	"context"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/labrunner/treedigest"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/viewdigest"
)

// inspectWorld is a B that has all journals on its disk. Its view is a real one, rebuilt from a
// checkpoint and the journals, until replicaView can do it; edit may change what comes back.
type inspectWorld struct {
	*rebuildWorld
	volume record.UUID
	cut    record.SelectedRef
	want   []treedigest.Object
	budget *admission.Budget
	views  int
}

func newInspectWorld(t *testing.T, seed uint64) *inspectWorld {
	t.Helper()
	w := &inspectWorld{rebuildWorld: newRebuildWorld(t, seed), budget: viewBudget(t)}
	w.writes(roleC, "after1")
	w.writes(roleB, "after2")
	w.meets()
	w.catchesUp()
	w.cut, _ = w.closureOfA().published.Newest()
	w.volume = w.authority.Volumes[0].Volume
	w.want = []treedigest.Object{treeRoot()}
	for _, name := range []string{"slot 1", "slot 2", "slot 3", "after1", "after2"} {
		w.want = append(w.want, treeFile(0o644, 0, "", name))
	}
	w.gives(func(*logicalview.Store, *record.SelectedRef, *error) {})
	return w
}

func (w *inspectWorld) gives(edit func(*logicalview.Store, *record.SelectedRef, *error)) {
	w.c.viewer = func(ctx context.Context, _ uint64) (*logicalview.Store, record.SelectedRef, error) {
		w.views++
		settings := w.settings()
		settings.Budget = w.budget
		s, err := w.c.rebuildReplica(ctx, settings)
		if err != nil {
			return nil, record.SelectedRef{}, err
		}
		if w.budget.Usage().Used == (admission.Resources{}) {
			w.t.Error("wanted a view that holds memory")
		}
		w.retires(s)
		cut := w.cut
		edit(s, &cut, &err)
		return s, cut, err
	}
}

// retires takes the claims from s: a view of rebuildReplica does not close with them, one of
// replicaView does.
func (w *inspectWorld) retires(s *logicalview.Store) {
	w.t.Helper()
	var ids []record.UUID
	for _, c := range s.Claims() {
		ids = append(ids, c.Stage.Claim)
	}
	ctx := context.Background() // the inspection's may have ended
	if err := errors.Join(s.MarkBacking(ctx, w.cut, false, []byte("installed")), s.MarkBacking(ctx, w.cut, true, []byte("durable")), s.Retire(ctx, w.cut, ids, []byte("retired"))); err != nil {
		w.t.Error(err)
	}
}

// confirms writes the receiver checkpoints of what B has.
func (w *inspectWorld) confirms() {
	w.t.Helper()
	if err := w.c.round.receiver.Flush(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
}

// closed wants every view to have given its memory back.
func (w *inspectWorld) closed() {
	w.t.Helper()
	if used := w.budget.Usage().Used; used != (admission.Resources{}) {
		w.t.Errorf("a view was left open: %+v", used)
	}
}

func (w *inspectWorld) refusesInspection(ctx context.Context, volume record.UUID, slot uint64, want error, why string) {
	w.t.Helper()
	got, err := w.c.InspectReplica(ctx, volume, slot)
	if err == nil || want != nil && !errors.Is(err, want) || !strings.Contains(err.Error(), why) || got != (ReplicaInspection{}) {
		w.t.Errorf("%+v, %v; want %v (%s)", got, err, want, why)
	}
	w.closed()
}

func TestInspectReplica(t *testing.T) {
	w := newInspectWorld(t, 6830)
	w.confirms()
	slot := w.cut.Slot.Serial
	digest, err := treedigest.Digest(w.volume, slot, w.want)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // the first one takes nothing away
		got, err := w.c.InspectReplica(t.Context(), w.volume, slot)
		if err != nil {
			t.Fatal(err)
		}
		through := w.c.round.receiver.Status(w.cut.Certificate.Stream).Through
		want := ReplicaInspection{Node: w.b.local.Node, Volume: w.volume, Slot: slot, Certificate: w.cut.Certificate, Received: slot, Durable: slot, Applied: slot,
			JournalReceived: through, JournalDurable: through, Digest: digest, Objects: 6}
		if got != want || through < w.cut.Certificate.Sequence || w.cut.Certificate.Sequence <= slot {
			t.Fatalf("\n%+v\n%+v", got, want)
		}
		w.closed()
	}
	a, err := w.c.AdminInspectReplica(t.Context(), w.volume.String(), slot)
	if err != nil || a.Digest != digest || a.Slot != slot || a.Node != w.b.local.Node.String() || a.Certificate.Sequence != w.cut.Certificate.Sequence ||
		a.Certificate.StreamOrigin != w.authority.Sequencer.Node.String() || len(a.Certificate.SHA256) != 64 {
		t.Fatalf("%+v, %v", a, err)
	}
	if _, err := w.c.AdminInspectReplica(t.Context(), "x", slot); err == nil {
		t.Fatal("took a volume that is no UUID")
	}
}

// Every failure is an error without an answer, and leaves no view open.
func TestInspectReplicaRefuses(t *testing.T) {
	w := newInspectWorld(t, 6831)
	ctx, slot := t.Context(), w.cut.Slot.Serial

	// B has the certificate, but has not said so in its own journal.
	w.refusesInspection(ctx, w.volume, slot, ErrNotReady, "did not confirm that as durable yet")
	w.confirms()

	w.views = 0
	w.refusesInspection(ctx, fsapi.UUID{9}, slot, fsapi.CrossDevice, "this node has volume")
	w.refusesInspection(ctx, w.volume, 0, fsapi.Invalid, "begin at 1")
	w.c.o.Retention = &CatchUpRetention{}
	w.refusesInspection(ctx, w.volume, slot, nil, "trims")
	w.c.o.Retention = nil
	rcv := w.c.round.receiver
	w.c.round.receiver = nil
	w.refusesInspection(ctx, w.volume, slot, nil, "keeps no replica")
	w.c.round.receiver = rcv
	w.c.round.generation++
	w.refusesInspection(ctx, w.volume, slot, ErrNotReady, "no catch-up round")
	w.c.round.generation--
	if w.views != 0 {
		t.Errorf("%d views were built for nothing", w.views)
	}

	ended, cancel := context.WithCancel(ctx)
	cancel()
	w.refusesInspection(ended, w.volume, slot, context.Canceled, "")
	// It ends while the view is there.
	late, cancel := context.WithCancel(ctx)
	w.gives(func(*logicalview.Store, *record.SelectedRef, *error) { cancel() })
	w.refusesInspection(late, w.volume, slot, context.Canceled, "")

	broken := errors.New("a broken disk")
	for _, x := range []struct {
		name string
		edit func(*logicalview.Store, *record.SelectedRef, *error)
		want error
		why  string
	}{
		{"an error beside a view", func(_ *logicalview.Store, _ *record.SelectedRef, err *error) { *err = broken }, broken, ""},
		{"another slot", func(_ *logicalview.Store, cut *record.SelectedRef, _ *error) { cut.Slot.Serial-- }, nil, "got one at slot"},
		{"another certificate", func(_ *logicalview.Store, cut *record.SelectedRef, _ *error) { cut.Certificate.SHA256[0] ^= 1 }, nil, "another frame than the certificate"},
		{"a certificate that is not here", func(_ *logicalview.Store, cut *record.SelectedRef, _ *error) { cut.Certificate.Sequence += 1000 }, ErrNotReady, "this node has"},
		{"a certificate in no copy", func(_ *logicalview.Store, cut *record.SelectedRef, _ *error) { cut.Certificate.Stream.Journal[0] ^= 1 }, ErrCopyUnknown, "no copy"},
		{"another cut with a certificate that is here", func(_ *logicalview.Store, cut *record.SelectedRef, _ *error) { cut.Slot.Authority[0] ^= 1 }, viewdigest.ErrOtherCut, ""},
		{"a new round meanwhile", func(*logicalview.Store, *record.SelectedRef, *error) { next := *w.c.round; w.c.round = &next }, ErrNotReady, "changed meanwhile"},
	} {
		t.Run(x.name, func(t *testing.T) {
			w.gives(x.edit)
			w.refusesInspection(ctx, w.volume, slot, x.want, x.why)
		})
	}
	w.c.viewer = func(context.Context, uint64) (*logicalview.Store, record.SelectedRef, error) {
		return nil, w.cut, nil
	}
	w.refusesInspection(ctx, w.volume, slot, nil, "normalnode: ")
}

// A view that somebody still reads stays open, and then there is no answer.
func TestInspectReplicaThatDoesNotClose(t *testing.T) {
	w := newInspectWorld(t, 6832)
	w.confirms()
	var reader *logicalview.Observation
	w.gives(func(s *logicalview.Store, _ *record.SelectedRef, _ *error) { reader, _ = s.Begin(t.Context()) })
	got, err := w.c.InspectReplica(t.Context(), w.volume, w.cut.Slot.Serial)
	if reader == nil || !errors.Is(err, fsapi.Busy) || got != (ReplicaInspection{}) {
		t.Fatalf("%+v, %v", got, err)
	}
}

// At A the journal of the certificates is A's own: there is no copy and no checkpoint of it.
func TestInspectReplicaAtA(t *testing.T) {
	w := newInspectWorld(t, 6833)
	src, err := segment.OpenOriginSource(t.Context(), w.disks[roleA], w.cut.Certificate.Stream, segment.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	r := *w.c.round
	r.own = &SharedJournal{OriginSource: src, stream: w.cut.Certificate.Stream}
	received, durable, err := w.c.certified(t.Context(), &r, w.cut, nil)
	if err != nil || received != src.Next()-1 || durable != received || received < w.cut.Certificate.Sequence {
		t.Fatal(received, durable, err)
	}
	cut := w.cut
	cut.Certificate.Sequence = src.Next()
	if _, _, err := w.c.certified(t.Context(), &r, cut, nil); err == nil {
		t.Fatal("a certificate behind the end")
	}
}
