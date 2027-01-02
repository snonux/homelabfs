//go:build linux

package daemoncli

// The independent review of or3, snapshot sets with transactions: three real daemons and a real etcd.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/rollback"
	"git.buetow.org/homelabfs/internal/vfs"
)

// rvNames is what clients asked for and what they were told, by the name before a move. A name in told was answered.
type rvNames struct {
	mu          sync.Mutex
	asked, told map[string]bool
	moving      map[string]string // asked to move
	moved       map[string]string // told that it is moved
}

func (n *rvNames) put(m map[string]bool, name string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	m[name] = true
}

func (n *rvNames) copy() *rvNames {
	n.mu.Lock()
	defer n.mu.Unlock()
	return &rvNames{asked: maps.Clone(n.asked), told: maps.Clone(n.told), moving: maps.Clone(n.moving), moved: maps.Clone(n.moved)}
}

// between: the set has each change that was told before its cut, none that was asked for after it, and each move whole.
func (n *rvNames) between(t *testing.T, id byte, got map[string]bool, after *rvNames) {
	t.Helper()
	to := map[string]bool{}
	for from, name := range after.moving {
		to[name] = true
		if got[from] && got[name] {
			t.Errorf("set %x has both %s and %s", id, from, name)
		}
		if n.moved[from] != "" && !got[name] {
			t.Errorf("set %x lacks the move of %s, which was told before its cut", id, from)
		}
	}
	for from := range n.told {
		if !got[from] && !got[after.moving[from]] {
			t.Errorf("set %x lacks %s, which was told before its cut", id, from)
		}
	}
	for name := range got {
		if !after.asked[name] && !to[name] && !strings.HasPrefix(name, "file ") {
			t.Errorf("set %x has %s, which nobody asked for before its cut", id, name)
		}
	}
}

