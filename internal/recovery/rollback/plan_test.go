package rollback

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// takenOver is an authority behind that of the set.
func (w *world) takenOver(epoch uint64) record.NormalAuthority {
	a := w.set
	a.Volumes = slices.Clone(a.Volumes)
	a.Volumes[0].Epoch, a.Volumes[0].Configuration = epoch, id(byte(100+epoch))
	a.Sequencer, a.OwnerPartner = record.Launch{Node: id(3), Incarnation: id(32)}, record.Launch{Node: id(4), Incarnation: id(33)}
	a.FenceLineage = []record.Hash{hashOf(w.t, w.set)}
	return a
}

// restated: the check of the set saw the same statements.
func restated(in *PlanInput) {
	in.Checked.Statements = nil
	for _, s := range in.Statements {
		h, _ := s.Whole()
		in.Checked.Statements = append(in.Checked.Statements, h)
	}
}

// Each thing that would leave a directory, an authority or a write unnamed is refused, and nothing has changed anywhere.
func TestWhatNoPlanIsMadeOf(t *testing.T) {
	for name, c := range map[string]struct {
		change func(w *world, in *PlanInput)
		says   string
		want   error
	}{
		"a check of the content alone":   {func(_ *world, in *PlanInput) { in.Checked.Whole = false }, "content alone", fsapi.Unsupported},
		"another view":                   {func(w *world, in *PlanInput) { in.View = newOtherView(w.t, w) }, "not the one that the check wrote", fsapi.Stale},
		"a set of another cluster":       {func(_ *world, in *PlanInput) { in.Checked.Cluster = id(9) }, "cluster", fsapi.Stale},
		"a missing statement":            {func(_ *world, in *PlanInput) { in.Statements = in.Statements[:2]; restated(in) }, "0 statements of node", fsapi.NotFound},
		"a statement that the check had": {func(_ *world, in *PlanInput) { in.Statements[2].Epoch++ }, "other statements", fsapi.Stale},
		"a statement twice":              {func(_ *world, in *PlanInput) { in.Statements = append(in.Statements, in.Statements[0]) }, "twice", fsapi.Invalid},
		"two states of a directory": {func(_ *world, in *PlanInput) {
			s := in.Statements[0]
			s.Epoch++
			in.Statements = append(in.Statements, s)
		}, "two states of one directory", fsapi.Invalid},
		"a statement of another node":     {func(_ *world, in *PlanInput) { in.Statements[2].Node = id(9) }, "not of this volume", fsapi.Stale},
		"a statement of another cluster":  {func(_ *world, in *PlanInput) { in.Statements[2].Cluster = id(9) }, "not of this volume", fsapi.Stale},
		"a statement without a launch":    {func(_ *world, in *PlanInput) { in.Statements[2].Launches = nil }, "no launch", fsapi.Invalid},
		"an emergency at a node":          {func(_ *world, in *PlanInput) { in.Statements[2].Emergency = true; restated(in) }, "emergency", fsapi.Unsupported},
		"a second volume in the journals": {func(_ *world, in *PlanInput) { in.Statements[2].Streams[0].Stream.Volume = id(9); restated(in) }, "one volume", fsapi.Unsupported},
		"transactions": {func(_ *world, in *PlanInput) {
			in.Statements[2].Streams[0].Last.Kind = record.TxnSessionKind
			restated(in)
		}, "transactions", fsapi.Unsupported},
		"a launch of the active pair": {func(_ *world, in *PlanInput) { in.Statements[1].Launches = []record.UUID{id(39)}; restated(in) }, "launch " + id(32).String(), fsapi.NotFound},
		"a launch in a journal": {func(_ *world, in *PlanInput) {
			in.Statements[2].Streams[0].Last.Creator.Incarnation = id(39)
			restated(in)
		}, "launch " + id(39).String(), fsapi.NotFound},
		"an authority of another closure": {func(w *world, in *PlanInput) {
			a := w.takenOver(2)
			a.Closure = id(9)
			in.Statements[2].Authorities = [][]byte{bytesOf(w.t, a)}
			restated(in)
		}, "not of the closure", fsapi.Unsupported},
		"a damaged authority":               {func(_ *world, in *PlanInput) { in.Statements[2].Authorities = [][]byte{{1, 2}}; restated(in) }, "", nil},
		"a formation that no authority has": {func(_ *world, in *PlanInput) { in.Statements[2].Committed = []record.Hash{{7}}; restated(in) }, "no statement has", fsapi.Stale},
		"a formation that nobody knows of": {func(w *world, in *PlanInput) {
			a := w.takenOver(2)
			in.Statements[2].Authorities = [][]byte{bytesOf(w.t, a)}
			in.Statements[2].Committed = []record.Hash{hashOf(w.t, a)}
			restated(in)
		}, "may have served", fsapi.Stale},
		"a served authority that is not there": {func(_ *world, in *PlanInput) { in.Served = []record.Hash{{7}} }, "you say has served", fsapi.NotFound},
		"a mark that is not named":             {func(_ *world, in *PlanInput) { in.Statements[1].Shut = []record.UUID{id(61)}; restated(in) }, "rollback " + id(61).String(), fsapi.Stale},
		"a name that nobody knows":             {func(_ *world, in *PlanInput) { in.Supersedes = []record.UUID{id(61)} }, "neither etcd nor a statement", fsapi.NotFound},
		"a mark without the new directories": {func(_ *world, in *PlanInput) {
			in.Statements[1].Shut = []record.UUID{id(61)}
			in.Supersedes = in.Statements[1].Shut
			restated(in)
		}, "1 statements of node", fsapi.NotFound},
		"the generation of the set": {func(_ *world, in *PlanInput) { in.New.Generation = id(6) }, "", coord.ErrGenerationUsed},
		"a generation in a promise store": {func(_ *world, in *PlanInput) {
			in.Statements[2].Generations = append(in.Statements[2].Generations, id(50))
			restated(in)
		}, "", coord.ErrGenerationUsed},
		"no generation":                    {func(_ *world, in *PlanInput) { in.New.Generation = record.UUID{} }, "no recovery generation", fsapi.Invalid},
		"another registry revision":        {func(_ *world, in *PlanInput) { in.New.RegistryRevision = 2 }, "registry revision", fsapi.Stale},
		"new daemons of another volume":    {func(_ *world, in *PlanInput) { in.New.Volume = id(9) }, "volume " + id(9).String(), fsapi.Stale},
		"new daemons without the key":      {func(_ *world, in *PlanInput) { in.New.Restored = false }, "all_origin_restored", fsapi.Unsupported},
		"new daemons with another setting": {func(_ *world, in *PlanInput) { in.New.NamelessEnd = false }, "all_origin_nameless_end", fsapi.Stale},
		"new daemons for a smaller volume": {func(_ *world, in *PlanInput) { in.New.Bytes = -1 }, "bytes", fsapi.NoSpace},
		"two new daemons on a node":        {func(_ *world, in *PlanInput) { in.New.Launches[2].Node = id(3) }, "one on each node", fsapi.Invalid},
		"a new daemon in an old directory": {func(_ *world, in *PlanInput) { in.New.Launches[2].Incarnation = id(33) }, "in an old directory", fsapi.Stale},
		"no epoch is left":                 {func(_ *world, in *PlanInput) { in.Statements[2].Epoch = math.MaxUint64; restated(in) }, "used up", fsapi.Unsupported},
		"too many authorities": {func(w *world, in *PlanInput) {
			for e := uint64(2); e < coord.MaxRolledBack+2; e++ {
				in.Statements[2].Authorities = append(in.Statements[2].Authorities, bytesOf(w.t, w.takenOver(e)))
			}
			restated(in)
		}, fmt.Sprintf("at most %d", coord.MaxRolledBack), fsapi.Unsupported},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			before := must[coord.Snapshot](t)(w.etcd.GetPolicy(t.Context())).Revision
			for i := range w.in.Statements { // the world keeps its own
				s := &w.in.Statements[i]
				s.Streams = slices.Clone(s.Streams)
				last := *s.Streams[0].Last
				s.Streams[0].Last = &last
			}
			c.change(w, &w.in)
			_, err := MakePlan(t.Context(), w.etcd, w.in)
			if !errors.Is(err, ErrNoPlan) || c.want != nil && !errors.Is(err, c.want) || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("%v; want %v with %q", err, c.want, c.says)
			}
			if must[coord.Snapshot](t)(w.etcd.GetPolicy(t.Context())).Revision != before {
				t.Fatal("it wrote to etcd")
			}
		})
	}
}

