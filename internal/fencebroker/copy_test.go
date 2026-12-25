package fencebroker_test

import (
	"bytes"
	"errors"
	"maps"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
)

// lifeline counts the durable writes of store and copy together and ends the
// broker process at one of them, before it or after it landed.
type lifeline struct {
	left  int // <0 never
	after bool
	puts  int
}

type mortal struct {
	fencebroker.Store
	*lifeline
}

func (m mortal) Put(name string, data []byte) error {
	if m.left == 0 {
		if m.after {
			return errors.Join(errKilled, m.Store.Put(name, data))
		}
		return errKilled
	}
	m.left--
	m.puts++
	return m.Store.Put(name, data)
}

// twin is a broker over a store and its external copy.
type twin struct {
	*fencebroker.StoreRig
	t           *testing.T
	b           *fencebroker.Broker
	store, copy fencebroker.Store
	reopen      func()
	fresh       byte // the launch that is granted: another one after each error
}

func newTwin(t *testing.T, onDisk bool) *twin {
	t.Helper()
	w := &twin{StoreRig: fencebroker.NewStoreRig(t), t: t, reopen: func() {}}
	if !onDisk {
		allow := map[string][]byte{fencebroker.AllowlistPath: w.Allowlist()}
		w.store, w.copy = memStore(t, allow), memStore(t, allow)
		return w
	}
	dirs := []string{newFileStore(t, w.Allowlist()), newFileStore(t, w.Allowlist())}
	open := make([]*filestore.Store, 2)
	w.reopen = func() {
		for i, dir := range dirs {
			if open[i] != nil {
				if err := open[i].Close(); err != nil {
					t.Fatal(err)
				}
			}
			open[i] = openStore(t, dir)
		}
		w.store, w.copy = open[0], open[1]
	}
	w.reopen()
	return w
}

// start is a broker process start that ends at life.
func (w *twin) start(life *lifeline) {
	w.t.Helper()
	w.reopen()
	both, err := fencebroker.WithCopy(mortal{w.store, life}, mortal{w.copy, life})
	if err != nil {
		w.t.Fatal(err)
	}
	w.b = w.Start(both)
}