// Sets are taken while clients of B and C write and sync and others move files. Each has all that was told at the time of its cut, and no
// part of anything else. The starts go on behind them: the volume takes many more changes than a view holds.
func TestRvTxnSetsUnderLoad(t *testing.T) {
	besideTheBarrier(t)
	l := newTxnLab(t, func(o *serveOptions) { // as with a mount, so that the journals have the record of a Sync too
		before := o.assemble
		o.assemble = func(c Config, disk *vfs.OS, r *normalnode.ReplicationConfig) {
			if before != nil {
				before(c, disk, r)
			}
			r.Client.Barriers = true
		}
	})
	s := &txnSets{l.sets(), l}
	s.makes(3, 1, 2)
	syncs := atomic.Int64{}
	n := &rvNames{asked: map[string]bool{}, told: map[string]bool{}, moving: map[string]string{}, moved: map[string]string{}}
	ctx, cancel := context.WithCancel(t.Context())
	var work sync.WaitGroup
	var pause sync.RWMutex // while the directories of a set are copied: a copy of a live one is no snapshot
	late := func(err error) bool {
		return errors.Is(err, fsapi.Unavailable) || errors.Is(err, fsapi.Busy) || inDoubt(err)
	}
	moves := make(chan string, 1024)
	for _, m := range []int{1, 2} {
		root := s.s.c.root(m)
		file := s.s.c.must(m, fsapi.Command{Operation: fsapi.Lookup, Parent: root, Name: "file 0", Unreferenced: true}).Attr.Object
		work.Go(func() {
			for i := 0; ctx.Err() == nil; i++ {
				name := fmt.Sprintf("w%d-%d", m, i)
				pause.RLock()
				if i >= 16 { // a view of the lab has room for 64 objects
					_, err := s.s.c.call(m, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(name)})
					if err != nil && !late(err) {
						t.Errorf("%s: %v", name, err)
					}
					pause.RUnlock()
					time.Sleep(10 * time.Millisecond)
					continue
				}
				n.put(n.asked, name)
				for ctx.Err() == nil {
					_, err := s.s.c.call(m, clientRoot, createCommand(root, name))
					if err == nil || errors.Is(err, fsapi.Exists) {
						n.put(n.told, name)
						if i%3 == 0 {
							moves <- name
						}
						break
					}
					if !late(err) {
						t.Errorf("%s: %v", name, err)
						pause.RUnlock()
						return
					}
					pause.RUnlock()
					time.Sleep(5 * time.Millisecond)
					pause.RLock()
				}
				if i%2 == 0 {
					if _, err := s.s.c.call(m, clientRoot, fsapi.Command{Operation: fsapi.Sync, Object: root, Durability: fsapi.DirectoryDurability}); err == nil {
						syncs.Add(1)
					} else if !late(err) {
						t.Errorf("a sync at %d: %v", m, err)
					}
				}
				pause.RUnlock()
				time.Sleep(120 * time.Millisecond)
			}
		})
	}
	service := s.x.x.service()
	var mover sync.WaitGroup
	mover.Go(func() {
		for from := range moves {
			to := "moved-" + from
			n.mu.Lock()
			n.moving[from] = to
			n.mu.Unlock()
			s.x.x.number++
			q := s.x.x.request(s.x.x.number, from, to)
			for {
				out, err := service.Execute(q).Wait(t.Context())
				if err != nil {
					t.Error(err)
					return
				}
				if out.State == fsapi.Committed {
					n.mu.Lock()
					n.moved[from] = to
					n.mu.Unlock()
					break
				}
				if out.Claimed || out.Code != fsapi.AuthorityUnavailable && out.Code != fsapi.ResourceLimit {
					t.Errorf("%s: %+v", from, out)
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
	})
	stop := sync.OnceFunc(func() { cancel(); work.Wait(); close(moves); mover.Wait() })
	defer stop()
	for id := byte(0xe1); id < 0xe5; id++ {
		time.Sleep(700 * time.Millisecond)
		set := s.s.set(id)
		s.s.hold(set.id, s.s.auth) // until HELD
		at := n.copy()
		time.Sleep(100 * time.Millisecond)
		if now := n.copy(); len(now.told) > len(at.told)+2 || len(now.moved) > len(at.moved)+1 { // an answer can be on its way to this test
			t.Errorf("set %x: %d and %d answers under a held gate", id, len(now.told)-len(at.told), len(now.moved)-len(at.moved))
		}
		pause.Lock()
		time.Sleep(time.Second)
		for _, e := range s.s.allow.Entries {
			if err := set.ack(e); err != nil {
				t.Fatal(err)
			}
		}
		pause.Unlock()
		if st := s.s.awaitPhase(set.id, "RELEASED"); *st.Outcome != "CAPTURED" {
			t.Fatalf("%+v", st)
		}
		_, in := set.toCheck()
		got := restoredRoot(set.view(in))
		at.between(t, id, got, n.copy())
		t.Logf("set %x: %d names, %d told, %d moved, %d syncs", id, len(got), len(at.told), len(at.moved), syncs.Load())
		s.discards(id, "CAPTURED")
	}
	stop()
	last := s.x.changes("file 1", 150)
	s.x.x.shows(1, last, "149")
	s.rests()
	s.s.set(0xe6).captured()
}

// rests waits until no old journal file goes any more behind the changes: a copy of a live directory is no snapshot.
func (s *txnSets) rests() {
	s.t.Helper()
	files := func() (out []string) {
		for _, c := range s.x.configs {
			_ = filepath.WalkDir(c.ControlDir, func(name string, _ fs.DirEntry, err error) error { // one that goes meanwhile is a change too
				out = append(out, name)
				return nil
			})
		}
		return out
	}
	began, last, since := time.Now(), files(), time.Now()
	s.x.p.await("the end of the trims", func() bool {
		if now := files(); !slices.Equal(now, last) {
			last, since = now, time.Now()
		}
		return time.Since(since) > 2*time.Second
	})
	s.t.Logf("%d files, at rest after %v", len(last), time.Since(began))
}

// Behind a rollback A is lost before anybody wrote. It comes back, the nodes agree on starts for many changes, and then B is lost, which leads.
func TestRvTxnTwoTakeoversBehindARollback(t *testing.T) {
	x, s := goneBack(t, 0x77)
	s.x.p.stop = make(chan struct{})
	s.rvTwoTakeovers(x.want)
}

// A set is held when A is lost. The end of it, which names a frame of the authority before, is in the journal of the next A, that of the first
// write too. The nodes agree on starts over it, and then that A is lost.
func TestRvTxnTwoTakeoversBehindAHeldSet(t *testing.T) {
	s := newTxnSets(t)
	s.makes(7, 1, 2)
	held := s.s.set(0xee)
	s.s.hold(held.id, s.s.auth)
	s.rvTwoTakeovers(s.want)
}

// rvTwoTakeovers loses A, has it back, makes many changes, and loses B. had are the names of now.
func (s *txnSets) rvTwoTakeovers(had map[string]bool) {
	t := s.t
	t.Helper()
	l, p := s.x, s.x.p
	second, copied := l.comesBack()
	l.firstRead(2)
	l.x.at = 1
	l.x.register()
	first := l.moves("file 0", "moved 0")
	for _, name := range copied {
		l.brings(name)
	}
	p.startsOnCopy(0)
	p.await("A under the successor", func() bool { return l.follows(second) })
	name := l.changes("file 1", 150)
	for _, m := range []int{1, 2} {
		p.await("the copy of daemon "+itoa(m)+" at the node that came back", func() bool { return p.behind(m, 0) == 0 })
	}
	l.mu.Lock()
	l.at, l.lost = 0, l.node(1)
	l.mu.Unlock()
	named := []string{"--volume", l.configs[0].VolumeID, "--lost-node", l.configs[1].NodeID, "--authority", hexHash(second)}
	l.stopOne(1)
	r, _, err := l.give(0, "takeover-start", named...)
	if err != nil || r.Attempt == "" {
		t.Fatalf("%+v, %v", r, err)
	}
	l.approves(l.waitsForAPerson(), r.Attempt)
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	p.await("the gate of the third authority", func() bool { return l.serves[0].etcdGate.keeper.Status().State == etcdgate.Open })
	l.firstRead(0)
	l.x.at = 2
	l.x.register()
	l.repeats(1, "file 0", "moved 0", first)
	l.x.shows(0, name, "149")
	l.moves(name, "at last")
	want := maps.Clone(had)
	delete(want, "file 0")
	delete(want, "file 1")
	for _, name := range append(slices.Collect(maps.Keys(want)), "moved 0", "at last", "of the second authority") {
		l.x.must(0, fsapi.Command{Operation: fsapi.Lookup, Parent: l.x.root(0), Name: name, Unreferenced: true})
	}
	for _, name := range []string{"of after the set", "file 7", "file 9"} {
		if _, err := l.x.call(0, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: l.x.root(0), Name: name, Unreferenced: true}); !errors.Is(err, fsapi.NotFound) {
			t.Errorf("%s of after the set: %v", name, err)
		}
	}
}

// Only B is started again under the authority of a rollback. It must not begin with the files of the set once more: what was told since is in
// the journals of A, and a takeover with those has it.
func TestRvTxnBIsStartedAgainBehindARollback(t *testing.T) {
	x, s := goneBack(t, 0x79)
	l := s.x
	s.makes(2, 1, 2)
	first := s.moved("file 0", "moved 0")
	c := l.cold()
	c.goesDown(1)
	c.rises(1, 41)
	time.Sleep(2 * time.Second)
	// As under a first authority: the memory of A is enough for what C writes, and B takes no call.
	_, atC := l.x.call(2, clientRoot, createCommand(l.x.root(2), "without B"))
	if _, err := l.x.call(1, clientRoot, createCommand(l.x.root(2), "at B")); err == nil {
		t.Error("B serves the authority of the rollback again")
	}
	c.goesDown(0)
	named := l.named()
	l.bringsJournals(0, 1, x.hash, named)
	for _, args := range [][]string{nil, {"--stops-recorded"}, {"--cold"}} {
		r, _, err := l.give(2, "takeover-start", append(slices.Clone(named), args...)...)
		t.Logf("%v: %v %v", args, planNamesOf(r.Refused), err)
		if err != nil {
			continue
		}
		l.approvesEach(r.Attempt)
		l.takenOver(r.Attempt)
		l.x.register()
		l.repeats(1, "file 0", "moved 0", first)
		x.has(2)
		if _, err := l.x.call(2, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: l.x.root(2), Name: "without B", Unreferenced: true}); atC == nil && err != nil {
			t.Errorf("a write that C answered without B: %v", err)
		}
		s.moved("file 1", "moved 1")
		x.has(2)
		return
	}
	t.Fatal("no command is taken")
}

