package normalnode

// The report of a real node behind its answers (task ad5, T8): when it may make one, and what it tells its promise floor.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// sealReport and forwardReport are the work of S1 and S2 without the door, which a controller has to pass (AskReport).
func (n *Node) sealReport(ctx context.Context, p record.TransitionPromise) (SealedReport, error) {
	r, done, err := n.reportFor(ctx, p)
	if err != nil {
		return SealedReport{}, err
	}
	defer done()
	return r.seal(ctx)
}

func (n *Node) forwardReport(ctx context.Context, p record.TransitionPromise, frames [][]byte) (Forwarded, error) {
	r, done, err := n.reportFor(ctx, p)
	if err != nil {
		return Forwarded{}, err
	}
	defer done()
	return r.forward(ctx, frames)
}

func (h *heldNode) promiseBody(raw []byte) record.TransitionPromise {
	h.t.Helper()
	p, err := record.DecodeTransitionPromise(raw)
	if err != nil {
		h.t.Fatal(err)
	}
	return p
}

// again is the next launch of the node on the same disks, with a journal of its own.
func (u *unopened) again(journal byte) {
	u.t.Helper()
	if err := u.n.Close(); err != nil {
		u.t.Fatal(err)
	}
	u.n = u.start()
	u.opens(journal)
}

// opens gives the node its catch-up, and the launch whose work newUnopened left its start in the control directory.
func (u *unopened) opens(journal byte) {
	u.t.Helper()
	dir := filepath.Join(u.cfg.ControlDir, "incarnations")
	self := u.n.repl.local.Incarnation.String()
	raw, err := os.ReadFile(filepath.Join(dir, self+".json"))
	u.must(err)
	u.must(os.WriteFile(filepath.Join(dir, id(21).String()+".json"), []byte(strings.ReplaceAll(string(raw), self, id(21).String())), 0o600))
	u.c = &CatchUp{self: u.n.repl.local, repl: u.n.repl, roles: RoleConfig{Journal: id(journal)}, journals: NewSharedJournals(u.disk, trimLimits)}
	u.n.journal = u.disk
	u.n.catchUp.Store(u.c)
}

func (u *unopened) promises(p record.TransitionPromise) {
	u.t.Helper()
	if r, err := u.n.Promises().Promise(u.t.Context(), u.auth, p, u.grants); err != nil || r.Outcome != promise.Accepted {
		u.t.Fatal(r, err)
	}
}

// writes are the calls that would change the journal disk, since the last time.
func (u *unopened) wrote() []string {
	out := u.disk.writes
	u.disk.writes = nil
	return out
}

