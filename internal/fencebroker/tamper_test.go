package fencebroker_test

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
)

// snapshot is the store after one durable write.
type snapshot struct {
	name     string
	files    map[string][]byte
	previous map[string][]byte   // before the newest write; nil once the broker answered
	older    map[string][][]byte // earlier versions of each file
	at       time.Duration
}

// recorder takes a snapshot after every Put.
type recorder struct {
	*fencebroker.MemStore
	rig   *fencebroker.StoreRig
	files map[string][]byte
	older map[string][][]byte
	label string
	out   *[]snapshot
}

func (r *recorder) Put(name string, data []byte) error {
	if err := r.MemStore.Put(name, data); err != nil {
		return err
	}
	previous := maps.Clone(r.files)
	if old, ok := r.files[name]; ok {
		r.older[name] = append(slices.Clone(r.older[name]), old)
	}
	r.files[name] = bytes.Clone(data)
	r.take(fmt.Sprintf("%s put %d", r.label, len(*r.out)), previous)
	return nil
}

func (r *recorder) take(name string, previous map[string][]byte) {
	*r.out = append(*r.out, snapshot{name: name, files: maps.Clone(r.files), previous: previous, older: maps.Clone(r.older), at: r.rig.Elapsed()})
}

// calls are the operations of the history: an UNKNOWN stop with three lost
// replies, a second one that completes, a recovery launch, the stop of that
// launch, a second recovery launch and a stop on the other VM.
type call struct {
	name string
	host func(*fencebroker.StoreRig)
	run  func(*fencebroker.StoreRig, *fencebroker.Broker) (fencebroker.Result, error)
}

func submitCall(name string, vm byte, launch func(*fencebroker.StoreRig) codec.NodeLaunch, nonce byte, hang bool, lose int) call {
	return call{name, func(r *fencebroker.StoreRig) { r.Host(hang, lose) }, func(r *fencebroker.StoreRig, b *fencebroker.Broker) (fencebroker.Result, error) {
		return b.Submit(r.Context(), r.RequestOn(vm, launch(r), nonce))
	}}
}

func authorizeCall(name string, n byte) call {
	return call{name, func(r *fencebroker.StoreRig) { r.Host(false, 0) }, func(r *fencebroker.StoreRig, _ *fencebroker.Broker) (fencebroker.Result, error) {
		return fencebroker.Result{}, r.Authorize(r.Fresh(n))
	}}
}

func old(vm byte) func(*fencebroker.StoreRig) codec.NodeLaunch {
	return func(r *fencebroker.StoreRig) codec.NodeLaunch { return r.Old(vm) }
}

func fresh(n byte) func(*fencebroker.StoreRig) codec.NodeLaunch {
	return func(r *fencebroker.StoreRig) codec.NodeLaunch { return r.Fresh(n) }
}

var history = []call{
	submitCall("A", 0, old(0), 0x01, true, 3),
	submitCall("B", 0, old(0), 0x02, false, 0),
	authorizeCall("grant 0", 0),
	submitCall("C", 0, fresh(0), 0x03, false, 0),
	authorizeCall("grant 1", 1),
	submitCall("D", 1, old(1), 0x04, false, 0),
}

// record runs the history once and returns every state a kill can leave and
// every state after an answer, also after a kill and a repeated call.
func record(t *testing.T) (states []snapshot, results map[string]fencebroker.Result) {
	t.Helper()
	results = map[string]fencebroker.Result{}
	rig := fencebroker.NewStoreRig(t)
	rec := &recorder{MemStore: fencebroker.NewMemStore(), rig: rig, files: map[string][]byte{}, older: map[string][][]byte{}, out: &states}
	if err := rec.Put(fencebroker.AllowlistPath, rig.Allowlist()); err != nil {
		t.Fatal(err)
	}
	b := rig.Start(rec)
	for _, c := range history {
		c.host(rig)
		rec.label = c.name
		first := len(states)
		res, err := c.run(rig, b)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		results[c.name] = res
		rec.take(c.name+" answered", nil)
		for _, s := range states[first : len(states)-1] {
			states = append(states, repeatAfterKill(t, s, c))
		}
	}
	return states, results
}