// The transaction of an operator was done before the set, and a new file has the old name by then. Behind the rollback its number is not free: the
// same command again must not move the new file (TestTheTransactionCommand), and nobody may hear that it was never asked for.
func TestRvTxnTheCommandBehindARollback(t *testing.T) {
	s := newTxnSets(t)
	s.makes(3, 1, 2)
	c := s.x.x
	c.file(1, "a", "the first")
	c.did(0, admin.TransactionCommitted, "", 1, "rename", "--replace", "/a", "/c")
	c.file(1, "a", "the second")
	s.want["a"], s.want["c"] = true, true
	x := rollingOf(s.snapshotLab, func(*snapshotLab) {})
	x.ready(0x7b)
	x.makes(1, 2)
	c.shows(2, "c", "the first")
	if got, err := c.commands(0, 1, "status"); err == nil && got.Reason == "never_asked" {
		t.Errorf("transaction 1, whose rename the set has: %+v", got)
	}
	got, err := c.commands(0, 1, "rename", "--replace", "/a", "/c")
	t.Logf("the same command again: %+v, %v", got, err)
	c.shows(2, "a", "the second")
	c.shows(2, "c", "the first")
}

// Each received control directory has damaged notes of other starts beside that of the set. Which one is read first is up to the file system.
func TestRvTxnDamageBesideTheStartOfTheSet(t *testing.T) {
	s := newTxnSets(t)
	s.makes(6, 1, 2)
	held := s.s.set(0xeb)
	held.captured()
	_, in := held.toCheck()
	limits := serveViewLimits
	limits.Ledger = ledgerLimit
	check := func() error {
		_, _, err := rollback.Check(t.Context(), in, held.controls(in), limits)
		return err
	}
	if err := check(); err != nil {
		t.Fatal(err)
	}
	for _, c := range in.Components {
		for _, e := range s.s.allow.Entries {
			if e.Dataset != c.Dataset || e.Role != "control" {
				continue
			}
			for _, name := range startFiles(t, c.Target) {
				dir, base := filepath.Split(name)
				if filepath.Base(dir) != "digests" {
					continue
				}
				number, rest, _ := strings.Cut(base, "-")
				for n := range 40 {
					other := fmt.Sprintf("%0*d-%s", len(number), 900+n, rest)
					if err := os.WriteFile(filepath.Join(dir, other), []byte("damaged"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
	}
	if err := check(); err != nil {
		t.Errorf("the set is refused for starts that it does not need: %v", err)
	}
}

// The files of the start are damaged in every directory: no view of other bytes.
func TestRvTxnDamagedFilesOfTheStart(t *testing.T) {
	s := newTxnSets(t)
	s.makes(3, 1, 2)
	s.x.x.file(1, "with data", strings.Repeat("the bytes of a file ", 400))
	s.want["with data"] = true
	held := s.s.set(0xec)
	held.captured()
	_, in := held.toCheck()
	limits := serveViewLimits
	limits.Ledger = ledgerLimit
	parts := map[string][]string{}
	for _, c := range in.Components {
		for _, e := range s.s.allow.Entries {
			if e.Dataset == c.Dataset && e.Role == "control" {
				names, err := filepath.Glob(filepath.Join(c.Target, "transactions", "starts", "parts", "*"))
				if err != nil {
					t.Fatal(err)
				}
				for _, name := range names {
					parts[filepath.Base(name)] = append(parts[filepath.Base(name)], name)
				}
			}
		}
	}
	tried := 0
	for base, names := range parts {
		whole, err := os.ReadFile(names[0])
		if err != nil {
			t.Fatal(err)
		}
		if len(whole) == 0 {
			continue
		}
		raw := slices.Clone(whole)
		raw[len(raw)-1] ^= 1
		for _, name := range names {
			if err := os.WriteFile(name, raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := rollback.Check(t.Context(), in, held.controls(in), limits); err != nil {
			tried++
		} else {
			t.Logf("%s of %d directories is not of the set", base, len(names))
		}
		for _, name := range names {
			if err := os.WriteFile(name, whole, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if tried < 2 {
		t.Errorf("%d of %d parts count", tried, len(parts))
	}
	if _, _, err := rollback.Check(t.Context(), in, held.controls(in), limits); err != nil {
		t.Fatal(err)
	}
}

// Transactions, a rollback, transactions, and a rollback to a set of that, whose files are those of the second one.
func TestRvTxnASecondRollback(t *testing.T) {
	_, s := goneBack(t, 0x7d)
	s.makes(3, 1, 2)
	s.moved("file 0", "moved 0")
	last := s.x.changes("file 1", 100)
	delete(s.want, "file 1")
	s.want[last] = true
	y := rv3Rolls(s.snapshotLab, 0xc4, 1, 2)
	y.ready(0x83)
	s.snapshotLab = y.snapshotLab
	s.x.x.number, s.x.x.at = 0, 0
	s.x.x.register()
	s.makes(2, 2)
	y.has(1, 2)
	s.x.x.shows(2, last, "99")
	s.moved("moved 0", "file 0")
	s.takes(0xc5)
	s.takenOver()
	s.x.firstRead(2)
	s.x.x.at = 1
	s.x.x.register()
	s.moved("file 2", "moved 2")
	y.has(2)
	s.takes(0xc6)
}

// A set was taken and is discarded, and the volume goes on over many starts. Each node trims each journal as without a set, A its own one too.
func TestRvTxnTheTrimGoesOnBehindASet(t *testing.T) {
	s := newTxnSets(t)
	s.makes(3, 1, 2)
	s.takes(0xed)
	s.discards(0xed, "CAPTURED")
	s.x.changes(s.x.changesAt(1, "file 1", 150), 150)
	trims := map[string]int64{}
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end) && len(trims) < 9; time.Sleep(200 * time.Millisecond) {
		for m := range 3 {
			for _, x := range s.x.x.retention(m).Streams {
				if x.Trims > 0 {
					trims[fmt.Sprintf("daemon %d, journal of %s", m, x.StreamOrigin)] = int64(x.Trims)
				}
			}
		}
	}
	if len(trims) < 9 {
		for _, x := range s.x.x.retention(0).Streams {
			t.Logf("daemon 0: %+v", x)
		}
		t.Errorf("only %d of 9 journals and copies were ever trimmed: %v", len(trims), trims)
	}
}

// A decided one transaction, and then the daemons ended. Each old directory can be stated as a whole, or the volume never goes back to its set.
func TestRvTxnAStatementBehindOneTransaction(t *testing.T) {
	for _, n := range []int{0, 1} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			s := newTxnSets(t)
			s.makes(3, 1, 2)
			x := rollingOf(s.snapshotLab, func(*snapshotLab) {
				if n > 0 {
					s.x.moves("file 0", "moved 0")
				}
			})
			for m := range x.configs {
				x.unlocked(m)
				if _, err := x.at(m, "rollback-state"); err != nil {
					t.Errorf("daemon %d: %v", m, err)
				}
			}
		})
	}
}

// An ID of before the set, with transactions: behind a takeover too nobody may say that nothing was done (TestRvTheAnswerBehindARollbackAndATakeover).
func TestRvTxnTheAnswerBehindARollbackAndATakeover(t *testing.T) {
	x, s := goneBack(t, 0x7f)
	s.makes(2, 1, 2)
	if _, ok, err := x.serves[2].node.EarlierAnswer(t.Context(), uuidN(0x99)); ok || err == nil {
		t.Errorf("under the restored authority: %v, %v", ok, err)
	}
	s.takenOver()
	if _, ok, err := x.serves[2].node.EarlierAnswer(t.Context(), uuidN(0x99)); ok || err == nil {
		t.Errorf("behind the takeover: %v, %v", ok, err)
	}
}