// A node that was started again behind its answers has one report for its attempt, over all of its later launches, and
// none before it promised that attempt or for another one.
func TestANodeReportsForTheAttemptThatItPromised(t *testing.T) {
	u := newUnopened(t)
	u.opens(65)
	p := u.promiseBody(u.promise(5))
	early := func(when string, p record.TransitionPromise) {
		t.Helper()
		if _, err := u.n.sealReport(t.Context(), p); !errors.Is(err, ErrReportEarly) {
			t.Fatalf("%s: %v", when, err)
		}
		if w := u.wrote(); len(w) != 0 {
			t.Fatalf("%s: it wrote %q", when, w)
		}
	}
	u.wrote()
	early("before the promise", p)
	u.promises(p)
	early("another attempt", u.promiseBody(u.promiseOf(id(95), 5, u.auth.RegistryRevision)))
	early("a later one", u.promiseBody(u.promise(6)))
	out, err := u.n.sealReport(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	if through, ok := out.Set.Through(u.own); out.Set.Unknown() || !ok || through != u.next-1 || out.Set.Reporter() != u.n.repl.local {
		t.Fatalf("%d of %d, %+v", through, u.next-1, out.Report.Disk.Mark)
	}
	last := out.Set.Records[len(out.Set.Records)-1]
	if !last.LostRAM || last.Continuity {
		t.Fatal("a node that was started again says that it kept its RAM")
	}
	if n := len(out.Report.Disk.Statements); n < 6 { // each frame of a copy says that its origin had it
		t.Fatalf("%d statements for the copies", n)
	}
	u.again(66)
	u.wrote()
	next, err := u.n.sealReport(t.Context(), p)
	if err != nil || !slices.Equal(next.Set.Refs, out.Set.Refs) {
		t.Fatal("a later launch reports anew: ", err)
	}
	for _, w := range u.wrote() {
		if filepath.Ext(w) == ".hfsn" && w[:4] != "open" { // a sync opens it for writing and changes nothing
			t.Errorf("a repeat: %s", w)
		}
	}
}

func TestNoReportWithoutTheKeyOrInAnEmergency(t *testing.T) {
	h := newHeldNode(t, nil)
	if _, err := h.start().sealReport(t.Context(), h.promiseBody(h.promise(5))); !errors.Is(err, ErrNoTakeover) {
		t.Fatal(err)
	}
	u := newUnopened(t)
	u.opens(65)
	p := u.promiseBody(u.promise(5))
	u.promises(p)
	u.n.emergencyBarred = func() error { return ErrEmergencyActive }
	if _, err := u.n.sealReport(t.Context(), p); !errors.Is(err, ErrEmergencyActive) {
		t.Fatal(err)
	}
	if _, err := u.n.forwardReport(t.Context(), p, nil); !errors.Is(err, ErrEmergencyActive) {
		t.Fatal(err)
	}
}

// A copy with a trace of a loss is a mark on the report, not a refusal.
func TestALostCopyMarksTheReportOfANode(t *testing.T) {
	u := newUnopened(t)
	u.opens(65)
	p := u.promiseBody(u.promise(5))
	u.promises(p)
	u.write(filepath.Join(u.dir, receiver.LostRoot, "note"), []byte("x"))
	out, err := u.n.sealReport(t.Context(), p)
	if err != nil || !out.Set.Unknown() {
		t.Fatal(err)
	}
}

// The journal that a report is in knows of its promise. A control directory that was put back to before it does not,
// and the floor is quarantined at the next start; so is one that has another promise at the same counters.
func TestAControlDirectoryThatWasPutBack(t *testing.T) {
	for name, other := range map[string]bool{"without the promise": false, "with another one": true} {
		t.Run(name, func(t *testing.T) {
			u := newUnopened(t)
			u.opens(65)
			before := t.TempDir()
			u.must(os.CopyFS(before, os.DirFS(u.cfg.ControlDir)))
			p := u.promiseBody(u.promise(5))
			u.promises(p)
			if _, err := u.n.sealReport(t.Context(), p); err != nil {
				t.Fatal(err)
			}
			u.must(u.n.Close())
			u.must(os.RemoveAll(u.cfg.ControlDir))
			u.must(os.CopyFS(u.cfg.ControlDir, os.DirFS(before)))
			u.private()
			u.n = u.start()
			u.opens(66)
			if other {
				u.promises(u.promiseBody(u.promiseOf(id(95), 5, u.auth.RegistryRevision)))
			}
			if err := u.n.promises.Shut(u.auth); errors.Is(err, promise.ErrQuarantined) {
				t.Fatal("before it read its journals")
			}
			stream, err := u.n.streamPromises(t.Context(), u.auth)
			if err != nil || len(stream) == 0 {
				t.Fatal(stream, err)
			}
			if other { // a floor that is known already is not asked for again; the next start asks
				u.must(u.n.Close())
				u.n = u.startWith(u.disk)
			} else {
				_ = u.n.completeFloor(t.Context(), u.auth)
			}
			if err := u.n.promises.Shut(u.auth); !errors.Is(err, promise.ErrQuarantined) {
				t.Fatalf("the floor: %v", err)
			}
			if _, err := u.n.sealReport(t.Context(), p); !errors.Is(err, promise.ErrQuarantined) && !errors.Is(err, errNoLedger) {
				t.Fatal(err)
			}
		})
	}
}

// private gives a copy of the control directory the modes that a node wants.
func (h *heldNode) private() {
	h.t.Helper()
	err := filepath.WalkDir(h.cfg.ControlDir, func(name string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Chmod(name, 0o700)
		}
		return os.Chmod(name, 0o600)
	})
	if err != nil {
		h.t.Fatal(err)
	}
}

