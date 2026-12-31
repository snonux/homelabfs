package normalnode

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/nextview/nextviewtest"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
)

// newInstall is an empty directory of a new node, and the orders of a rollback for it.
type newInstall struct {
	*besideFiles
	view *nextview.View
	next record.NormalAuthority
	hash record.Hash
	self record.Launch
	all  map[rollback.Step]rollback.Order
}

func startInstall(t *testing.T) *newInstall {
	t.Helper()
	b := newBeside(t)
	if err := os.Remove(b.name); err != nil {
		t.Fatal(err)
	}
	b.disk = newCutDisk(t, filepath.Dir(b.name))
	old := b.old
	old.ManifestSHA256 = record.SettingsManifest(true)
	x := &newInstall{besideFiles: b, view: nextviewtest.View(t, old, 7), all: map[rollback.Step]rollback.Order{}}
	terms := rollback.Terms{Transition: id(201), Generation: id(202), RegistryRevision: old.RegistryRevision, Epoch: old.Volumes[0].Epoch + 1, View: x.view.Digest()}
	for i, n := range old.Admitted {
		terms.Launches[i] = record.Launch{Node: n, Incarnation: id(210 + byte(i))}
	}
	x.self = terms.Launches[slices.Index(old.Admitted, id(2))]
	plan, err := record.Hash{0x50}, error(nil)
	if x.next, err = terms.Authority(x.view, []record.NormalAuthority{old}, plan); err != nil {
		t.Fatal(err)
	}
	x.hash = ptHash(t, x.next)
	v, a := x.next.Volumes[0], x.next.Sequencer
	stream := record.OriginStream{Cluster: old.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: a.Node, Journal: rollback.JournalOf(a)}
	_, cut := x.view.Through()
	was := cut.Certificate.Stream
	open, errOpen := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 1, Operation: id(220), Creator: a, Payload: record.OriginOpen{Segment: id(221), MaximumBytes: 64 << 20}})
	loss, errLoss := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: 2, Operation: id(222), Creator: a, Payload: record.NormalLossRecovery{
		Transition: terms.Transition, Closure: old.Closure, NewGeneration: terms.Generation, Predecessors: []record.Hash{ptHash(t, old)}, Cuts: []record.NormalCut{{Volume: v.Volume, Selected: *cut}},
		Excluded: []record.LossSuffix{{Stream: was, After: 9}}, UnknownOutcomes: 1, Namespace: record.NormalNamespace{Registry: old.Registry, Generation: terms.Generation, Serial: 1},
		Preserved: []record.PreservedCopy{{Holder: old.Sequencer, Stream: was, Manifest: record.Hash{1}}}, Exclusions: []record.Hash{{2}},
		Evidence: record.Hash{3}, Plan: plan, Approval: record.Hash{4}, Reservation: record.Hash{5}}})
	before, errOld := record.EncodeNormalAuthority(old)
	next, errNext := record.EncodeNormalAuthority(x.next)
	if err := errors.Join(errOpen, errLoss, errOld, errNext); err != nil {
		t.Fatal(err)
	}
	start, err := rollback.Start{Open: open, Loss: loss, Predecessors: [][]byte{before}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []rollback.Step{rollback.StepView, rollback.StepRecord, rollback.StepAuthority} {
		x.all[step] = rollback.Order{Step: step, Transition: terms.Transition, Node: x.self.Node, Incarnation: x.self.Incarnation, Plan: plan, Authority: next, Start: start, View: terms.View}
	}
	return x
}

// ends does all three steps, as at A and B, or the last one alone, as at C.
func (x *newInstall) ends(alone bool) error {
	steps := []rollback.Step{rollback.StepView, rollback.StepRecord, rollback.StepAuthority}
	if alone {
		steps = steps[2:]
	}
	for _, step := range steps {
		if _, err := x.process().InstallRestored(x.all[step], x.self, x.view); err != nil {
			return err
		}
	}
	return nil
}

// whole: the daemon can begin with what is there.
func (x *newInstall) whole() {
	x.t.Helper()
	s := x.process()
	base, err := s.base(x.hash)
	if err != nil || base == nil {
		x.t.Fatalf("no base: %v", err)
	}
	start, err := s.start(x.hash)
	if err != nil {
		x.t.Fatal(err)
	}
	if _, err := start.Verify(x.next, base); err != nil {
		x.t.Fatal(err)
	}
	if got := x.entries(); len(got) != 3 {
		x.t.Fatalf("%v", got)
	}
}

func TestRestoredInstall(t *testing.T) {
	for _, alone := range []bool{false, true} {
		x := startInstall(t)
		for range 2 {
			if err := x.ends(alone); err != nil {
				t.Fatal(err)
			}
			x.whole()
		}
		if a, ok, err := LoadAuthorityFile(x.name); err != nil || !ok || ptHash(t, a) != x.hash {
			t.Fatalf("%v, %v", ok, err)
		}
	}
}

