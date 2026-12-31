package normalnode

// The attacks of the independent review of the roles of an A that stays (task n15; docs/spec/Takeover/23-a-new-partner.md): the old view, its Machine and
// its producer beside V1, and a mount whose change was held by the gate that ends.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/recovery/survey"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
)

type n15Stopped struct{}

func (n15Stopped) Admit() (func(), error) { return nil, errors.New("stopped") }

// n15Disks reads every own journal without a crash. drop leaves the last frames of a role out.
func n15Disks(w *clientWorld, backend func(int) segment.Backend) (disks []survey.Disk) {
	w.t.Helper()
	for role, n := range w.nodes {
		d := survey.Disk{Reporter: n.launch, Lifetimes: []record.Launch{n.launch}}
		j := survey.Journal{Stream: originStream(w.authority, n.launch.Node, n.r.roles.cfg.Journal)}
		if err := segment.ScanOriginSource(w.t.Context(), backend(role), j.Stream, segment.OriginLimits{}, func(_ record.NormalRef, raw []byte) error {
			j.Frames = append(j.Frames, bytes.Clone(raw))
			return nil
		}); err != nil && !errors.Is(err, fs.ErrNotExist) {
			w.t.Fatal(err)
		}
		if len(j.Frames) > 0 {
			d.Journals = append(d.Journals, j)
		}
		disks = append(disks, d)
	}
	return disks
}

// n15Next is the authority of an A that stays, with C as the partner, and what it begins with.
func n15Next(w *clientWorld, view *nextview.View, before ...record.Hash) (record.NormalAuthority, *succession) {
	a := w.authority
	a.ManifestVersion++
	a.ManifestSHA256 = record.SettingsManifest(w.nodes[roleA].r.roles.cfg.NamelessEnd)
	a.OwnerPartner = w.nodes[roleC].launch
	a.Volumes = slices.Clone(a.Volumes)
	a.Volumes[0].Epoch++
	a.Volumes[0].Configuration = id(byte(93 + len(before)))
	old, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	return a, &succession{hash: ptHash(w.t, a), view: view, limits: w.nodes[roleA].r.roles.cfg.Limits,
		gone: []record.UUID{w.nodes[roleB].launch.Node}, before: append([]record.Hash{old}, before...)}
}

func n15Cut(w *clientWorld) {
	for pair, s := range w.net.b.sessions {
		for _, i := range pair {
			w.nodes[i].r.CloseSession(s)
		}
		delete(w.net.b.sessions, pair)
	}
	w.net.settle()
}

func n15V1(w *clientWorld, a record.NormalAuthority, k *succession) {
	w.t.Helper()
	for _, role := range []int{roleA, roleC} {
		w.nodes[role].r.roles.inherited.Store(k)
		w.nodes[role].r.selfChecked(k.hash)
		if err := w.nodes[role].r.Install(a); err != nil {
			w.t.Fatalf("install at %d: %v", role, err)
		}
	}
	w.authority = a
	w.n15Opens()
}

func (w *clientWorld) n15Opens() {
	w.t.Helper()
	w.ac = w.net.open(roleA, roleC)
}

