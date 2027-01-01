package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// powerWorld is the run world whose nodes lose power and come back: each keeps its disk and
// its committed store, and nothing of its RAM. The roles, the carrier and the service are
// the real ones, and so is the recovery, with the evidence that a control plane would hand in.
type powerWorld struct {
	*runWorld
	disks    [roles]*vfs.Simulator
	power    [roles]*power // of the present launch
	configs  [roles]RoleConfig
	lineage  []record.NormalAuthority // all that were ever about to be installed
	launches [roles][]record.Launch
	ended    []record.Launch
	sealed   []origintxn.Equivalent // in B's RAM
	kept     []origintxn.Equivalent // durable
	asked    []asked                // by the client
	told     map[uint64]fsapi.TransactionOutcome
	aborts   int
	boots    int
	hide     func(*runEvidence) // what the evidence lacks
	watched  int                // the node whose end is the end of a life, roleA if nobody says another one
}

var errPowerGone = errors.New("the power is gone")

// power is a disk as one launch has it. It goes at the sync number at, before that sync did
// anything; 0: never.
type power struct {
	*vfs.Simulator
	mu    sync.Mutex
	syncs int
	at    int
	gone  bool
	each  func(sync int) // before each sync, or nil
}

func (p *power) on(sync bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if sync && !p.gone {
		p.syncs++
		if p.gone = p.syncs == p.at; p.each != nil {
			p.each(p.syncs)
		}
	}
	if p.gone {
		return errPowerGone
	}
	return nil
}

func (p *power) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gone = true
}

func (p *power) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if err := p.on(false); err != nil {
		return nil, err
	}
	f, err := p.Simulator.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return powerFile{f, p}, nil
}

func (p *power) Rename(ctx context.Context, from, to string) error {
	return errors.Join(p.on(false), skip(p, func() error { return p.Simulator.Rename(ctx, from, to) }))
}

func (p *power) Unlink(ctx context.Context, name string) error {
	return errors.Join(p.on(false), skip(p, func() error { return p.Simulator.Unlink(ctx, name) }))
}

func (p *power) Mkdir(ctx context.Context, name string, perm fs.FileMode) error {
	return errors.Join(p.on(false), skip(p, func() error { return p.Simulator.Mkdir(ctx, name, perm) }))
}

func (p *power) SyncDir(ctx context.Context, name string) error {
	return errors.Join(p.on(true), skip(p, func() error { return p.Simulator.SyncDir(ctx, name) }))
}

// skip does what only while the power is on.
func skip(p *power, what func() error) error {
	if p.on(false) != nil {
		return nil
	}
	return what()
}

type powerFile struct {
	vfs.File
	p *power
}

func (f powerFile) Stat(ctx context.Context) (vfs.Info, error) { return f.File.(vfs.Statter).Stat(ctx) }

func (f powerFile) WriteAt(ctx context.Context, b []byte, off int64) (int, error) {
	if err := f.p.on(false); err != nil {
		return 0, err
	}
	return f.File.WriteAt(ctx, b, off)
}

func (f powerFile) Sync(ctx context.Context) error {
	return errors.Join(f.p.on(true), skip(f.p, func() error { return f.File.Sync(ctx) }))
}

func (f powerFile) DataSync(ctx context.Context) error {
	return errors.Join(f.p.on(true), skip(f.p, func() error { return f.File.DataSync(ctx) }))
}

func newPowerWorld(t *testing.T, seed uint64, loss vfs.LossMode) *powerWorld {
	t.Helper()
	return newPowerWorldWith(t, seed, loss, func(*RoleConfig) {})
}