// The epoch and the serial of the new authority are above all that any node or etcd knows, a stored successor that never served ends too, and what
// the operator gives up on purpose has to be named.
func TestWhatAPlanCovers(t *testing.T) {
	w := newWorld(t)
	stored := w.takenOver(6)
	w.old[2].statement.Authorities = append(w.old[2].statement.Authorities, bytesOf(t, stored))
	w.old[2].statement.Committed = append(w.old[2].statement.Committed, hashOf(t, stored))
	w.old[1].statement.Epoch, w.old[1].statement.Serial = 9, 4
	in := w.input(id(60))
	if _, err := MakePlan(t.Context(), w.etcd, in); err == nil {
		t.Fatal("a formation that etcd does not know was given up without a word")
	}
	in.Served = []record.Hash{hashOf(t, stored)}
	a := w.approved(in)
	b := must[*bound](t)(bind(a.Plan, a.Terms, a.View))
	if b.Terms.Epoch != 10 || b.plan.ObservedMaxSerial != 4 || len(b.ends) != 2 || !slices.Contains(b.ends, hashOf(t, stored)) || len(b.Directories) != 3 {
		t.Fatalf("%+v", b.Agreed)
	}
	if want := []record.LossSuffix{{Stream: w.old[0].statement.Streams[0].Stream, After: 20}}; !slices.Equal(b.plan.Suffixes, want) {
		t.Fatalf("left out: %+v", b.plan.Suffixes)
	}
	s := must[Summary](t)(Summarize(a.Planned))
	if s.Slots != 12-cutSlot || s.Cut != cutSlot || !strings.HasPrefix(s.Confirm, "restore-baseline "+id(90).String()+" ") || !strings.HasSuffix(s.Confirm, s.PlanSHA256[:16]) {
		t.Fatalf("%+v", s)
	}
	if _, err := w.ends(a, nil); err != nil {
		t.Fatal(err)
	}
	w.over(a)
}

