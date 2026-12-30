package normalnode

import (
	"bytes"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Second review of the cures (ad5): a takeover over an origin whose later launches report above a floor
// (docs/spec/Takeover/20-return-above-a-floor.md). Their lists begin behind a checkpoint; the takeover begins at slot 1.

// rc2Returned is a volume of which C stopped at message k and came back several times, above a floor.
type rc2Returned struct {
	w        *retireMount
	whole    []recovery.Frame // C's journal
	launches []record.Launch  // of C
	floors   int
	data     string // of the last write that a client was told of
	declined bool   // the write behind it was ended by the next launch
}

func rc2Returns(t *testing.T, seed uint64, k int64, n, returns int, sync bool) *rc2Returned {
	t.Helper()
	statedSettings.Store(seed, record.SettingsManifest(false))
	t.Cleanup(func() { statedSettings.Delete(seed) })
	w, f := newReturnMount(t, seed, n)
	q := fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("open")}
	if sync {
		q = fsapi.Command{Operation: fsapi.Sync, Object: f, Durability: fsapi.FileDurability}
	}
	w.stopsAt(k, q, true)
	o := w.returns(nil)
	out := &rc2Returned{w: w, whole: w.reviewWhole(), launches: []record.Launch{w.nodes[roleC].launch}, data: fmt.Sprint("write ", n-1)}
	for r := range returns {
		if o.s.Reports[0].Payload.Floor != nil {
			out.floors++
		}
		if !o.seal(o.tail) {
			t.Fatalf("message %d: no seal of return %d", k, r+1)
		}
		scan, kind := reviewComplete(t, o, recovery.Scan{Frames: out.whole})
		out.declined = out.declined || kind == "unsaved" || kind == "saved"
		out.whole, out.launches = scan.Frames, append(out.launches, o.x.successor)
		if r+1 == returns {
			break
		}
		if err := w.reviewCopied(out.whole); err != nil {
			t.Fatal(err)
		}
		next, err := o.reviewNextAbove(out.whole, 0x71+byte(r))
		if err != nil {
			t.Fatal(err)
		}
		o = next
	}
	return out
}