func (w *twin) reader() fencebroker.Reader {
	w.t.Helper()
	r, err := fencebroker.ReadWithCopy(w.store, w.copy)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func get(t *testing.T, s fencebroker.Reader, name string) []byte {
	t.Helper()
	b, err := s.Get(name)
	if err != nil && !errors.Is(err, fencebroker.ErrNotFound) {
		t.Fatal(err)
	}
	return b
}

func put(t *testing.T, s fencebroker.Store, name string, b []byte) {
	t.Helper()
	if err := s.Put(name, b); err != nil {
		t.Fatal(err)
	}
}

func (w *twin) differ() bool {
	g := fencebroker.TombstonePath(w.VM(0))
	return !bytes.Equal(get(w.t, w.store, g), get(w.t, w.copy, g))
}

// refusesAll proves that no question about the first VM gets a yes, for a
// reason of the wanted kind, and that no stop is sent.
func (w *twin) refusesAll(want error) {
	w.t.Helper()
	stops := w.Stops()
	for name, raw := range map[string][]byte{"first": w.Request(), "new": w.RequestOn(0, w.Fresh(2), 0x77)} {
		if res, err := w.b.Submit(w.t.Context(), raw); !errors.Is(err, want) || res.Outcome != 0 {
			w.t.Errorf("Submit %s: %v, %v", name, res.Outcome, err)
		}
	}
	if err := w.b.CheckLaunch(w.VM(0), w.Old(0)); !errors.Is(err, want) {
		w.t.Errorf("CheckLaunch(old): %v", err)
	}
	for n := range byte(3) {
		if err := w.b.CheckLaunch(w.VM(0), w.Fresh(n)); !errors.Is(err, want) {
			w.t.Errorf("CheckLaunch(fresh %d): %v", n, err)
		}
	}
	if err := w.Authorize(w.Fresh(2)); !errors.Is(err, want) {
		w.t.Errorf("Authorize: %v", err)
	}
	if _, err := fencebroker.ReadGuard(w.reader(), w.VM(0), w.Old(0)); !errors.Is(err, want) {
		w.t.Errorf("ReadGuard: %v", err)
	}
	if w.Stops() != stops {
		w.t.Errorf("%d further stops", w.Stops()-stops)
	}
}

// The broker is killed at every durable write to the store and to the copy,
// before and after it lands. Between the two writes of a tombstone the next
// broker refuses everything for that VM until the copy is finished by hand;
// from every other point the repeated call completes, a grant for a launch with new identities. The fake host itself
// fails a stop that arrives before both tombstones are durable.
func TestKillAtEveryWriteOfStoreAndCopy(t *testing.T) {
	calls := []func(*twin) error{
		func(w *twin) error { return completed(w.b.Submit(w.Context(), w.Request())) },
		func(w *twin) error {
			err := w.Authorize(w.Fresh(w.fresh))
			if errors.Is(err, fencebroker.ErrConflict) { // killed in it before
				w.fresh++
				err = w.Authorize(w.Fresh(w.fresh))
			}
			return err
		},
		func(w *twin) error { return completed(w.b.Submit(w.Context(), w.RequestOn(0, w.Fresh(w.fresh), 0x5b))) },
	}
	for name, onDisk := range map[string]bool{"memory": false, "files": true} {
		t.Run(name, func(t *testing.T) {
			clean := &lifeline{left: -1}
			w := newTwin(t, onDisk)
			w.start(clean)
			for i, c := range calls {
				w.Host(false, 0)
				if err := c(w); err != nil {
					t.Fatalf("clean call %d: %v", i, err)
				}
			}
			between := 0
			for kill := range clean.puts {
				for _, after := range []bool{false, true} {
					if killAndRepeat(t, onDisk, calls, kill, after) {
						between++
					}
				}
			}
			// Three tombstones, each with a kill after the first write landed
			// and one before the second.
			if between != 6 {
				t.Errorf("%d of %d kills fell between store and copy, want 6", between, 2*clean.puts)
			}
		})
	}
}

func completed(res fencebroker.Result, err error) error {
	if err == nil && res.Outcome != fencebroker.Completed {
		return errors.New("outcome " + res.Outcome.String())
	}
	return err
}

func killAndRepeat(t *testing.T, onDisk bool, calls []func(*twin) error, kill int, after bool) (between bool) {
	t.Helper()
	w := newTwin(t, onDisk)
	w.start(&lifeline{left: kill, after: after})
	i := 0
	for ; ; i++ {
		w.Host(false, 0)
		if err := calls[i](w); errors.Is(err, errKilled) {
			break
		} else if err != nil {
			t.Fatalf("kill %d: call %d: %v", kill, i, err)
		}
	}
	w.start(&lifeline{left: -1})
	if between = w.differ(); between {
		w.refusesAll(fencebroker.ErrIncident)
		if err := fencebroker.InspectCopy(w.store, w.copy, w.VM(0)); !errors.Is(err, fencebroker.ErrInterrupted) {
			t.Errorf("kill %d after=%v: inspection: %v", kill, after, err)
		}
		g := fencebroker.TombstonePath(w.VM(0))
		put(t, w.copy, g, get(t, w.store, g)) // the operator's repair
		w.start(&lifeline{left: -1})
	}
	for ; i < len(calls); i++ {
		if err := calls[i](w); err != nil {
			t.Fatalf("kill %d after=%v: call %d repeated: %v", kill, after, i, err)
		}
		w.Host(false, 0)
	}
	if err := fencebroker.InspectCopy(w.store, w.copy, w.VM(0)); err != nil {
		t.Errorf("kill %d after=%v: at the end: %v", kill, after, err)
	}
	for _, l := range []byte{0, 1} {
		if err := w.b.CheckLaunch(w.VM(0), w.Fresh(l)); !errors.Is(err, fencebroker.ErrInhibited) {
			t.Errorf("kill %d after=%v: fresh %d may start: %v", kill, after, l, err)
		}
	}
	return between
}

// A copy that is missing, older, newer or different, or the store likewise,
// refuses everything about that VM and nothing about a VM never fenced.
func TestDifferingCopyIsAnIncident(t *testing.T) {
	g := fencebroker.TombstonePath(fencebroker.NewStoreRig(t).VM(0))
	// history returns the tombstones of one stop and one grant.
	history := func(w *twin, grant byte) (first, second []byte) {
		w.start(&lifeline{left: -1})
		if err := completed(w.b.Submit(t.Context(), w.Request())); err != nil {
			t.Fatal(err)
		}
		first = get(t, w.store, g)
		if err := w.Authorize(w.Fresh(grant)); err != nil {
			t.Fatal(err)
		}
		return first, get(t, w.store, g)
	}
	otherFirst, otherSecond := history(newTwin(t, false), 1)
	for name, change := range map[string]func(w *twin, first []byte){
		"copy missing":            func(w *twin, _ []byte) { w.copy.(*fencebroker.MemStore).Delete(g) },
		"copy older":              func(w *twin, first []byte) { put(t, w.copy, g, first) },
		"copy differs":            func(w *twin, _ []byte) { put(t, w.copy, g, otherSecond) },
		"copy corrupt":            func(w *twin, _ []byte) { put(t, w.copy, g, []byte("x")) },
		"copy empty":              func(w *twin, _ []byte) { put(t, w.copy, g, nil) },
		"store older, copy newer": func(w *twin, first []byte) { put(t, w.store, g, first) },
		"store missing":           func(w *twin, _ []byte) { w.store.(*fencebroker.MemStore).Delete(g) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newTwin(t, false)
			w.t = t
			first, _ := history(w, 0)
			if !bytes.Equal(first, otherFirst) {
				t.Fatal("histories differ too early")
			}
			change(w, first)
			w.start(&lifeline{left: -1})
			w.refusesAll(fencebroker.ErrIncident)
			err := fencebroker.InspectCopy(w.store, w.copy, w.VM(0))
			if err == nil || errors.Is(err, fencebroker.ErrInterrupted) {
				t.Errorf("inspection: %v", err)
			}
			if err := w.b.CheckLaunch(w.VM(1), w.Old(1)); err != nil {
				t.Errorf("VM never fenced: %v", err)
			}
			if _, err := w.reader().List("guard/"); strings.Contains(name, "missing") != errors.Is(err, fencebroker.ErrIncident) {
				t.Errorf("list: %v", err)
			}
		})
	}
}