// startWith is a start that has its journal root before it looks for its floor, as in the daemon.
func (h *heldNode) startWith(journal segment.Backend) *Node {
	h.t.Helper()
	h.grants.say(errAway)
	n := h.start()
	n.journal = journal
	h.grants.say(nil)
	_ = n.completeFloor(h.t.Context(), h.auth)
	return n
}

// reservedAt is etcd with one attempt that reserved every volume at these counters, or with none, or away.
type reservedAt struct {
	*attemptsOver
	attempt  record.UUID
	counters uint64
	mu       sync.Mutex // the watch of the node asks beside the test
	err      error
	reads    atomic.Int64 // under asksForFloor only: the watch reads too, when it likes
}

// asksForFloor marks the context of the test's own completeFloor.
type asksForFloor struct{}

// says is what etcd answers from now on, beside the watch of a node that runs.
func (r *reservedAt) says(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.err = err
}

func (r *reservedAt) GetReservation(ctx context.Context, v fsapi.UUID) (coord.ReservationRecord, error) {
	if ctx.Value(asksForFloor{}) != nil {
		r.reads.Add(1)
	}
	r.mu.Lock()
	err := r.err
	r.mu.Unlock()
	if err != nil {
		return coord.ReservationRecord{}, err
	}
	for _, nv := range r.auth.Volumes {
		if nv.Volume == v {
			return coord.ReservationRecord{Reservation: coord.Reservation{Volume: v, Attempt: r.attempt,
				History: cluster.History{Generation: nv.Generation, Configuration: id(77), Epoch: r.counters, CoordinatorTerm: r.counters}}}, nil
		}
	}
	return coord.ReservationRecord{}, coord.ErrNotFound
}

// An own journal that cannot be read may name a promise, but only of an attempt that etcd knows. If there was one above
// the authority the floor stays incomplete under a name of its own; if etcd does not say, it waits for etcd.
func TestAFloorBesideAnUnreadableJournal(t *testing.T) {
	for name, c := range map[string]struct {
		counters uint64
		err      error
		floor    string
	}{
		"no attempt":        {err: coord.ErrNotFound, floor: FloorComplete},
		"the one before":    {counters: 1, floor: FloorComplete},
		"an attempt":        {counters: 5, floor: FloorOwnJournal},
		"etcd away":         {err: errAway, floor: FloorWaiting},
		"etcd denies":       {err: errDenied, floor: FloorDenied},
		"etcd is damaged":   {err: errors.New("invalid stored closure reservation"), floor: FloorUnreadable},
		"no client to etcd": {err: errNoGrants, floor: FloorWaiting},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUnopened(t)
			u.must(u.n.Close())
			u.flip(u.at(u.own, 1))
			etcd := &reservedAt{attemptsOver: &attemptsOver{u.heldNode}, attempt: id(91), counters: c.counters, err: c.err}
			u.cfg.Replication.Takeover.Attempts = etcd
			n := u.startWith(u.disk)
			ctx := context.WithValue(t.Context(), asksForFloor{}, true)
			err := n.completeFloor(ctx, u.auth)
			n.takeover.hold(HeldStartupFloor, err, err)
			s := n.AdminNotInstalled()
			if s.Floor != c.floor || (err == nil) != (c.floor == FloorComplete) || err != nil && !errors.Is(err, ErrPromiseStartup) {
				t.Fatalf("floor %s, %v", s.Floor, err)
			}
			if err := n.promises.Closed(u.auth); errors.Is(err, promise.ErrIncomplete) != (c.floor != FloorComplete) {
				t.Fatal(err)
			}
			if _, floor := n.floorOf(u.auth, u.auth.Volumes[0]); floor != c.floor {
				t.Fatalf("the plan says %s", floor)
			}
			if c.floor == FloorOwnJournal && (!strings.Contains(s.Needs, "Put the one file") || strings.Contains(s.Needs, "etcd") || !strings.Contains(err.Error(), u.own.Journal.String())) {
				t.Fatalf("%s: %v", s.Needs, err)
			}
			if c.floor == FloorWaiting && c.err == errAway && s.WaitingSince == "" {
				t.Fatalf("%+v", s)
			}
			if c.err == nil {
				return
			}
			etcd.says(coord.ErrNotFound) // it answers now
			if err := n.completeFloor(ctx, u.auth); err != nil {
				t.Fatal(err)
			}
			reads := etcd.reads.Load() // none if startWith had the answer already
			if err := n.completeFloor(ctx, u.auth); err != nil || (reads == 0) != (c.floor == FloorComplete) || etcd.reads.Load() != reads {
				t.Fatalf("%v, asked %d times, and then %d", err, reads, etcd.reads.Load())
			}
		})
	}
}