// newPowerWorldWith is newPowerWorld whose roles edit changes, in each launch.
func newPowerWorldWith(t *testing.T, seed uint64, loss vfs.LossMode, edit func(*RoleConfig)) *powerWorld {
	t.Helper()
	w := &powerWorld{told: map[uint64]fsapi.TransactionOutcome{}}
	names := loss
	if loss == vfs.Tear {
		names = vfs.Keep
	}
	w.runWorld = newRunWorldUninstalled(t, seed, func(role int, c *RoleConfig) {
		var err error
		if w.disks[role], err = vfs.NewSimulator(vfs.Config{Seed: seed + uint64(role), DataLoss: loss, NamespaceLoss: names}); err != nil {
			t.Fatal(err)
		}
		w.power[role] = &power{Simulator: w.disks[role]}
		c.Committed = withFile{c.Committed}
		c.Journals = NewSharedJournals(w.power[role], segment.OriginLimits{})
		c.runs.evidence = w.evidence
		edit(c)
		w.configs[role] = *c
	})
	for i, n := range w.nodes {
		w.launches[i] = []record.Launch{n.launch}
	}
	return w
}

func (w *powerWorld) evidence(_ context.Context, a record.NormalAuthority) (runEvidence, error) {
	e := runEvidence{Copies: append(slices.Clone(w.kept), w.sealed...), Ended: slices.Clone(w.ended), Keep: func(_ context.Context, c []origintxn.Equivalent) error {
		w.kept = append(w.kept, c...)
		return nil
	}}
	for _, x := range w.lineage {
		if x.RegistryRevision < a.RegistryRevision {
			e.Predecessors = append(e.Predecessors, x)
		}
	}
	for i, d := range w.disks {
		e.Disks = append(e.Disks, sealedDisk{Root: d, Reporter: w.nodes[i].launch, Lifetimes: slices.Clone(w.launches[i])})
	}
	if w.hide != nil {
		w.hide(&e)
	}
	return e, nil
}

// begin installs the present authority and opens A's sessions. False: A lost its power.
func (w *powerWorld) begin() bool {
	w.t.Helper()
	w.lineage = append(w.lineage, w.authority)
	for _, i := range []int{roleA, roleB, roleC} {
		if err := w.nodes[i].r.Install(w.authority); err != nil {
			if i == roleA && w.dark() {
				return false
			}
			w.t.Fatalf("install on %d: %v", i, err)
		}
	}
	for _, i := range []int{roleA, roleB} {
		if err := w.nodes[i].r.ExpectIncarnation(w.nodes[roleC].launch); err != nil {
			w.t.Fatal(err)
		}
	}
	w.net.open(roleA, roleB)
	w.net.open(roleA, roleC)
	return !w.dark()
}

func (w *powerWorld) dark() bool { return w.power[w.watched].on(false) != nil }

// cut ends the power of A, and of B too if both, and starts them again, each as a new launch
// under the next authority. A B that lived on had sealed what it kept.
func (w *powerWorld) cut(both bool) {
	w.t.Helper()
	w.power[roleA].cut()
	last := w.lineage[len(w.lineage)-1]
	hash, err := record.NormalAuthorityHash(last)
	if err != nil {
		w.t.Fatal(err)
	}
	frames, err := w.nodes[roleB].r.roles.partners.Seal(hash)
	switch {
	case both:
		w.power[roleB].cut()
		w.sealed = nil
	case err == nil:
		w.sealed = append(w.sealed, origintxn.Equivalent{Authority: hash, Holder: w.nodes[roleB].launch, Missing: w.nodes[roleA].launch.Node, Frames: frames})
	case !errors.Is(err, origintxn.ErrLost):
		w.t.Fatal(err)
	}
	for i := range w.nodes {
		switch {
		case i == roleA || i == roleB && both:
			w.boot(i)
		case i == roleB && err != nil:
			w.ended = append(w.ended, w.nodes[i].launch) // as a memory holder; it lives
		}
	}
	next := last
	next.RegistryRevision++
	next.ManifestVersion++
	next.Volumes = slices.Clone(last.Volumes)
	next.Volumes[0].Epoch++
	next.Sequencer, next.OwnerPartner = w.nodes[roleA].launch, w.nodes[roleB].launch
	w.authority = next
}

