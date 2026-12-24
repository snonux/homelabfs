package fencebroker_test

import (
	"bytes"
	"errors"
	"maps"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	jr "git.buetow.org/homelabfs/internal/journal/record"
)

// past is a state of store and copy after a sequence of calls, with what a
// reader of the calls and their answers knows about it.
type past struct {
	name      string
	store     map[string][]byte
	copy      map[string][]byte
	tombs     [][]byte          // every version of the tombstone, newest last
	confirmed *codec.NodeLaunch // the recovery launch the VM may start
	open      string            // the stop that must be finished first
	answered  bool              // the last call that wrote anything was
}

type step struct {
	name   string
	launch codec.NodeLaunch
	stop   bool
}

func stored(t *testing.T, s fencebroker.Store) map[string][]byte {
	t.Helper()
	names, err := s.List("")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, n := range names {
		out[n] = get(t, s, n)
	}
	return out
}

// histories holds every order of up to calls stops and grants of the first
// VM. Each call is answered, or killed between the store and the copy of its
// tombstone and that write then finished by hand. inspect sees each difference
// before it is repaired.
func histories(t *testing.T, calls int, inspect func(name string, store, copy fencebroker.Store)) []past {
	t.Helper()
	r := fencebroker.NewStoreRig(t)
	g := fencebroker.TombstonePath(r.VM(0))
	steps := []step{{"stop old", r.Old(0), true}, {"stop A", r.Fresh(0), true}, {"stop B", r.Fresh(1), true},
		{"grant A", r.Fresh(0), false}, {"grant B", r.Fresh(1), false}}
	allow := map[string][]byte{fencebroker.AllowlistPath: r.Allowlist()}
	last := []past{{store: allow, copy: allow}}
	var all []past
	for range calls {
		var next []past
		for _, h := range last {
			for i, s := range steps {
				for _, kill := range []bool{false, true} {
					w := newTwin(t, false)
					w.store, w.copy = memStore(t, h.store), memStore(t, h.copy)
					life := &cut{at: g, armed: kill}
					both, err := fencebroker.WithCopy(w.store, cutStore{w.copy, life})
					if err != nil {
						t.Fatal(err)
					}
					w.b = w.Start(both)
					w.Host(false, 0)
					if s.stop {
						err = completed(w.b.Submit(t.Context(), w.RequestOn(0, s.launch, byte(0x50+i))))
					} else {
						err = w.AuthorizeAgain(s.launch)
					}
					n := h
					n.name, n.answered = strings.TrimPrefix(h.name+", "+s.name, ", "), err == nil
					switch {
					case kill && life.armed || !kill && err != nil:
						continue // no tombstone write to kill, or refused
					case kill && !errors.Is(err, errKilled):
						t.Fatalf("%s: %v", n.name, err)
					case kill:
						n.name += " (interrupted)"
						inspect(n.name, w.store, w.copy)
						put(t, w.copy, g, get(t, w.store, g))
					}
					switch {
					case !s.stop && kill:
						n.confirmed = nil
					case !s.stop:
						n.confirmed = &s.launch
					case n.confirmed != nil && *n.confirmed == s.launch:
						n.confirmed = nil
					}
					n.store, n.copy = stored(t, w.store), stored(t, w.copy)
					if maps.EqualFunc(n.store, h.store, bytes.Equal) {
						// A finished stop repeats its answer. That finishes no other
						// stop and relies on no newer tombstone.
						n.answered = h.answered
					} else if n.open = ""; s.stop && kill {
						n.open = s.name
					}
					if v := n.store[g]; len(n.tombs) == 0 || !bytes.Equal(v, n.tombs[len(n.tombs)-1]) {
						n.tombs = append(n.tombs[:len(n.tombs):len(n.tombs)], v)
					}
					next = append(next, n)
				}
			}
		}
		all, last = append(all, next...), next
	}
	return all
}

// cut ends the broker process once, at the copy's write of a tombstone.
type cut struct {
	at    string
	armed bool
	dead  bool
}

type cutStore struct {
	fencebroker.Store
	*cut
}

func (c cutStore) Put(name string, data []byte) error {
	if c.armed && name == c.at {
		c.armed, c.dead = false, true
	}
	if c.dead {
		return errKilled
	}
	return c.Store.Put(name, data)
}

// Every tombstone write that is killed between store and copy is recognised
// as such, whatever happened before, because the runbook gives up the guests
// for every other difference. A copy put back to any older version after an
// answered call is never taken for one. And only the launch of the newest
// answered grant may start.
func TestEveryHistoryIsToldApart(t *testing.T) {
	interrupted := 0
	all := histories(t, 4, func(name string, store, copy fencebroker.Store) {
		interrupted++
		if err := fencebroker.InspectCopy(store, copy, fencebroker.NewStoreRig(t).VM(0)); !errors.Is(err, fencebroker.ErrInterrupted) {
			t.Errorf("%s: %v", name, err)
		}
	})
	r := fencebroker.NewStoreRig(t)
	vm, g, older := r.VM(0), fencebroker.TombstonePath(r.VM(0)), 0
	for _, h := range all {
		s := memStore(t, h.store)
		b := r.Start(s)
		for n, l := range []codec.NodeLaunch{r.Old(0), r.Fresh(0), r.Fresh(1), r.Fresh(2)} {
			may := h.open == "" && h.confirmed != nil && *h.confirmed == l
			if err := b.CheckLaunch(vm, l); (err == nil) != may || err != nil && !errors.Is(err, fencebroker.ErrInhibited) {
				t.Errorf("%s: launch %d, permitted %v: %v", h.name, n, may, err)
			}
		}
		if !h.answered {
			continue
		}
		for i := -1; i < len(h.tombs)-1; i++ {
			c := maps.Clone(h.copy)
			delete(c, g)
			if i >= 0 {
				c[g] = h.tombs[i]
			}
			older++
			if err := fencebroker.InspectCopy(s, memStore(t, c), vm); !errors.Is(err, fencebroker.ErrIncident) || errors.Is(err, fencebroker.ErrInterrupted) {
				t.Errorf("%s: copy at version %d: %v", h.name, i+1, err)
			}
		}
	}
	if len(all) != 1024 || interrupted != 357 || older != 1665 {
		t.Errorf("%d histories, %d interrupted writes, %d older copies: some are lost or new", len(all), interrupted, older)
	}
}