// The old closure of A is asked everything while the same process becomes the sequencer of the successor, beside its producer.
func TestN15OldRolesBesideV1(t *testing.T) {
	w := newLastWorld(t, 70001)
	w.more(9)
	w.mustPass(w.p)
	w.more(3)
	w.net.settle()
	a := w.nodes[roleA].r
	old := a.roles.closure
	oldHash := old.hash
	stop := make(chan struct{})
	noise := make(chan struct{})
	var side, noisy sync.WaitGroup
	side.Go(func() { // the producer goes on over V1, with the reports of its loop
		for {
			select {
			case <-stop:
				return
			default:
				_ = w.p.timed(t.Context())
			}
		}
	})
	old.serial.mu.Lock()
	old.serial.gate = n15Stopped{} // D3
	old.serial.mu.Unlock()
	n15Cut(w.clientWorld)
	view := built(t, w.input(n15Disks(w.clientWorld, func(i int) segment.Backend { return w.journals[i] }), nil))
	next, k := n15Next(w.clientWorld, view)
	h := record.ControlHeader{Authority: oldHash, Closure: w.authority.Closure, Sender: w.nodes[roleC].launch, Receiver: w.nodes[roleA].launch, Session: w.ac}
	for range 3 {
		noisy.Go(func() {
			for i := 0; ; i++ {
				select {
				case <-noise:
					return
				default:
				}
				op, _ := newCorrelation()
				_ = old.checkHolder(time.Now, time.Nanosecond)
				_ = old.denyLeft()
				_, _ = old.denyStopped(t.Context(), sequencer.Request{Wire: record.Request{Operation: op}, Launch: h.Sender, Session: h.Session}, ErrGateStopped)
				_ = old.cancel(t.Context(), h, record.Cancel{Operation: op})
				_ = old.cancelStopped(t.Context(), h, record.Cancel{Operation: op}, ErrGateStopped)
				old.withdraw(h.Session)
				_ = old.releasePublished()
				_ = a.roles.makesRoom(old)
				_ = a.adminRetirement(nil)
				_ = a.adminLedger()
				_, _ = a.roles.closureFor(oldHash)
				old.view.HalfFull()
				old.view.Ledger()
				old.view.Selected()
				if _, _, _, err := func() (x, y, z int, err error) {
					o, err := old.view.Begin(t.Context())
					if err == nil {
						err = o.Close()
					}
					return 0, 0, 0, err
				}(); err != nil {
					_ = err
				}
				time.Sleep(50 * time.Microsecond)
			}
		})
	}
	time.Sleep(20 * time.Millisecond)
	for try := 0; ; try++ { // a reader for a moment holds the view back: the next try has to go on
		a.roles.inherited.Store(k)
		a.selfChecked(k.hash)
		err := a.Install(next)
		if err == nil {
			t.Logf("installed at try %d", try)
			break
		}
		a.roles.inherited.Store(nil)
		if !errors.Is(err, fsapi.Busy) || try > 200 {
			t.Fatal(try, err)
		}
	}
	w.nodes[roleC].r.roles.inherited.Store(k)
	w.nodes[roleC].r.selfChecked(k.hash)
	if err := w.nodes[roleC].r.Install(next); err != nil {
		t.Fatal(err)
	}
	w.authority = next
	if len(a.roles.held) != 0 || a.roles.closure == nil || a.roles.closure == old || !a.roles.gone[oldHash] || !a.roles.spent[oldHash] {
		t.Fatalf("held %d, gone %v, spent %v", len(a.roles.held), a.roles.gone, a.roles.spent)
	}
	close(noise)
	noisy.Wait()
	w.n15Opens()
	files := contents(view.Inherited().Files)
	if len(files) == 0 {
		t.Fatal("no files")
	}
	for i := range 6 {
		w.writes(roleC, fmt.Sprint("behind ", i))
	}
	close(stop)
	side.Wait()
	w.mustPass(w.p)
	o, _ := w.p.obs, 0
	t.Logf("proven %d, err %v, kept %v, retired %d, newest", o.ProvenCut, o.Err, o.Kept, a.retired.last)
	if got := a.roles.closure.published; got == nil {
		t.Fatal()
	} else if n, ok := got.Newest(); !ok || n.Slot.Serial != 6 || n.Slot.Authority != k.hash || o.ProvenCut > 6 || a.retired.last > 6 {
		t.Fatalf("%+v %+v", n, o)
	}
	// the old authority never comes back
	if err := a.Install(mustOld(w.clientWorld, k)); err == nil {
		t.Fatal("the old authority came back")
	}
}

func mustOld(w *clientWorld, k *succession) record.NormalAuthority {
	a := w.authority
	a.ManifestVersion--
	a.OwnerPartner = w.nodes[roleB].launch
	a.Volumes = slices.Clone(a.Volumes)
	a.Volumes[0].Epoch--
	return a
}