func (w *powerWorld) boot(role int) {
	w.t.Helper()
	n := w.nodes[role]
	for i, x := range w.nodes { // the others see its connections end
		if id, ok := w.net.b.sessions[[2]int{min(i, role), max(i, role)}]; ok && i != role {
			x.r.CloseSession(id)
			delete(w.net.b.sessions, [2]int{min(i, role), max(i, role)})
		}
	}
	w.net.settle() // no worker of a node that lives is on its way to the old carrier
	_ = w.net.carriers[role].Close()
	_ = n.r.Close()
	w.disks[role].Crash()
	w.ended = append(w.ended, n.launch)
	w.boots++
	n.launch.Incarnation = sim.UUID(w.seed, fmt.Sprintf("boot/%d", w.boots))
	w.launches[role] = append(w.launches[role], n.launch)
	r, err := NewReplication(n.launch, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	carrier, err := NewSessionCarrier(CarrierConfig{Replication: r, Observe: w.net.observe, Planner: w.net.plan})
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = carrier.Close() })
	c := w.configs[role]
	runs := *c.runs
	c.runs, c.Carrier, w.power[role] = &runs, carrier, &power{Simulator: w.disks[role]}
	c.Journals = NewSharedJournals(w.power[role], c.Journals.(*SharedJournals).limits)
	c.room, c.Budget = roomFor(&c), viewBudget(w.t) // both are RAM of a process
	if role == roleA {
		w.a = &watchedCarrier{SessionCarrier: carrier, self: n.launch}
		c.Carrier = w.a
	}
	if err := r.AttachRoles(c); err != nil {
		w.t.Fatal(err)
	}
	r.Authorizer().AdmitOneOrder()
	carrier.order = r.order.end.Load
	w.net.carriers[role], n.r = carrier, r
}

// ask drives A until the request has its answer or A lost its power.
func ask[T fsapi.Reply[T]](w *powerWorld, c *fsapi.Completion[T]) (out T, ok bool) {
	w.t.Helper()
	cl := w.closure()
	for deadline := time.Now().Add(gcWait); ; {
		select {
		case <-c.Done():
			out, err := c.Wait(w.t.Context())
			if err != nil {
				w.t.Fatal(err)
			}
			return out, true
		default:
		}
		if w.dark() {
			return out, false
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("no answer: %d syncs, at %d, ended %d, unasked %v, service %v, stuck %v, blocked %v, carriers %v, %v", w.power[roleA].syncs, w.power[roleA].at, len(w.ended), cl.runs.firstWait(), cl.runs.service.Err(), cl.machine.Stuck(), cl.machine.RunsBlocked(), w.net.carriers[roleA].LastError(), w.net.carriers[roleB].LastError())
		}
		if err := cl.checkHolder(time.Now, time.Hour); err != nil && !w.dark() {
			w.t.Fatal(err)
		}
		w.net.settle()
	}
}

// script are the renames of the client, each of which fits only once and in its place.
var script = [][2]string{{"one", "two"}, {"two", "three"}, {"three", "one"}}

// asked is a request of the client: its number, and the part of the script that it is for.
type asked struct {
	number uint64
	step   int
}