// failOnce loses one tombstone write of the copy and works again afterwards.
type failOnce struct {
	fencebroker.Store
	fail *bool
}

func (f failOnce) Put(name string, data []byte) error {
	if *f.fail {
		*f.fail = false
		return errors.New("copy: input/output error")
	}
	return f.Store.Put(name, data)
}

// A tombstone that did not reach the copy is never answered as recorded.
func TestFailedCopyWriteIsNotAnswered(t *testing.T) {
	for name, call := range map[string]func(*twin) error{
		"stop":  func(w *twin) error { return completed(w.b.Submit(t.Context(), w.RequestOn(0, w.Fresh(1), 0x5b))) },
		"grant": func(w *twin) error { return w.Authorize(w.Fresh(0)) },
	} {
		w := newTwin(t, false)
		fail := false
		both, err := fencebroker.WithCopy(w.store, failOnce{w.copy, &fail})
		if err != nil {
			t.Fatal(err)
		}
		w.b = w.Start(both)
		if err := completed(w.b.Submit(t.Context(), w.Request())); err != nil {
			t.Fatal(err)
		}
		audits, stops := len(stored(t, w.store)), w.Stops()
		w.Host(false, 0)
		fail = true
		if err := call(w); err == nil || fail {
			t.Errorf("%s: answered without its copy: %v", name, err)
		}
		// A stop has its request, its state and the ACCEPTED audit record by then.
		if n := len(stored(t, w.store)) - audits; w.Stops() != stops || name == "grant" && n != 0 || name == "stop" && n != 3 {
			t.Errorf("%s: %d further records, %d further stops", name, n, w.Stops()-stops)
		}
		if err := fencebroker.InspectCopy(w.store, w.copy, w.VM(0)); !errors.Is(err, fencebroker.ErrInterrupted) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// PermitLaunch is the whole permission, for the broker and for a process that
// only reads. That the records agree, or that a guard can be read, is none.
func TestPermitLaunch(t *testing.T) {
	r := fencebroker.NewStoreRig(t)
	s := memStore(t, map[string][]byte{fencebroker.AllowlistPath: r.Allowlist()})
	b := r.Start(s)
	ask := func(when string, vm jr.UUID, l codec.NodeLaunch, want error) {
		t.Helper()
		for who, err := range map[string]error{"reader": fencebroker.PermitLaunch(s, vm, l), "broker": b.CheckLaunch(vm, l)} {
			if !errors.Is(err, want) || want == nil && err != nil {
				t.Errorf("%s, %s: %v, want %v", when, who, err, want)
			}
		}
	}
	ask("never fenced", r.VM(0), r.Old(0), nil)
	ask("mistyped VM", jr.UUID{0: 0x42, 15: 0x99}, r.Old(0), fencebroker.ErrTarget)
	ask("no VM", jr.UUID{}, r.Old(0), fencebroker.ErrTarget)
	ask("launch of another node", r.VM(0), r.Old(1), fencebroker.ErrTarget)
	ask("no launch identity", r.VM(0), codec.NodeLaunch{Node: r.Old(0).Node}, fencebroker.ErrTarget)
	if err := completed(b.Submit(t.Context(), r.Request())); err != nil {
		t.Fatal(err)
	}
	ask("stopped", r.VM(0), r.Old(0), fencebroker.ErrInhibited)
	ask("stopped, new launch", r.VM(0), r.Fresh(0), fencebroker.ErrInhibited)
	if err := fencebroker.CheckRecords(s, r.VM(0)); err != nil {
		t.Errorf("records: %v", err)
	}
	if _, err := fencebroker.ReadGuard(s, r.VM(0), r.Old(0)); err != nil {
		t.Errorf("guard: %v", err)
	}
	if err := r.Authorize(r.Fresh(0)); err != nil {
		t.Fatal(err)
	}
	ask("granted", r.VM(0), r.Fresh(0), nil)
	ask("granted, other launch", r.VM(0), r.Fresh(1), fencebroker.ErrInhibited)
	ask("other VM", r.VM(1), r.Old(1), nil)
	files := stored(t, s)
	delete(files, fencebroker.AllowlistPath)
	if err := fencebroker.PermitLaunch(memStore(t, files), r.VM(1), r.Old(1)); !errors.Is(err, fencebroker.ErrConfig) {
		t.Errorf("no allowlist: %v", err)
	}
}