func n15Mount(t *testing.T, seed uint64) (*labMountWorld, *EtcdGate, record.Hash) {
	statedSettings.Store(seed, record.SettingsManifest(false))
	t.Cleanup(func() { statedSettings.Delete(seed) })
	w := newTakeoverMount(t, seed)
	g := &EtcdGate{node: w.hosts[roleC], changed: make(chan struct{})}
	w.nodes[roleC].r.etcdGate = g
	hash := w.nodes[roleC].r.hashNow()
	g.Open(hash)
	return w, g, hash
}

func (w *labMountWorld) n15View() *nextview.View {
	return built(w.t, w.input(n15Disks(w.clientWorld, func(i int) segment.Backend { return w.disks[i] }), nil))
}

// n15First is the first write of the partner, as successorServer.writesFirst: before it nobody can read.
func (w *labMountWorld) n15First() {
	w.net.lose.set(nil)
	if r := w.mount.once(w.t.Context(), fsapi.Cred{}, fsapi.Command{Operation: fsapi.Mkdir, Mount: w.root.Home, Parent: w.root, Name: "first", Mode: 0o755}, nil); r.Code != fsapi.OK {
		w.t.Fatal("the first write", r.Code)
	}
}

// Every kind of change is done, held by the gate that ends, and told behind the successor, once and right. lost: the successor does not have it.
func TestN15MountEveryChangeOverTheEnd(t *testing.T) {
	flags := fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true, Exclusive: true}
	for i, x := range []struct {
		name string
		q    func(w *labMountWorld, f fsapi.ObjectID) fsapi.Command
		attr bool
	}{
		{"create", func(w *labMountWorld, _ fsapi.ObjectID) fsapi.Command {
			return fsapi.Command{Operation: fsapi.Create, Parent: w.root, Name: "n", Mode: 0o644, Flags: flags}
		}, true},
		{"mkdir", func(w *labMountWorld, _ fsapi.ObjectID) fsapi.Command {
			return fsapi.Command{Operation: fsapi.Mkdir, Parent: w.root, Name: "n", Mode: 0o755}
		}, true},
		{"write", func(w *labMountWorld, f fsapi.ObjectID) fsapi.Command {
			return fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("bytes")}
		}, true},
		{"rename", func(w *labMountWorld, _ fsapi.ObjectID) fsapi.Command {
			return fsapi.Command{Operation: fsapi.RenameOp, Parent: w.root, Name: "file", Destination: w.root, DestinationMount: w.root.Home, NewName: "n"}
		}, false},
		{"unlink", func(w *labMountWorld, _ fsapi.ObjectID) fsapi.Command {
			return fsapi.Command{Operation: fsapi.Unlink, Parent: w.root, Name: "file"}
		}, false},
		{"rename to the same object", func(w *labMountWorld, _ fsapi.ObjectID) fsapi.Command {
			return fsapi.Command{Operation: fsapi.RenameOp, Parent: w.root, Name: "file", Destination: w.root, DestinationMount: w.root.Home, NewName: "second"}
		}, false},
	} {
		for _, lost := range []bool{false, true} {
			t.Run(fmt.Sprint(x.name, lost), func(t *testing.T) {
				w, g, hash := n15Mount(t, 91000+uint64(i))
				f := w.file("file")
				w.ok(fsapi.Command{Operation: fsapi.LinkOp, Object: f, Destination: w.root, DestinationMount: w.root.Home, NewName: "second"})
				w.net.settle()
				without := w.n15View()
				w.closesAtRequest(g)
				before := w.published()
				out := w.begins(x.q(w, f))
				w.until("the change", func() bool { return w.published() == before+1 })
				w.waits("closed", out)
				g.End(hash)
				w.waits("ended", out)
				w.net.settle()
				n15Cut(w.clientWorld)
				view := w.n15View()
				if lost {
					view = without
				}
				a1, k1 := n15Next(w.clientWorld, view)
				n15V1(w.clientWorld, a1, k1)
				if x.attr || lost {
					// told with a closed gate only if it needs no attributes
				}
				if x.attr && !lost {
					w.waits("the gate of the successor is closed", out)
				}
				g.Open(k1.hash)
				w.n15First()
				r := w.told("the change", out)
				want := fsapi.OK
				if lost {
					want = fsapi.IO
				}
				if r.Code != want || r.Code == fsapi.OK && x.attr && r.Attr == nil {
					t.Fatalf("told %v %+v, want %v", r.Code, r.Attr, want)
				}
				if n := w.clients[roleC].open.Load(); n != 0 || w.mount.Failed() != lost {
					t.Fatalf("open %d failed %v", n, w.mount.Failed())
				}
				if !lost {
					if r := w.syncDir(); r.Code != fsapi.OK {
						t.Fatal("sync", r.Code)
					}
				}
			})
		}
	}
}