// work asks for each request of the client again, in its order, and then for what the script
// still lacks. An answer that somebody had must come again. ABORTED, which only a successor
// says, and only of a request that nobody had an answer for, is final: the client then asks
// for the same under a new number. False: A lost its power on the way.
func (w *powerWorld) work(through int) bool {
	w.t.Helper()
	if w.dark() {
		return false
	}
	q, err := fsapi.NewSessionRequest(w.session, roleOwner)
	if err != nil {
		w.t.Fatal(err)
	}
	s, ok := ask(w, w.closure().runs.service.RegisterSession(q))
	if !ok || s.State == fsapi.SessionIndeterminate && w.dark() {
		return false
	}
	if s.State != fsapi.SessionReady {
		w.t.Fatalf("the session: %+v", s)
	}
	done := 0
	for i := 0; i < len(w.asked) || done < through; i++ {
		if i == len(w.asked) {
			w.asked = append(w.asked, asked{uint64(i + 1), done})
		}
		q, fresh := w.asked[i], w.told[uint64(i+1)].State == 0
		c := w.rename(q.number, script[q.step][0], script[q.step][1])
		out, ok := ask(w, c)
		if !ok { // the process is gone, and nobody hears more than that nothing is known
			w.closure().runs.service.End()
			if out, err = c.Wait(w.t.Context()); err != nil {
				w.t.Fatal(err)
			}
		}
		switch old := w.told[q.number]; {
		case out.State == fsapi.Indeterminate && w.dark():
			return false
		case !fresh && !reflect.DeepEqual(old, out):
			w.t.Fatalf("the answer of request %d changed:\nold %+v\nnew %+v", q.number, old, out)
		case out.State == fsapi.Aborted && out.Code == fsapi.AuthorityUnavailable && len(w.lineage) > 1 && q.step == done:
			w.aborts++
		case out.State != fsapi.Committed || q.step != done:
			w.t.Fatalf("request %+v: %+v, service %v", q, out, w.closure().runs.service.Err())
		default:
			done++
		}
		w.told[q.number] = out
		if w.dark() {
			return false
		}
	}
	return true
}

// after wants all of the script once: a rename that ran twice, or not, leaves another name.
func (w *powerWorld) after(through int) {
	w.t.Helper()
	if got, want := w.names(), script[through-1][1]; got != want {
		w.t.Fatalf("after %d renames: %q, not %q", through, got, want)
	}
}

// finish: the next life does all of the script and then one more request.
func (w *powerWorld) finish() {
	w.t.Helper()
	if !w.begin() || !w.work(3) {
		w.t.Fatal("the power went without a reason")
	}
	w.after(3)
}

// torn reports that the new authority is refused for A's last frame. Of one that was cut off
// only B could say that A had not acted on it, and B may have lost its RAM too. One that is
// not even the beginning of a frame can be damage of what was synced, whatever B has (Z1).
func (w *powerWorld) torn(both bool) bool {
	w.t.Helper()
	err := w.nodes[roleA].r.Install(w.authority)
	if err == nil {
		return false // the same install again is no other one
	}
	if !errors.Is(err, ErrEarlierData) || !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "doubtful-disk: not read whole") && (!both || !strings.Contains(err.Error(), "was cut off")) {
		w.t.Fatal(err)
	}
	return true
}

// cuts goes over the steps of A at which the power can go, until a life has none left there.
// Each is some ten syncs of one slot or fewer, so every seventh one meets every kind of step,
// and offset gives each variant others. HOMELABFS_ALL_CUTS=1 takes every single one.
func cuts(t *testing.T, offset int, life func(at int) (cut bool)) {
	t.Helper()
	at, step, n := 1+offset%7, 7, 0
	if os.Getenv("HOMELABFS_ALL_CUTS") != "" {
		at, step = 1, 1
	}
	for ; life(at); at += step {
		n++
	}
	t.Logf("%d cuts, the last before step %d", n, at)
	if at < 90 {
		t.Fatal("the cuts do not go through a whole transaction")
	}
}

// A power cut before each sync of A in its first life, with what was not synced lost, kept or
// torn, alone or with B. The order goes on, and each transaction is there once.
func TestRecoverAfterACutAtEachSync(t *testing.T) {
	for i, loss := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
		for _, both := range []bool{false, true} {
			t.Run(fmt.Sprintf("loss %d, B too %v", loss, both), func(t *testing.T) {
				t.Parallel()
				torn, whole := 0, 0
				cuts(t, 2*i, func(at int) bool {
					w := newPowerWorld(t, 90, loss)
					w.power[roleA].at = at
					if w.begin() && w.work(1) {
						return false
					}
					w.cut(both)
					if loss == vfs.Tear && w.torn(both) {
						torn++
						return true
					}
					w.finish()
					whole++
					return true
				})
				if t.Logf("%d times refused for a torn frame", torn); whole == 0 || (torn == 0) == (loss == vfs.Tear) {
					t.Fatalf("%d times recovered, %d times refused", whole, torn)
				}
			})
		}
	}
}