// The process or the machine ends before or behind each sync and each rename. An authority file is never there without the other two, and the
// same orders again finish it.
func TestRestoredInstallIsCut(t *testing.T) {
	for _, alone := range []bool{false, true} {
		for _, names := range []bool{false, true} {
			for at := 1; ; at++ {
				x := startInstall(t)
				done, err := x.disk.until(at, func() error { return x.ends(alone) })
				if err != nil {
					t.Fatal(err)
				}
				if done {
					if at < 20 {
						t.Fatalf("only %d steps", at)
					}
					break
				}
				x.disk.powerCut(names)
				if _, err := os.Lstat(x.name); err == nil {
					for _, other := range []string{x.process().BasePath(x.hash), x.process().StartPath(x.hash)} {
						if _, err := os.Lstat(other); err != nil {
							t.Fatalf("cut at %d: an authority without %s", at, other)
						}
					}
				}
				if err := x.ends(alone); err != nil {
					t.Fatalf("cut at %d: %v", at, err)
				}
				x.whole()
			}
		}
	}
}

func TestRestoredInstallRefuses(t *testing.T) {
	type c struct {
		change func(x *newInstall, o *rollback.Order)
		step   rollback.Step
		want   error
	}
	other := func(x *newInstall) record.NormalAuthority { return nextPair(x.old, 2) }
	for name, c := range map[string]c{
		"another launch":             {func(_ *newInstall, o *rollback.Order) { o.Incarnation = id(99) }, rollback.StepAuthority, fsapi.Stale},
		"another node":               {func(_ *newInstall, o *rollback.Order) { o.Node = id(1) }, rollback.StepAuthority, fsapi.Stale},
		"an order for an old one":    {func(_ *newInstall, o *rollback.Order) { o.Step = rollback.StepShut }, rollback.StepShut, fsapi.Invalid},
		"no authority of a rollback": {func(x *newInstall, o *rollback.Order) { o.Authority, _ = record.EncodeNormalAuthority(x.old) }, rollback.StepAuthority, fsapi.Invalid},
		"another approved view":      {func(_ *newInstall, o *rollback.Order) { o.View[0] ^= 1 }, rollback.StepView, fsapi.Stale},
		"another view":               {func(x *newInstall, _ *rollback.Order) { x.view = nextviewtest.View(x.t, x.view.Old(), 8) }, rollback.StepView, fsapi.Stale},
		"no view":                    {func(x *newInstall, _ *rollback.Order) { x.view = nil }, rollback.StepView, fsapi.Invalid},
		"no view for C":              {func(x *newInstall, _ *rollback.Order) { x.view = nil }, rollback.StepAuthority, ErrNoBase},
		"a damaged record":           {func(_ *newInstall, o *rollback.Order) { o.Start = o.Start[:len(o.Start)-1] }, rollback.StepAuthority, rollback.ErrStart},
		"a record of another plan":   {func(_ *newInstall, o *rollback.Order) { o.Plan[0] ^= 1 }, rollback.StepAuthority, fsapi.Stale},
		"another authority there": {func(x *newInstall, _ *rollback.Order) {
			raw, _ := record.EncodeNormalAuthority(x.old)
			writeRaw(x.t, x.name, string(raw), 0o600)
		}, rollback.StepView, ErrOtherRestored},
		"a stored successor there": {func(x *newInstall, _ *rollback.Order) { writeRaw(x.t, x.path(other(x)), "x", 0o600) }, rollback.StepView, ErrOtherRestored},
		"another base there":       {func(x *newInstall, _ *rollback.Order) { writeRaw(x.t, x.process().BasePath(x.hash), "x", 0o600) }, rollback.StepView, ErrOtherRestored},
		"another record there":     {func(x *newInstall, _ *rollback.Order) { writeRaw(x.t, x.process().StartPath(x.hash), "x", 0o600) }, rollback.StepAuthority, ErrOtherRestored},
	} {
		t.Run(name, func(t *testing.T) {
			x := startInstall(t)
			o := x.all[c.step]
			if o.Step == "" {
				o = x.all[rollback.StepView]
			}
			c.change(x, &o)
			before := readAll(t, filepath.Dir(x.name))
			if _, err := x.process().InstallRestored(o, x.self, x.view); !errors.Is(err, c.want) {
				t.Fatalf("%v, want %v", err, c.want)
			}
			after := readAll(t, filepath.Dir(x.name))
			maps.DeleteFunc(after, func(n, _ string) bool { return strings.Contains(n, baseInfix) && before[n] == "" }) // the last step puts the view first
			if !maps.Equal(before, after) {
				t.Fatalf("it changed %v to %v", slices.Collect(maps.Keys(before)), slices.Collect(maps.Keys(after)))
			}
		})
	}
	x := startInstall(t)
	x.disk.fail = errors.New("no sync")
	if err := x.ends(false); !errors.Is(err, ErrSuccessorUnsynced) {
		t.Fatalf("without a sync: %v", err)
	}
}

func readAll(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]string{}
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		all[e.Name()] = string(raw)
	}
	return all
}