// Two takeovers in a row during one wait: the second gate ends too, with another change held in it.
func TestN15TwoTakeoversInOneWait(t *testing.T) {
	w, g, hash := n15Mount(t, 91100)
	f := w.file("file")
	w.net.settle()
	w.closesAtRequest(g)
	before := w.published()
	first := w.begins(fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("bytes")})
	w.until("the change", func() bool { return w.published() == before+1 })
	w.waits("closed", first)
	g.End(hash)
	w.waits("ended", first)
	w.net.settle()
	n15Cut(w.clientWorld)
	v1 := w.n15View()
	a1, k1 := n15Next(w.clientWorld, v1)
	n15V1(w.clientWorld, a1, k1)
	w.waits("under a closed gate", first)
	g.End(k1.hash)
	w.waits("under the second one, which ended", first)
	// nothing was written under a1: the view of the next one is that of the first over an empty history, which Build cannot make here; so only the files count
	a2, k2 := n15Next(w.clientWorld, v1, hash)
	n15Cut(w.clientWorld)
	for _, role := range []int{roleA, roleC} {
		w.nodes[role].r.roles.inherited.Store(k2)
		w.nodes[role].r.selfChecked(k2.hash)
		if err := w.nodes[role].r.Install(a2); err != nil {
			t.Fatal(role, err)
		}
	}
	w.authority = a2
	w.n15Opens()
	w.waits("the third gate is closed", first)
	g.Open(k2.hash)
	w.n15First()
	if r := w.told("the write", first); r.Code != fsapi.OK || r.Count != 5 {
		t.Fatalf("%+v", r)
	}
	if n := w.clients[roleC].open.Load(); n != 0 || w.mount.Failed() {
		t.Fatal(n)
	}
	if len(w.nodes[roleA].r.roles.held) != 0 {
		t.Fatal("held")
	}
}

// V1 fails once after the old view was let go, at each place, and the next try has all of it.
func TestN15V1FailsAndComesAgain(t *testing.T) {
	w := newLastWorld(t, 70003)
	w.more(5)
	w.net.settle()
	n15Cut(w.clientWorld)
	view := built(t, w.input(n15Disks(w.clientWorld, func(i int) segment.Backend { return w.journals[i] }), nil))
	next, k := n15Next(w.clientWorld, view)
	r := w.nodes[roleA].r
	good := r.roles.cfg.Journals
	r.roles.cfg.Journals = n15NoJournal{}
	r.roles.inherited.Store(k)
	err := r.Install(next)
	r.roles.inherited.Store(nil)
	if !errors.Is(err, errN15) {
		t.Fatal(err)
	}
	r.roles.cfg.Journals = good
	if len(r.roles.held) != 0 || r.roles.closure != nil {
		t.Fatalf("held %d", len(r.roles.held))
	}
	if err := r.Install(w.authority); !errors.Is(err, fsapi.Busy) { // the old one again
		t.Fatalf("the old one: %v", err)
	}
	other := next
	other.Volumes = slices.Clone(next.Volumes)
	other.Volumes[0].Configuration = id(77)
	if err := r.Install(other); !errors.Is(err, errGone) {
		t.Fatalf("one that came of no takeover: %v", err)
	}
	n15V1(w.clientWorld, next, k)
	w.writes(roleC, "behind")
	// the same again: the closure stays, with its claims
	cl := r.roles.closure
	if err := r.Install(next); err != nil || r.roles.closure != cl || len(cl.view.Claims()) != 1 {
		t.Fatal(err)
	}
	// uninstalled and once more: its own claims hold it
	r.mu.Lock()
	r.resetRolesLocked(record.Hash{})
	r.mu.Unlock()
	if err := r.Install(next); !errors.Is(err, errHeld) {
		t.Fatalf("a second view of the successor: %v", err)
	}
}