// cutAtMessage cuts A off at the message number at between A and B, before it arrives.
func (w *powerWorld) cutAtMessage(at int) {
	seen, mu, p := 0, sync.Mutex{}, w.power[roleA]
	a, b := w.nodes[roleA].launch.Node, w.nodes[roleB].launch.Node
	w.net.lose.set(func(f transport.Frame) bool {
		if f.Source != a && f.Destination != a || f.Source != b && f.Destination != b {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		if seen++; seen == at {
			p.cut()
		}
		return seen >= at
	})
}

// The same at each message between A and B. What A wrote for it is on the disk then.
func TestRecoverAfterACutAtEachMessage(t *testing.T) {
	for i, both := range []bool{false, true} {
		t.Run(fmt.Sprintf("B too %v", both), func(t *testing.T) {
			t.Parallel()
			cuts(t, 3*i, func(at int) bool {
				w := newPowerWorld(t, 91, vfs.Lose)
				w.cutAtMessage(at)
				if w.begin() && w.work(1) {
					return false
				}
				w.net.lose.set(nil)
				w.cut(both)
				w.finish()
				return true
			})
		})
	}
}

// The successor loses its power too, at each sync of its install, of the run that it goes on
// with and of its next one. The first cut leaves the first rename early, in its middle or late.
// B goes with one of the cuts, both or none: if it dies with the second alone, nothing but the
// copy that the successor kept has what the first A had not synced.
func TestRecoverAfterACutInTheRecovery(t *testing.T) {
	for i, x := range []struct {
		first      int
		one, other bool
	}{{45, false, false}, {75, false, true}, {105, false, true}, {45, true, true}, {75, true, false}, {105, true, true}} {
		t.Run(fmt.Sprintf("first at %d, B too %v and %v", x.first, x.one, x.other), func(t *testing.T) {
			t.Parallel()
			kept := 0
			cuts(t, i+1, func(at int) bool {
				w := newPowerWorld(t, 92, vfs.Lose)
				w.power[roleA].at = x.first
				if w.begin() && w.work(1) {
					t.Fatal("the first life has no such sync")
				}
				w.cut(x.one)
				w.power[roleA].at = at
				if w.begin() && w.work(2) {
					return false
				}
				w.cut(x.other)
				w.finish()
				kept += len(w.kept)
				return true
			})
			if t.Logf("%d copies kept", kept); (kept == 0) != (x.one && x.other) {
				t.Fatal("A did not keep what B alone had")
			}
		})
	}
}

// What the evidence does not prove stays refused by name, and the node has no authority then.
func TestRecoverRefusesWhatItCannotProve(t *testing.T) {
	for _, x := range []struct {
		name string
		want error
		word string
		do   func(*powerWorld)
	}{
		{"nobody hands evidence in", ErrEarlierData, "WAITING(run-evidence)", func(w *powerWorld) { w.hide = func(e *runEvidence) { *e = runEvidence{} } }},
		{"a node's disk is missing", fsapi.Unavailable, "", func(w *powerWorld) { w.hide = func(e *runEvidence) { e.Disks = e.Disks[:2] } }},
		{"A's disk is missing", fsapi.Unavailable, "", func(w *powerWorld) { w.hide = func(e *runEvidence) { e.Disks = e.Disks[1:] } }},
		{"nobody says that B's memory is gone", fsapi.Unavailable, "", func(w *powerWorld) { w.hide = func(e *runEvidence) { e.Ended = e.Ended[:1] } }},
		{"an authority is missing", fsapi.Stale, "does not name", func(w *powerWorld) {
			w.finish()
			w.cut(true)
			w.hide = func(e *runEvidence) { e.Predecessors = e.Predecessors[:1] }
		}},
		{"a file that nobody knows", fsapi.Unavailable, "", func(w *powerWorld) {
			if err := w.disks[roleC].Mkdir(w.t.Context(), "replica-lost-v3", 0o700); err != nil {
				w.t.Fatal(err)
			}
			f, err := w.disks[roleC].Open(w.t.Context(), "replica-lost-v3/note", os.O_CREATE|os.O_RDWR, 0o600)
			if err != nil {
				w.t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				w.t.Fatal(err)
			}
		}},
	} {
		t.Run(x.name, func(t *testing.T) {
			w := newPowerWorld(t, 93, vfs.Lose)
			if !w.begin() || !w.work(1) {
				t.Fatal("dark")
			}
			w.cut(true)
			x.do(w)
			w.lineage = append(w.lineage, w.authority)
			a := w.nodes[roleA].r
			err := a.Install(w.authority)
			if !errors.Is(err, x.want) || !strings.Contains(err.Error(), x.word) || !errors.Is(err, ErrEarlierData) || !errors.Is(a.Ready(), ErrNotReady) {
				t.Fatalf("%v, ready %v", err, a.Ready())
			}
			w.lineage = w.lineage[:len(w.lineage)-1]
			w.hide = nil
			if x.name == "a file that nobody knows" {
				return
			}
			w.finish() // the evidence came
		})
	}
}

// lastFrame is the newest file of A's own journal under the last authority that it had.
func (w *powerWorld) lastFrame() string {
	w.t.Helper()
	last := w.lineage[len(w.lineage)-1]
	hash, err := record.NormalAuthorityHash(last)
	if err != nil {
		w.t.Fatal(err)
	}
	l := &diskLook{root: w.disks[roleA], node: w.nodes[roleA].launch.Node, authorities: w.lineage}
	if err := l.walk(w.t.Context()); err != nil || len(l.streams[hash]) != 1 {
		w.t.Fatalf("%v, %d journals", err, len(l.streams[hash]))
	}
	dir := segment.OriginDirectory(l.streams[hash][0])
	entries, err := readEntries(w.t.Context(), w.disks[roleA], dir)
	if err != nil {
		w.t.Fatal(err)
	}
	entries = slices.DeleteFunc(entries, func(e vfs.Entry) bool { return !strings.HasPrefix(e.Name, "s") })
	return dir + "/" + entries[len(entries)-1].Name
}

// The beginning of a frame at the end of A's journal is a write that nobody acted on. But the
// disk alone cannot tell that from the loss of a frame that was synced: only with what B kept
// does the recovery go on. And with B's copy, but without A's disk, it does not: nobody could
// say then which serials A gave out.
func TestRecoverWithAnEndThatWasCutOff(t *testing.T) {
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprintf("B too %v", both), func(t *testing.T) {
			w := newPowerWorld(t, 96, vfs.Lose)
			if !w.begin() || !w.work(1) {
				t.Fatal("dark")
			}
			w.cut(both)
			f, err := w.disks[roleA].Open(t.Context(), w.lastFrame(), os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(f.Truncate(t.Context(), 100), f.Sync(t.Context()), f.Close()); err != nil {
				t.Fatal(err)
			}
			a := w.nodes[roleA].r
			if both {
				if err := a.Install(w.authority); !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "was cut off") {
					t.Fatal(err)
				}
				return
			}
			w.hide = func(e *runEvidence) { e.Disks = e.Disks[1:] }
			if err := a.Install(w.authority); !errors.Is(err, fsapi.Unavailable) {
				t.Fatalf("without A's disk: %v", err)
			} else {
				t.Log(err)
			}
			w.hide = nil
			w.finish()
		})
	}
}