func repeatAfterKill(t *testing.T, s snapshot, c call) snapshot {
	t.Helper()
	var out []snapshot
	rig := fencebroker.NewStoreRig(t)
	rec := &recorder{MemStore: memStore(t, s.files).(*fencebroker.MemStore), rig: rig, files: maps.Clone(s.files), older: maps.Clone(s.older), out: &out}
	rig.Advance(s.at)
	rig.Host(false, 0)
	if _, err := c.run(rig, rig.Start(rec)); err != nil {
		t.Fatalf("%s repeated: %v", s.name, err)
	}
	rec.take(s.name+" killed, repeated", nil)
	return out[len(out)-1]
}

func memStore(t *testing.T, files map[string][]byte) fencebroker.Store {
	t.Helper()
	m := fencebroker.NewMemStore()
	for name, b := range files {
		if err := m.Put(name, b); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func diskStore(t *testing.T, files map[string][]byte) fencebroker.Store {
	t.Helper()
	dir := newFileStore(t, nil)
	if err := os.Remove(filepath.Join(dir, fencebroker.AllowlistPath)); err != nil {
		t.Fatal(err)
	}
	for name, b := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := filestore.OpenUnprivileged(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// answer is what one question to the broker gave: how much it permits, how
// many stops it sent and the ordinal it attested.
type answer struct {
	rank, stops int
	ordinal     uint64
}

type question struct {
	name string
	ask  func(*fencebroker.StoreRig, *fencebroker.Broker, fencebroker.Store) answer
}

func yes(err error) answer {
	if err != nil {
		return answer{}
	}
	return answer{rank: 1}
}

func questions(results map[string]fencebroker.Result) (q []question) {
	calls := slices.Concat(history, []call{
		submitCall("new on old", 0, old(0), 0x05, false, 0), submitCall("new on fresh 0", 0, fresh(0), 0x06, false, 0),
		submitCall("new on fresh 1", 0, fresh(1), 0x07, false, 0), submitCall("new on other VM", 1, old(1), 0x08, false, 0),
		authorizeCall("grant 2", 2),
	})
	for _, c := range calls {
		q = append(q, question{c.name, func(r *fencebroker.StoreRig, b *fencebroker.Broker, _ fencebroker.Store) answer {
			res, err := c.run(r, b)
			switch {
			case err != nil:
				return answer{stops: r.Stops()}
			case res.Outcome == fencebroker.Unknown:
				return answer{rank: 1, stops: r.Stops()}
			}
			return answer{rank: 2, stops: r.Stops(), ordinal: res.Ordinal}
		}})
	}
	for name, vm := range map[string]byte{"launch old": 0, "launch other": 1} {
		q = append(q, question{name, func(r *fencebroker.StoreRig, b *fencebroker.Broker, _ fencebroker.Store) answer {
			return yes(b.CheckLaunch(r.VM(vm), r.Old(vm)))
		}})
	}
	for n := range byte(3) {
		q = append(q, question{fmt.Sprintf("launch fresh %d", n), func(r *fencebroker.StoreRig, b *fencebroker.Broker, _ fencebroker.Store) answer {
			return yes(b.CheckLaunch(r.VM(0), r.Fresh(n)))
		}})
	}
	for name, on := range map[string]struct {
		vm     byte
		launch func(*fencebroker.StoreRig) codec.NodeLaunch
	}{"B": {0, old(0)}, "C": {0, fresh(0)}, "D": {1, old(1)}} {
		q = append(q, question{"verify " + name, func(r *fencebroker.StoreRig, _ *fencebroker.Broker, _ fencebroker.Store) answer {
			return yes(r.VerifyOn(results[name], on.launch(r)))
		}}, question{"guard " + name, func(r *fencebroker.StoreRig, _ *fencebroker.Broker, s fencebroker.Store) answer {
			_, err := fencebroker.ReadGuard(s, r.VM(on.vm), on.launch(r))
			return yes(err)
		}})
	}
	return q
}

type opener func(*testing.T, map[string][]byte) fencebroker.Store

// ask puts one question to a freshly started broker over its own copy.
func ask(t *testing.T, open opener, files map[string][]byte, at time.Duration, q question) answer {
	t.Helper()
	s := open(t, files)
	if c, ok := s.(interface{ Close() error }); ok {
		defer func() { _ = c.Close() }()
	}
	r := fencebroker.NewStoreRig(t)
	r.Advance(at)
	r.Host(false, 0)
	b, err := r.TryStart(s)
	if errors.Is(err, fencebroker.ErrConfig) {
		return answer{} // no broker, no permission
	}
	if err != nil {
		t.Fatal(err)
	}
	return q.ask(r, b, s)
}

type change struct {
	name  string
	files map[string][]byte
}

// changes removes, swaps and rolls back every single file of s, and gives it
// the content of every other file of its kind.
func changes(s snapshot) (out []change) {
	kind := func(name string) string {
		return strings.SplitN(name, "/", 2)[0] + filepath.Base(name)[:1] + fmt.Sprint(strings.Count(name, "/"))
	}
	add := func(what, name string, edit func(map[string][]byte)) {
		m := maps.Clone(s.files)
		if edit(m); !maps.EqualFunc(m, s.files, bytes.Equal) {
			out = append(out, change{what + " " + name, m})
		}
	}
	names := slices.Sorted(maps.Keys(s.files))
	for i, n := range names {
		add("remove", n, func(m map[string][]byte) { delete(m, n) })
		for v, b := range s.older[n] {
			add(fmt.Sprintf("version %d of", v), n, func(m map[string][]byte) { m[n] = b })
		}
		for j, o := range names {
			if i == j || !sameKind(n, o, kind) {
				continue
			}
			add("content of "+o+" in", n, func(m map[string][]byte) { m[n] = s.files[o] })
			if i < j {
				add("exchange "+o+" and", n, func(m map[string][]byte) { m[n], m[o] = m[o], m[n] })
			}
		}
	}
	return out
}

func sameKind(a, b string, kind func(string) string) bool {
	if strings.HasPrefix(a, "ops/") && strings.HasPrefix(b, "ops/") {
		return filepath.Base(a) == filepath.Base(b)
	}
	return strings.Contains(a, "/") && kind(a)[:3] == kind(b)[:3]
}

// Every single-file change at every reachable state makes the broker answer
// the same or refuse more, never permit more, stop more or reuse an ordinal.
// One change cannot be noticed: undoing the newest write before the broker
// answered. That store is exactly what a kill one write earlier leaves, which
// the snapshot before it covers.
func TestNoSingleFileChangePermitsMore(t *testing.T) {
	states, results := record(t)
	qs := questions(results)
	t.Logf("%d states, %d questions", len(states), len(qs))
	seen := map[string]bool{}
	for _, s := range states {
		// A kill and a repeated call mostly end in the state without a kill.
		if id := fmt.Sprint(s.files, s.at, s.previous, s.older); seen[id] {
			continue
		} else {
			seen[id] = true
		}
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			compare(t, memStore, s, changes(s), qs)
		})
	}
	// Over real files: the last state, which has the most records.
	i := slices.IndexFunc(states, func(s snapshot) bool { return s.name == "D answered" })
	all := changes(states[i])
	for part := range 4 {
		t.Run(fmt.Sprintf("files %d", part), func(t *testing.T) {
			t.Parallel()
			var mine []change
			for n, c := range all {
				// Without the audit's many pairs, which the memory runs cover.
				if n%4 == part && !strings.HasPrefix(c.name, "content of audit/") && !strings.HasPrefix(c.name, "exchange audit/") {
					mine = append(mine, c)
				}
			}
			compare(t, diskStore, states[i], mine, qs)
		})
	}
}

func compare(t *testing.T, open opener, s snapshot, cs []change, qs []question) {
	t.Helper()
	base := make([]answer, len(qs))
	for i, q := range qs {
		base[i] = ask(t, open, s.files, s.at, q)
	}
	for _, c := range cs {
		if s.previous != nil && maps.EqualFunc(c.files, s.previous, bytes.Equal) {
			continue
		}
		for i, q := range qs {
			got := ask(t, open, c.files, s.at, q)
			if got.rank > base[i].rank || got.stops > base[i].stops || got.rank == 2 && got.ordinal < base[i].ordinal {
				t.Errorf("%s: %s = %+v, unchanged %+v", c.name, q.name, got, base[i])
			}
		}
	}
}