func (r *rc2Returned) own(role int) survey.Journal {
	t := r.w.retireWorld.t
	n := r.w.nodes[role]
	j := survey.Journal{Stream: originStream(r.w.authority, n.launch.Node, n.r.roles.cfg.Journal)}
	if role == roleC {
		for _, f := range r.whole {
			j.Frames = append(j.Frames, f.Raw)
		}
		return j
	}
	if role == roleB {
		j.Stream = originStream(r.w.authority, n.launch.Node, r.w.clients[roleB].repl.roles.cfg.Journal)
		j.Frames = r.w.copies.journal(roleB)
		return j
	}
	if err := segment.ScanOriginSource(t.Context(), r.w.disks[role], j.Stream, segment.OriginLimits{}, func(_ record.NormalRef, raw []byte) error {
		j.Frames = append(j.Frames, bytes.Clone(raw))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return j
}

// checks wants the last write that somebody was told of in the view, or the one behind it if that was not ended as declined.
func (r *rc2Returned) checks(what string, v *nextview.View, in nextview.Input) {
	t := r.w.retireWorld.t
	t.Helper()
	through, _ := v.Through()
	got := contents(v.Inherited().Files)["file"]
	want := []string{r.data, "open"}
	if r.declined {
		want = want[:1]
	}
	if !slices.Contains(want, got[:min(len(got), len(r.data))]) && !slices.Contains(want, got[:min(len(got), 4)]) {
		t.Errorf("%s: the successor has %q through slot %d, a client was told of %q (declined %v)", what, got, through, r.data, r.declined)
	}
	published := r.w.published()
	if r.declined { // the last slot has no effect, and C's disk can be from before that was written
		published--
	}
	if through < published {
		t.Errorf("%s: slot %d, and A published %d", what, through, r.w.published())
	}
	for _, s := range selection.Select(in.Survey).Cut {
		if s.Serial <= r.w.published() && s.Outcome != selection.OutcomeCommit && !r.declined {
			t.Errorf("%s: slot %d has no effect", what, s.Serial)
		}
	}
}

// With all disks, and without that of A, with a copy of its journal at B or without any.
func TestReviewRC2ATakeoverOverReturnsAboveAFloor(t *testing.T) {
	floors, declined := 0, 0
	for _, sync := range []bool{false, true} {
		for k := int64(1); k <= 14; k++ {
			r := rc2Returns(t, 93000+uint64(k), k, 9+int(k%3), 3, sync)
			floors += r.floors
			if r.declined {
				declined++
			}
			a, b, c := r.own(roleA), r.own(roleB), r.own(roleC)
			launch := func(role int) record.Launch { return r.w.nodes[role].launch }
			atC := survey.Disk{Reporter: r.launches[len(r.launches)-1], Lifetimes: r.launches, LostRAM: true, Journals: []survey.Journal{c}}
			atB := survey.Disk{Reporter: launch(roleB), Lifetimes: []record.Launch{launch(roleB)}, Journals: []survey.Journal{b}}
			atA := survey.Disk{Reporter: launch(roleA), Lifetimes: []record.Launch{launch(roleA)}, Journals: []survey.Journal{a, b, c}}
			what := fmt.Sprintf("message %d, sync %v", k, sync)
			in := r.w.mountWorld().input([]survey.Disk{atA, atB, atC}, nil)
			in.Limits.Ledger = 2000
			v := built(t, in)
			r.checks(what+", all", v, in)
			for _, copied := range []bool{false, true} {
				if copied {
					atB.Journals = append(slices.Clone(atB.Journals), a)
				}
				lost := r.lost(t, []survey.Disk{atB, atC})
				d := selection.Select(lost.Survey)
				if !d.Ready() {
					t.Errorf("%s, copied %v: A is lost and there is no cut: %+v", what, copied, d.Blocks)
					continue
				}
				got := built(t, lost)
				r.checks(fmt.Sprintf("%s, A lost, copied %v", what, copied), got, lost)
				if copied && got.Digest() != v.Digest() {
					t.Errorf("%s: another view without A's disk", what)
				}
			}
		}
	}
	if floors < 60 || declined == 0 {
		t.Fatalf("%d reports above a floor, %d worlds with a declined write", floors, declined)
	}
}

func (w *retireMount) mountWorld() *clientWorld {
	m := w.labMountWorld
	return m.clientWorld
}

// lost is the input without A.
func (r *rc2Returned) lost(t *testing.T, disks []survey.Disk) nextview.Input {
	t.Helper()
	gone := r.w.authority.Sequencer
	in := nextview.Input{Old: r.w.authority, Limits: r.w.nodes[roleA].r.roles.cfg.Limits, NamelessEnd: r.w.nodes[roleA].r.roles.cfg.NamelessEnd, Verifier: allowChecks{}}
	files, _, err := r.w.nodes[roleA].r.roles.cfg.Committed.(AuthorityCommitted).BaselineFor(t.Context(), r.w.authority)
	if err != nil {
		t.Fatal(err)
	}
	in.Empty = &files
	in.Limits.Ledger = 2000
	hash, err := record.NormalAuthorityHash(r.w.authority)
	if err != nil {
		t.Fatal(err)
	}
	a := survey.Attempt{Authority: r.w.authority, Promise: record.TransitionPromise{PredecessorAuthority: hash}, NoOwnWrites: true, Excluded: append([]record.Launch{gone}, r.launches...)}
	var reports []survey.Report
	var said []record.OriginCloseReport
	for _, d := range disks {
		s, err := survey.Seal(r.w.authority, a.Promise, d)
		if err != nil || s.Disk.Unread != "" {
			t.Fatal(err, s.Disk.Unread)
		}
		reports, said = append(reports, s), append(said, s.Records...)
	}
	if a.Equivalents, err = survey.LostSequencer(a, []record.Launch{gone}, said); err == nil {
		in.Survey, err = survey.InputOf(a, reports)
	}
	if err == nil {
		in.Grants, err = nextview.FromDisks(disks)
	}
	if err != nil {
		t.Fatal(err)
	}
	return in
}

// The same through the steps S1 to S5 of two real nodes, over their disks and a power cut.
func TestReviewRC2TheStepsOverReturnsAboveAFloor(t *testing.T) {
	for _, k := range []int64{2, 4, 6, 8, 100} {
		r := rc2Returns(t, 93100+uint64(k), k, 10, 3, false)
		var nodes [2]*reported
		for i, role := range []int{roleB, roleC} {
			disk, err := vfs.NewSimulator(vfs.Config{Seed: uint64(k), DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
			if err != nil {
				t.Fatal(err)
			}
			nodes[i] = newReported(t, r.w.authority, disk, r.w.nodes[role].launch)
			j := r.own(role)
			nodes[i].holds(j.Stream, j.Frames)
		}
		b, c := nodes[0], nodes[1]
		c.starts = slices.Clone(r.launches)
		p := pairOfNodes(t, b, c)
		a := r.own(roleA)
		at := p.nodes[c.starts[0].Node]
		at.current = r.own(roleC).Stream.Journal
		err := at.endWork(t.Context())
		if err == nil {
			err = at.storeFrames(t.Context(), a.Stream, a.Frames)
		}
		if err == nil {
			_, err = p.exchange(b, c)
		}
		if err != nil {
			t.Fatalf("message %d: %v", k, err)
		}
		p.givesUpA(r.w.authority)
		agreed, err := p.agrees(b, c)
		if err != nil {
			t.Fatalf("message %d: %v", k, err)
		}
		w := &lastWorld{claimWorld: &claimWorld{clientWorld: r.w.mountWorld()}}
		c.crash()
		ofB, in := w.view(p.nodes[b.starts[0].Node], p.promise, agreed)
		ofC, _ := w.view(c.launchAgain(), p.promise, agreed)
		if ofB.Digest() != ofC.Digest() {
			t.Fatalf("message %d: two views", k)
		}
		r.checks(fmt.Sprintf("message %d", k), ofB, in)
	}
}

// A dies while C comes back: C's journal ends at any place behind its first report above a floor, and nobody has the seal of A.
func TestReviewRC2AIsLostInsideAReturnAboveAFloor(t *testing.T) {
	cuts := 0
	for k := int64(1); k <= 10; k++ {
		r := rc2Returns(t, 93200+uint64(k), k, 10, 2, false)
		b, c := r.own(roleB), r.own(roleC)
		first := slices.IndexFunc(r.whole, func(f recovery.Frame) bool { return f.Ref.Kind == record.NormalLifetimeReportKind })
		ofB := r.w.nodes[roleB].launch
		for n := first; n <= len(r.whole); n++ {
			cut := survey.Journal{Stream: c.Stream, Frames: c.Frames[:n]}
			atC := survey.Disk{Reporter: r.launches[len(r.launches)-1], Lifetimes: r.launches, LostRAM: true, Journals: []survey.Journal{cut}}
			atB := survey.Disk{Reporter: ofB, Lifetimes: []record.Launch{ofB}, Journals: []survey.Journal{b}}
			in := r.lost(t, []survey.Disk{atB, atC})
			what := fmt.Sprintf("message %d, %d of %d frames", k, n, len(r.whole))
			if d := selection.Select(in.Survey); !d.Ready() {
				t.Errorf("%s: no cut: %+v", what, d.Blocks)
				continue
			}
			r.checks(what, built(t, in), in)
			cuts++
		}
	}
	if cuts < 20 {
		t.Fatal(cuts)
	}
}