// The successor's serials go on after every one that was given out. A node that installs the
// authority when A has written under it already recovers the same.
func TestRecoverGoesOnBehindEverySerial(t *testing.T) {
	w := newPowerWorld(t, 97, vfs.Lose)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	last := w.closure().machine.Last()
	w.cut(true)
	if !w.begin() {
		t.Fatal("dark")
	}
	for resumed, deadline := false, time.Now().Add(gcWait); !resumed; { // nobody asks for anything
		if time.Now().After(deadline) {
			t.Fatal("the recovered sessions wait for a client that asks")
		}
		w.closure().drive(t.Context())
		w.net.settle()
		select {
		case <-w.closure().runs.service.Resumed():
			resumed = true
		default:
		}
	}
	if !w.work(2) {
		t.Fatal("dark")
	}
	begins := w.nodes[roleA].r.roles.begins
	if last == nil || begins.base != last.Slot.Serial {
		t.Fatalf("A goes on behind %d, and the last serial was %+v", begins.base, last)
	}
	c := w.nodes[roleC].r.roles
	e, err := w.evidence(t.Context(), w.authority)
	if err != nil {
		t.Fatal(err)
	}
	late, err := c.recoverRuns(t.Context(), c.cfg.Journals.(*SharedJournals).limits, w.authority, e)
	if err != nil || late.base != begins.base || late.history.Baseline() != begins.history.Baseline() {
		t.Fatalf("a node that comes later: %+v, %v", late, err)
	}
}