var errN15 = errors.New("n15")

type n15NoJournal struct{}

func (n15NoJournal) Open(context.Context, record.OriginStream) (s origin.Source, next uint64, err error) {
	return nil, 0, errN15
}

// A reader that is still in the old view holds V1 back. The try fails closed, and the next one behind the reader goes on, with the budget whole.
func TestN15AReaderHoldsV1(t *testing.T) {
	w := newLastWorld(t, 70004)
	w.more(4)
	w.net.settle()
	r := w.nodes[roleA].r
	old := r.roles.closure
	o, err := old.view.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	n15Cut(w.clientWorld)
	view := built(t, w.input(n15Disks(w.clientWorld, func(i int) segment.Backend { return w.journals[i] }), nil))
	next, k := n15Next(w.clientWorld, view)
	for range 2 {
		r.roles.inherited.Store(k)
		if err := r.Install(next); !errors.Is(err, errHeld) {
			t.Fatal(err)
		}
		r.roles.inherited.Store(nil)
		if len(r.roles.held) != 1 || len(old.view.Claims()) != 4 {
			t.Fatal("the claims went with a reader in the view")
		}
	}
	if err := r.Install(w.authority); err == nil {
		t.Fatal("the old one")
	}
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	n15V1(w.clientWorld, next, k)
	w.writes(roleC, "behind")
	if len(r.roles.held) != 0 {
		t.Fatal("held")
	}
}

// The end of a pass is told behind the lease, so behind startsOver.
func TestN15ThePassOfTheOldAuthorityEndsBehindStartsOver(t *testing.T) {
	w := newLastWorld(t, 70005)
	w.more(4)
	w.net.settle()
	r := w.nodes[roleA].r
	n15Cut(w.clientWorld)
	view := built(t, w.input(n15Disks(w.clientWorld, func(i int) segment.Backend { return w.journals[i] }), nil))
	next, k := n15Next(w.clientWorld, view)
	began, ended := make(chan struct{}), make(chan struct{})
	turn := w.p.turn
	w.p.turn = func(ctx context.Context) error { close(began); <-ctx.Done(); return ctx.Err() }
	w.p.telling.Lock() // the goroutine of the loop is slow between the lease and passed
	go func() { defer close(ended); _ = w.p.timed(context.Background()) }()
	<-began
	n15V1(w.clientWorld, next, k)
	if err := w.p.failure(); err != nil {
		t.Fatal(err)
	}
	w.p.telling.Unlock()
	<-ended
	w.p.turn = turn
	w.writes(roleC, "behind")
	if err, room := w.p.failure(), r.roles.makesRoom(r.roles.closure); err != nil || !room {
		t.Fatalf("under the successor: %v, makes room %v", err, room)
	}
}

// A sync that A did, held by the gate that ends.
func TestN15ASyncOverTheEnd(t *testing.T) {
	w, g, hash := n15Mount(t, 91200)
	w.file("file")
	w.net.settle()
	w.net.lose.set(func(transport.Frame) bool { g.Close(); return false })
	out := w.begins(fsapi.Command{Operation: fsapi.Sync, Object: w.root, Durability: fsapi.DirectoryDurability})
	w.waits("closed", out)
	g.End(hash)
	w.waits("ended", out)
	w.net.lose.set(nil)
	w.net.settle()
	n15Cut(w.clientWorld)
	a1, k1 := n15Next(w.clientWorld, w.n15View())
	n15V1(w.clientWorld, a1, k1)
	w.waits("closed again", out)
	g.Open(k1.hash)
	w.n15First()
	if r := w.told("the sync", out); r.Code != fsapi.OK || w.mount.Failed() || w.clients[roleC].open.Load() != 0 {
		t.Fatal(r.Code)
	}
}