// etcd names an authority that no statement has: a node was down when a takeover happened, or a directory is missing.
func TestTheActiveAuthorityHasToBeStated(t *testing.T) {
	w := newWorld(t)
	w.in = w.input(id(60))
	first := w.approved(w.in)
	if _, err := w.ends(first, nil); err != nil { // etcd has now another one
		t.Fatal(err)
	}
	w.daemon(id(51), 44)
	in := w.input(id(62), id(60))
	_, err := MakePlan(t.Context(), w.etcd, in)
	wants(t, "without the directories of the volume that runs", err, fsapi.Stale)
}

func TestAnApprovalIsTyped(t *testing.T) {
	w := newWorld(t)
	p := must[Planned](t)(MakePlan(t.Context(), w.etcd, w.in))
	s := must[Summary](t)(Summarize(p))
	for _, confirm := range []string{"", "yes", s.Confirm[:len(s.Confirm)-1], strings.Replace(s.Confirm, "restore-baseline", "accept-loss", 1)} {
		if _, err := Approve(p, confirm, admin.Peer{UID: 1}, [32]byte{1}); err == nil {
			t.Errorf("%q was enough", confirm)
		}
	}
	dir := filepath.Join(t.TempDir(), "plan")
	if err := p.Save(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	if got := must[Planned](t)(LoadPlanned(dir)); string(got.Plan) != string(p.Plan) || string(got.Terms) != string(p.Terms) || string(got.Evidence) != string(p.Evidence) {
		t.Fatal("it reads back as another plan")
	}
	if err := p.Save(t.Context(), dir); err == nil {
		t.Fatal("a plan was written over")
	}
	p.Terms = append([]byte(nil), p.Terms...)
	p.Terms[40] ^= 1
	if _, err := Summarize(p); err == nil {
		t.Fatal("a plan with other terms has a summary")
	}
}

// Damage anywhere in the log stops the rollback: nothing is repaired and nothing left out.
func TestADamagedLogIsRefused(t *testing.T) {
	damage := map[string]func(name string) error{
		"gone":  os.Remove,
		"cut":   func(name string) error { return os.Truncate(name, 60) },
		"empty": func(name string) error { return os.Truncate(name, 0) },
		"changed": func(name string) error {
			raw, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			raw[len(raw)/2] ^= 1
			return os.WriteFile(name, raw, 0o600)
		},
		"another one": func(name string) error {
			raw, err := os.ReadFile(filepath.Join(filepath.Dir(name), entryName(1)))
			if err != nil {
				return err
			}
			return os.WriteFile(name, raw, 0o600)
		},
	}
	for name, do := range damage {
		w := newWorld(t)
		a := w.approved(w.in)
		w.stopsAt(a, string(StepRecord))
		if err := do(filepath.Join(w.dir, entryName(3))); err != nil {
			t.Fatal(err)
		}
		_, err := w.goes(a, nil)
		wants(t, name, err, ErrLog)
	}
	w := newWorld(t) // the end alone can be lost without a sign. The steps are made again
	a := w.approved(w.in)
	w.stopsAt(a, string(StepRecord))
	for n := 40; n > 3; n-- {
		_ = os.Remove(filepath.Join(w.dir, entryName(n)))
	}
	if _, err := w.ends(a, nil); err != nil {
		t.Fatal(err)
	}
	w.over(a)
}