// An ordinary write in the history is not read yet, so the volume stays refused.
func TestRecoverRefusesAnOrdinaryWrite(t *testing.T) {
	w := newPowerWorld(t, 94, vfs.Lose)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	w.create("three")
	w.cut(true)
	if err := w.nodes[roleA].r.Install(w.authority); !errors.Is(err, fsapi.Unsupported) || !errors.Is(err, ErrEarlierData) {
		t.Fatal(err)
	}
}

// Every node with runs looks at its whole disk before an install, also without the client path
// (E1). B, which has nothing to serve, is refused as A is, and so is data of the same
// authority whose roles are gone. Roles without the look are refused by name.
func TestRunsLookAtTheDiskFirst(t *testing.T) {
	w := newPowerWorld(t, 95, vfs.Lose)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	a := w.nodes[roleA].r
	if _, err := a.roles.begin(t.Context(), w.authority, nil); !errors.Is(err, ErrEarlierData) || !errors.Is(err, fsapi.Stale) || !strings.Contains(err.Error(), "whose roles are gone") {
		t.Fatalf("the same authority again: %v", err)
	}
	if err := a.Install(w.authority); err != nil || w.names() != "two" {
		t.Fatalf("a second install of the running one: %v", err)
	}
	w.cut(true)
	if _, _, _, err := w.nodes[roleB].r.roles.baseline(t.Context(), w.authority); !errors.Is(err, fsapi.Unsupported) || !strings.Contains(err.Error(), "without the look") {
		t.Fatalf("a baseline without the look: %v", err)
	}
	w.hide = func(e *runEvidence) { *e = runEvidence{} }
	copied := fmt.Sprintf("origin-v3/%v", w.authority.Cluster) // B's disk has data of an earlier epoch
	if err := w.disks[roleB].Mkdir(t.Context(), "origin-v3", 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
	if err := w.disks[roleB].Mkdir(t.Context(), copied, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
	f, err := w.disks[roleB].Open(t.Context(), copied+"/leftover", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	for _, role := range []int{roleA, roleB} {
		r := w.nodes[role].r
		if err := r.Install(w.authority); !errors.Is(err, ErrEarlierData) || !strings.Contains(err.Error(), "WAITING(run-evidence)") || !errors.Is(r.Ready(), ErrNotReady) {
			t.Fatalf("role %d: %v", role, err)
		}
	}
}