// The store as a whole is put back to every earlier state while the copy
// keeps its tombstones. Its records agree with each other, so only the copy
// can notice. If a tombstone of the VM changed since, everything about the VM
// is refused; if none did, no launch, guard or attestation is allowed that was
// not allowed before.
func TestWholeStoreRollbackPermitsNoLaunch(t *testing.T) {
	states, results := record(t)
	qs := questions(results)
	noticed := 0
	var earlier []snapshot
	for _, now := range states {
		if strings.Contains(now.name, "killed") {
			continue
		}
		earlier = append(earlier, now)
		if !strings.HasSuffix(now.name, " answered") {
			continue
		}
		copied := maps.Clone(now.files)
		maps.DeleteFunc(copied, func(n string, _ []byte) bool {
			return n != fencebroker.AllowlistPath && !strings.HasPrefix(n, "guard/")
		})
		open := func(t *testing.T, files map[string][]byte) fencebroker.Store {
			s, err := fencebroker.WithCopy(overlayStore(t, files), overlayStore(t, copied))
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
		base := ask(t, open, now.files, now.at, qs)
		for _, back := range earlier {
			for i, got := range ask(t, open, back.files, now.at, qs) {
				vm := byte(0)
				if strings.Contains(qs[i].name, "other") || strings.HasSuffix(qs[i].name, "D") {
					vm = 1
				}
				g := fencebroker.TombstonePath(fencebroker.NewStoreRig(t).VM(vm))
				if !bytes.Equal(back.files[g], now.files[g]) {
					noticed++
					if got.rank != 0 || got.stops != 0 {
						t.Errorf("%s back to %s: %s = %+v", now.name, back.name, qs[i].name, got)
					}
				} else if qs[i].reads && got.rank > base[i].rank {
					t.Errorf("%s back to %s, same tombstone: %s = %+v, before %+v", now.name, back.name, qs[i].name, got, base[i])
				}
			}
		}
	}
	if noticed < 1000 {
		t.Errorf("only %d questions after a changed tombstone", noticed)
	}
}

// blind is a copy that stops answering.
type blind struct {
	fencebroker.Store
	gone *bool
}

func (b blind) Get(name string) ([]byte, error) {
	if *b.gone {
		return nil, errors.New("copy: input/output error")
	}
	return b.Store.Get(name)
}

type trigger struct {
	fencebroker.Store
	on func(name string)
}

func (g trigger) Put(name string, data []byte) error {
	err := g.Store.Put(name, data)
	g.on(name)
	return err
}

// A copy that becomes unreadable before the stop prevents the stop. That is
// no incident: the operation resumes once the copy is back.
func TestUnreadableCopyPreventsTheStop(t *testing.T) {
	w := newTwin(t, false)
	gone, states := false, 0
	both, err := fencebroker.WithCopy(trigger{w.store, func(name string) {
		if strings.HasSuffix(name, "/state") {
			if states++; states == 2 { // ACCEPTED, GUARDED
				gone = true
			}
		}
	}}, blind{w.copy, &gone})
	if err != nil {
		t.Fatal(err)
	}
	b := w.Start(both)
	if res, err := b.Submit(t.Context(), w.Request()); err == nil || errors.Is(err, fencebroker.ErrIncident) || res.Outcome != 0 {
		t.Errorf("Submit: %v, %v", res.Outcome, err)
	}
	if w.Stops() != 0 {
		t.Errorf("%d stops without a readable copy", w.Stops())
	}
	for _, vm := range []byte{0, 1} { // also the VM never fenced
		if err := b.CheckLaunch(w.VM(vm), w.Old(vm)); err == nil {
			t.Errorf("VM %d may start without a readable copy", vm)
		}
	}
	gone = false
	if err := completed(b.Submit(t.Context(), w.Request())); err != nil {
		t.Errorf("copy is back: %v", err)
	}
}

// An unreadable copy is noticed before the store changes, so it does not leave
// a difference behind.
func TestPutChecksTheCopyFirst(t *testing.T) {
	w := newTwin(t, false)
	gone := true
	both, err := fencebroker.WithCopy(w.store, w.copy)
	if err != nil {
		t.Fatal(err)
	}
	put(t, both, "guard/a", []byte("one"))
	gone = false
	both, err = fencebroker.WithCopy(w.store, blind{w.copy, &gone})
	if err != nil {
		t.Fatal(err)
	}
	gone = true
	if err := both.Put("guard/a", []byte("two")); err == nil || string(get(t, w.store, "guard/a")) != "one" {
		t.Errorf("Put: %v, store now %q", err, get(t, w.store, "guard/a"))
	}
}

// An empty directory, or the copy of another store, is no copy.
func TestCopyBelongsToTheStore(t *testing.T) {
	w := newTwin(t, false)
	for name, c := range map[string]fencebroker.Store{
		"empty": fencebroker.NewMemStore(),
		"other": memStore(t, map[string][]byte{fencebroker.AllowlistPath: []byte("other")}),
	} {
		if _, err := fencebroker.WithCopy(w.store, c); !errors.Is(err, fencebroker.ErrConfig) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := fencebroker.ReadWithCopy(w.store, c); !errors.Is(err, fencebroker.ErrConfig) {
			t.Errorf("%s, reader: %v", name, err)
		}
	}
}

// The broker over the real pair of directories, read by another process.
func TestBrokerOverFilesWithCopyAndReader(t *testing.T) {
	r := fencebroker.NewStoreRig(t)
	dir, copyDir := newFileStore(t, r.Allowlist()), newFileStore(t, r.Allowlist())
	s, err := filestore.OpenCopiedUnprivileged(dir, copyDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	b := r.Start(s)
	if err := completed(b.Submit(t.Context(), r.Request())); err != nil {
		t.Fatal(err)
	}
	seen, err := filestore.ReadUnprivileged(dir, copyDir)
	if err != nil {
		t.Fatal(err)
	}
	g, err := fencebroker.ReadGuard(seen, r.VM(0), r.Old(0))
	if err != nil || b.Current(r.VM(0), r.Old(0), g) != nil {
		t.Errorf("guard %+v, %v", g, err)
	}
	if err := r.Authorize(r.Fresh(0)); err != nil {
		t.Fatal(err)
	}
	if again, err := fencebroker.ReadGuard(seen, r.VM(0), r.Old(0)); err != nil || again != g {
		t.Errorf("an earlier read changed: %+v, %v", again, err)
	}
	if b.Current(r.VM(0), r.Old(0), g) == nil {
		t.Error("old guard still current")
	}
}

// Presence and content both count: an empty record is not a missing one.
func TestEmptyIsNotMissing(t *testing.T) {
	for _, inStore := range []bool{true, false} {
		w := newTwin(t, false)
		put(t, map[bool]fencebroker.Store{true: w.store, false: w.copy}[inStore], "guard/a", nil)
		if b, err := w.reader().Get("guard/a"); !errors.Is(err, fencebroker.ErrIncident) {
			t.Errorf("only in the store %v: %q, %v", inStore, b, err)
		}
	}
}

// Only the exact trace of one interrupted write may be finished by hand.
func TestOnlyAnInterruptedWriteIsCalledSo(t *testing.T) {
	g := fencebroker.TombstonePath(fencebroker.NewStoreRig(t).VM(0))
	stopped := func(launch func(*twin) []byte) *twin {
		w := newTwin(t, false)
		w.start(&lifeline{left: -1})
		if err := completed(w.b.Submit(t.Context(), launch(w))); err != nil {
			t.Fatal(err)
		}
		return w
	}
	first := func(w *twin) []byte { return w.Request() }
	other := get(t, stopped(func(w *twin) []byte { return w.RequestOn(0, w.Fresh(5), 0x5a) }).copy, g)
	for name, c := range map[string]struct {
		change      func(w *twin)
		interrupted bool
	}{
		"interrupted grant":           {func(*twin) {}, true},
		"copy missing":                {func(w *twin) { w.copy.(*fencebroker.MemStore).Delete(g) }, false},
		"copy of a different history": {func(w *twin) { put(t, w.copy, g, other) }, false},
	} {
		w := stopped(first)
		w.start(&lifeline{left: 1})
		if err := w.Authorize(w.Fresh(0)); !errors.Is(err, errKilled) || !w.differ() {
			t.Fatal(err)
		}
		c.change(w)
		if err := fencebroker.InspectCopy(w.store, w.copy, w.VM(0)); !errors.Is(err, fencebroker.ErrIncident) || errors.Is(err, fencebroker.ErrInterrupted) != c.interrupted {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The completed stop relied on the first revision, so its copy was there.
	w := stopped(first)
	w.copy.(*fencebroker.MemStore).Delete(g)
	if err := fencebroker.InspectCopy(w.store, w.copy, w.VM(0)); !errors.Is(err, fencebroker.ErrIncident) || errors.Is(err, fencebroker.ErrInterrupted) {
		t.Errorf("copy lost after a stop: %v", err)
	}
}