// A promise in a journal that reads counts beside one that does not.
func TestAPromiseBesideAnUnreadableJournal(t *testing.T) {
	u := newUnopened(t)
	u.opens(65)
	before := t.TempDir()
	u.must(os.CopyFS(before, os.DirFS(u.cfg.ControlDir)))
	p := u.promiseBody(u.promise(5))
	u.promises(p)
	if _, err := u.n.sealReport(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	u.must(u.n.Close())
	u.flip(u.at(u.own, 1))
	u.cfg.Replication.Takeover.Attempts = &reservedAt{attemptsOver: &attemptsOver{u.heldNode}, attempt: p.Transition, counters: 5}
	n := u.startWith(u.disk) // the control directory has the promise of the attempt, so it is no other
	if _, floor := n.floorOf(u.auth, u.auth.Volumes[0]); floor != FloorComplete {
		t.Fatal(floor, n.completeFloor(t.Context(), u.auth))
	}
	u.must(n.Close())
	u.must(os.RemoveAll(u.cfg.ControlDir))
	u.must(os.CopyFS(u.cfg.ControlDir, os.DirFS(before)))
	u.private()
	n = u.startWith(u.disk)
	if err := n.promises.Shut(u.auth); !errors.Is(err, promise.ErrQuarantined) {
		t.Fatal(err)
	}
}

// A node that lives, stopped by the steps of the attempt, reports too, and says that it lost no RAM. While a right of
// it is not stopped it makes no report.
func TestAStoppedNodeThatLivesReports(t *testing.T) {
	for _, role := range []int{roleA, roleC} {
		h, n, _ := servesOn(t, role)
		js := n.repl.roles.cfg.Journals.(*SharedJournals)
		n.journal = js.backend
		n.catchUp.Store(&CatchUp{self: n.repl.local, repl: n.repl, roles: n.repl.roles.cfg, journals: js})
		own := originStream(h.auth, id(2), n.repl.roles.cfg.Journal)
		j, err := js.Journal(t.Context(), own)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := j.Append(t.Context(), ownFrameOf(t, own, j.Next(), n.repl.local)); err != nil {
			t.Fatal(err)
		}
		work := j.Next() - 1
		p := h.promiseBody(h.promise(5))
		if _, err := n.sealReport(t.Context(), p); !errors.Is(err, ErrReportEarly) {
			t.Fatalf("role %d, while it serves: %v", role, err)
		}
		h.closes(n, 0)
		out, err := n.sealReport(t.Context(), p)
		if err != nil {
			t.Fatalf("role %d: %v", role, err)
		}
		last := out.Set.Records[len(out.Set.Records)-1]
		if through, _ := out.Set.Through(own); through != work || last.LostRAM || !last.Continuity || last.State != 3 {
			t.Fatalf("role %d: up to %d of %d, %+v", role, through, work, last)
		}
		if _, err := j.Append(t.Context(), ownFrameOf(t, own, j.Next(), n.repl.local)); !errors.Is(err, segment.ErrWorkEnded) {
			t.Fatalf("role %d: work behind the report: %v", role, err)
		}
		if again, err := n.sealReport(t.Context(), p); err != nil || !slices.Equal(again.Set.Refs, out.Set.Refs) {
			t.Fatalf("role %d: %v", role, err)
		}
	}
}

// B is started many times before an authority names one of its launches. As long as that launch lives it can say that it
// accepted nothing of A's own clients, which is what stands for a lost A. Of another node nobody asks that.
func TestThePartnerThatLivesKeptItsRAM(t *testing.T) {
	for _, role := range []int{roleB, roleC} {
		h, n, _ := servesOn(t, role)
		js := n.repl.roles.cfg.Journals.(*SharedJournals)
		n.journal = js.backend
		n.catchUp.Store(&CatchUp{self: n.repl.local, repl: n.repl, roles: n.repl.roles.cfg, journals: js})
		own := originStream(h.auth, id(2), n.repl.roles.cfg.Journal)
		j, err := js.Journal(t.Context(), own)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := j.Append(t.Context(), ownFrameOf(t, own, j.Next(), n.repl.local)); err != nil {
			t.Fatal(err)
		}
		starts := filepath.Join(h.cfg.ControlDir, "incarnations")
		raw, err := os.ReadFile(filepath.Join(starts, n.repl.local.Incarnation.String()+".json"))
		if err == nil {
			err = os.WriteFile(filepath.Join(starts, id(64).String()+".json"), raw, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
		p := h.promiseBody(h.promise(5))
		h.closes(n, 0)
		out, err := n.sealReport(t.Context(), p)
		if err != nil || len(out.Set.Records) != 2 {
			t.Fatalf("role %d: %v, %d records", role, err, len(out.Set.Records))
		}
		if before, now := out.Set.Records[0], out.Set.Records[1]; !before.LostRAM || now.LostRAM != (role != roleB) || now.Origin != n.repl.local {
			t.Fatalf("role %d: before %+v, now %+v", role, before, now)
		}
	}
}

// A partner that never had a right accepted nothing. To call its RAM lost would be a word against A that nothing stands for.
func TestAPartnerThatNeverServedLostNoRAM(t *testing.T) {
	u := newUnopened(t)
	u.opens(65)
	p := u.promiseBody(u.promise(5))
	for _, partner := range []bool{false, true} {
		a := u.auth
		if a.OwnerPartner = u.auth.Sequencer; partner {
			a.OwnerPartner = u.n.repl.local
		}
		r, err := u.n.newReport(t.Context(), a, p, false)
		if err != nil || r.lostRAM == partner {
			t.Fatalf("partner %t: %+v, %v", partner, r, err)
		}
	}
}

// The promise alone stops nothing that began before: a right that no step stopped holds the report back, and then the
// work that still runs under it.
func TestAReportWaitsForWhatRuns(t *testing.T) {
	h, n, _ := servesOn(t, roleC)
	js := n.repl.roles.cfg.Journals.(*SharedJournals)
	n.catchUp.Store(&CatchUp{self: n.repl.local, repl: n.repl, roles: n.repl.roles.cfg, journals: js})
	own := originStream(h.auth, id(2), n.repl.roles.cfg.Journal)
	if _, err := js.Journal(t.Context(), own); err != nil {
		t.Fatal(err)
	}
	rights, err := n.rightsUnder(h.auth, h.hash())
	if err != nil || len(rights) == 0 {
		t.Fatal(err)
	}
	done, err := rights[0].Admit()
	if err != nil {
		t.Fatal(err)
	}
	p := h.promiseBody(h.promise(5))
	if r, err := n.Promises().Promise(t.Context(), h.auth, p, h.grants); err != nil || r.Outcome != promise.Accepted {
		t.Fatal(r, err)
	}
	if _, err := n.sealReport(t.Context(), p); !errors.Is(err, ErrReportEarly) {
		t.Fatal(err)
	}
	for _, r := range rights {
		r.Stop()
	}
	short, end := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer end()
	if _, err := n.sealReport(short, p); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("beside work that runs: %v", err)
	}
	done()
	if _, err := n.sealReport(t.Context(), p); err != nil {
		t.Fatal(err)
	}
}
