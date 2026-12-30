//go:build linux

package daemoncli

// What the authority after a second takeover begins with (task ad5, T14): the view of a successor, made from the disks alone.

import (
	"errors"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/storage"
)

// B and C serve behind a takeover, and C writes. The disks of the nodes give the view of the first authority, that one the start of
// the second, and the slots of the second end in the files that C reads.
func TestProofViewOfTheSecondAuthority(t *testing.T) {
	p := newServeProof(t)
	x := p.toI4()
	ids := x.committed()
	before := x.firstView()
	if before.Digest() != x.asks[2].View {
		t.Fatal("the disks give another view than the one that both nodes agreed on")
	}
	x.serves(2)
	x.serves(1)
	x.awaitsPair()

	idle := x.secondView(before)
	if through, cut := idle.Through(); through != 0 || cut != nil || idle.Digest() == before.Digest() {
		t.Errorf("nothing written: through %d, cut %+v", through, cut)
	}
	x.goesOn()
	v := x.secondView(before)
	if through, _ := v.Through(); through != 21 {
		t.Errorf("the second authority had %d slots, and C made 21 writes", through)
	}
	files := map[string]string{}
	data := map[fsapi.ObjectID]string{}
	s := v.Inherited().Files
	for i, f := range s.Image.Payloads {
		data[f.Object] = string(s.Data[i])
	}
	for _, e := range s.Image.Entries {
		if e.Target != nil {
			files[e.Name] = data[*e.Target]
		}
	}
	for _, name := range []string{"of1", "of2", "new"} {
		if want := p.reads(2, name); files[name] != want {
			t.Errorf("%s: the disks give %q, and C reads %q", name, files[name], want)
		}
	}
	for _, id := range ids {
		a, ok, err := before.Answer(t.Context(), id)
		b, okB, errB := v.Answer(t.Context(), id)
		if err != nil || errB != nil || !ok || !okB || !reflect.DeepEqual(a, b) {
			t.Errorf("operation %s of the first authority: %+v, %v, %v and then %+v, %v, %v", id, a, ok, err, b, okB, errB)
		}
	}

	in := x.secondInput()
	empty := x.empty()
	in.Empty = &empty
	if _, err := nextview.Build(t.Context(), in); !errors.Is(err, fsapi.Stale) {
		t.Errorf("the second authority over the empty volume: %v", err)
	}
	in.Before = before
	if _, err := nextview.Build(t.Context(), in); !errors.Is(err, fsapi.Invalid) {
		t.Errorf("two starts: %v", err)
	}
	in.Empty, in.Before = nil, v
	if _, err := nextview.Build(t.Context(), in); !errors.Is(err, fsapi.Stale) {
		t.Errorf("the second authority behind itself: %v", err)
	}
}

// awaitsPair waits until B takes the writes of C.
func (x *activated) awaitsPair() {
	x.t.Helper()
	b, c := x.p.serves[1], x.p.serves[2]
	x.p.await("the pair READY", func() bool {
		return b.etcdGate.keeper.Status().State == etcdgate.Open && c.etcdGate.keeper.Status().State == etcdgate.Open &&
			b.node.Replication().Ready() == nil && c.node.Replication().Ready() == nil && b.node.Replication().FirstWriteWait() == nil
	})
}

// empty is the volume before the first authority.
func (x *activated) empty() storage.Snapshot {
	x.t.Helper()
	empty, _, err := normalnode.EmptyBaseline{Limits: serveStoreLimits, MaxBytes: 1 << 20, Shared: true}.BaselineFor(x.t.Context(), x.auth)
	if err != nil {
		x.t.Fatal(err)
	}
	return empty
}

// firstView is the view that the first authority left, by the survey of S5.
func (x *activated) firstView() *nextview.View {
	x.t.Helper()
	both := x.same(1, 2)
	in := x.viewInput(x.auth, both.Disks)
	var err error
	if in.Survey, err = survey.InputOf(both.Attempt(x.auth, x.promise), both.Reports); err != nil {
		x.t.Fatal(err)
	}
	empty := x.empty()
	in.Empty = &empty
	return x.view(in)
}

// secondInput is the survey of the second authority. A has no slot under it: its disk is that of its death.
func (x *activated) secondInput() nextview.Input {
	x.t.Helper()
	next := x.asks[2].Authority
	promise := record.TransitionPromise{PredecessorAuthority: x.asks[2].Hash}
	var disks []survey.Disk
	var reports []survey.Report
	for m := range x.p.serves {
		d := survey.Disk{Reporter: x.p.launch(m), Lifetimes: x.p.lives[m], Journals: x.p.journalsOf(m)}
		r, err := survey.Seal(next, promise, d)
		if err != nil || r.Disk.Unread != "" {
			x.t.Fatalf("the disk of daemon %d: %v, %s", m, err, r.Disk.Unread)
		}
		disks, reports = append(disks, d), append(reports, r)
	}
	in := x.viewInput(next, disks)
	var err error
	if in.Survey, err = survey.InputOf(survey.Attempt{Authority: next, Promise: promise}, reports); err != nil {
		x.t.Fatal(err)
	}
	return in
}

func (x *activated) secondView(before *nextview.View) *nextview.View {
	x.t.Helper()
	in := x.secondInput()
	in.Before = before
	return x.view(in)
}

func (x *activated) viewInput(a record.NormalAuthority, disks []survey.Disk) nextview.Input {
	x.t.Helper()
	grants, err := nextview.FromDisks(disks)
	if err != nil {
		x.t.Fatal(err)
	}
	return nextview.Input{Old: a, Limits: x.p.serves[2].roles.Limits, Verifier: everyPhase{}, Grants: grants}
}

func (x *activated) view(in nextview.Input) *nextview.View {
	x.t.Helper()
	v, err := nextview.Build(x.t.Context(), in)
	if err != nil {
		x.t.Fatal(err)
	}
	return v
}
