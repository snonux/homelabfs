//go:build linux

package daemoncli

// Attacks of the review of slice 3c (docs/design/Fourth-node.md). RV_SEED repeats a run.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// makers are clients behind a takeover: each writes one record of 8 bytes after the other into a file of its own, and notes those that it was told of.
// They make no files: a create leaves a handle open, and then A makes no checkpoint and takes 63 changes only.
type makers struct {
	c    *reviewCuts
	tag  string
	stop chan struct{}
	wg   sync.WaitGroup
	mu   sync.Mutex
	told map[int][]int
	hung int
}

func (c *reviewCuts) makes(tag string, nodes ...int) *makers {
	w := &makers{c: c, tag: tag, stop: make(chan struct{}), told: map[int][]int{}}
	for _, m := range nodes {
		file, client := c.p.must(m, createCommand(c.p.root(m), tag+itoa(m))).Attr.Object, c.serves[m].node.Client()
		w.wg.Go(func() {
			for i := 0; ; i++ {
				select {
				case <-w.stop:
					return
				case <-time.After(3 * time.Millisecond):
				}
				q := fsapi.NewRequest(clientRoot)
				if client.Dispatch(context.Background(), q, fsapi.Command{Operation: fsapi.Write, Mount: uuidN(7), Object: file, Offset: int64(i) * 8, Data: fmt.Appendf(nil, "%08d", i+1)}) != nil {
					time.Sleep(20 * time.Millisecond)
					continue
				}
				ctx, end := context.WithTimeout(context.Background(), 50*time.Second)
				r, err := q.Completion().Wait(ctx)
				end()
				w.mu.Lock()
				if err != nil {
					w.hung++
				} else if r.Code == fsapi.OK {
					w.told[m] = append(w.told[m], i)
				}
				w.mu.Unlock()
				if err != nil {
					return
				}
			}
		})
	}
	return w
}

func (w *makers) count(m int) int { w.mu.Lock(); defer w.mu.Unlock(); return len(w.told[m]) }

func (w *makers) moves(m int) {
	was := w.count(m)
	w.c.p.await(fmt.Sprintf("more writes of %d behind %d", m, was), func() bool { return w.count(m) >= was+5 })
}

func (w *makers) ends() { close(w.stop); w.wg.Wait() }

func (w *makers) kept(at int) {
	t, p := w.c.t, w.c.p
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	for m, told := range w.told {
		file := p.must(at, fsapi.Command{Operation: fsapi.Lookup, Parent: p.root(at), Name: w.tag + itoa(m), Unreferenced: true}).Attr.Object
		var got []byte
		for {
			r := p.must(at, fsapi.Command{Operation: fsapi.Read, Object: file, Offset: int64(len(got)), Size: 4096})
			if len(r.Data) == 0 {
				break
			}
			got = append(got, r.Data...)
		}
		var lost []int
		for _, i := range told {
			if len(got) < 8*i+8 || string(got[8*i:8*i+8]) != fmt.Sprintf("%08d", i+1) {
				lost = append(lost, i)
			}
		}
		t.Logf("node %d was told of %d writes, the last %d; %d hung; the file has %d bytes", m, len(told), told[len(told)-1], w.hung, len(got))
		if len(lost) > 0 {
			t.Errorf("LOST: %d acknowledged writes of node %d: %v", len(lost), m, lost)
		}
	}
}

// behindOne is a lab in which A was lost and is back as a keeper of copies, and D is back and serves, under B and C.
func behindOne(t *testing.T) (*reviewCuts, record.Hash) {
	ofFour(t)
	c := newReviewCuts(t)
	c.p.limit = 60 * time.Second
	c.secondDisk()
	c.p.write(1, 2, 3)
	c.stopOne(3)
	c.stopOne(0)
	c.approvesEach(c.begins(2))
	if s := c.isOver(); s.State != "FINISHED" {
		t.Fatalf("%+v", s)
	}
	c.p.ends()
	c.p.await("the first write", func() bool { return c.serves[1].node.Replication().FirstWriteWait() == nil })
	second := c.authorityIs(1, 2)
	for _, m := range []int{0, 3} {
		c.comesBackFrom(2, m, second)
	}
	c.writesAt(2, "c", 3)
	c.writesAt(3, "d", 3)
	return c, second
}

// next runs the takeover without node lost at node at.
func (c *reviewCuts) next(at, lost int, hash record.Hash, more ...string) {
	c.t.Helper()
	c.mu.Lock()
	c.at, c.lost = at, c.node(lost)
	c.mu.Unlock()
	named := append([]string{"--volume", c.configs[at].VolumeID, "--lost-node", c.configs[lost].NodeID, "--authority", hexHash(hash)}, more...)
	var attempt string
	last := ""
	c.p.await("a command that is taken", func() bool {
		r, _, err := c.give(at, "takeover-start", named...)
		if s := fmt.Sprintf("%+v %v", r.Refused, err); s != last {
			last = s
			c.t.Log(s)
		}
		attempt = r.Attempt
		return err == nil && attempt != ""
	})
	c.approvesEach(attempt)
	if s := c.isOver(); s.State != "FINISHED" {
		c.t.Fatalf("%+v", s)
	}
}

func (c *reviewCuts) takesAt(m int, name string) {
	c.t.Helper()
	p := c.p
	p.await("a write at "+nameOf(m), func() bool {
		_, err := p.call(m, clientRoot, createCommand(p.root(m), name))
		return err == nil || errors.Is(err, fsapi.Exists)
	})
}

// ownFrames are the files with frames of D's own journals on its disk, of the youngest epoch or of any.
func (c *reviewCuts) ownFrames(m int) (names []string) {
	root := filepath.Join(c.configs[m].ControlDir, "normal-journal", "origin-v3")
	_ = filepath.WalkDir(root, func(name string, d fs.DirEntry, err error) error {
		if err == nil && filepath.Ext(name) == ".hfsn" && strings.Contains(name, c.configs[m].NodeID) {
			names = append(names, strings.TrimPrefix(name, root))
		}
		return nil
	})
	return names
}

// D serves and writes behind the takeover, its links flap, and its last writes are at one other disk only. Then nodes are lost.
func TestRv3cFlap(t *testing.T) {
	for _, how := range []string{"B", "BD", "CD", "C"} {
		t.Run(how, func(t *testing.T) {
			r := rand.New(rand.NewPCG(reviewSeed(t), 3))
			c, second := behindOne(t)
			w := c.makes("x", 2, 3)
			w.moves(3)
			c.flaps(r, time.Duration(3000+r.IntN(5000))*time.Millisecond)
			if r.IntN(3) > 0 { // the last ones of D are at the former A only
				t.Log("C is cut from D")
				c.cut(3, 0, false)
				c.cut(3, 1, false)
				c.cut(3, 2, true)
				w.moves(3)
			}
			switch how {
			case "B", "BD":
				c.isolates(1)
				if how == "BD" {
					c.isolates(3)
					c.stopOne(3)
				}
				c.stopOne(1)
				w.ends()
				c.next(0, 1, second)
				c.takesAt(0, "third")
				w.kept(0)
			default:
				c.isolates(2)
				if how == "CD" {
					c.isolates(3)
					c.stopOne(3)
				}
				c.stopOne(2)
				w.ends()
				c.next(1, 2, second, "--owner-stays")
				c.takesAt(0, "third")
				w.kept(0)
			}
			for a := range 4 {
				for b := range a {
					c.cut(a, b, false)
				}
			}
			if how == "B" || how == "C" {
				c.stopOne(3)
			}
			lead, pair := 2, 0
			if how == "C" || how == "CD" {
				lead, pair = 1, 0
			}
			c.comesBackFrom(pair, 3, c.authorityIs(lead, pair))
			c.writesAt(3, "again", 80)
			w.kept(3)
		})
	}
}

// D served and wrote, and loses its disk under the same authority. Its next launch, on an empty one, gets no right, writes nothing, and holds nobody up.
// Then B is lost under it.
func TestRv3cDisk(t *testing.T) {
	c, second := behindOne(t)
	w := c.makes("x", 2, 3)
	w.moves(3)
	w.ends()
	c.stopOne(3)
	c.losesDisk(3)
	c.bringsNewDisk(2, 3, 4)
	c.mu.Lock()
	c.rig.Boot(c.node(3), 99, true)
	c.mu.Unlock()
	c.boots(3, c.configs[3].AllOriginTakeoverGuestLaunch)
	c.p.startsOnCopy(3)
	c.p.await("D under the authority of now", func() bool {
		_, has, ok := c.serves[3].node.Replication().InstalledAuthority()
		return ok && has == second
	})
	if _, err := c.p.call(3, clientRoot, createCommand(c.p.root(2), "second launch")); !errors.Is(err, fsapi.Unsupported) {
		t.Errorf("a client of D's second launch: %v", err)
	}
	c.writesAt(2, "far", 150)
	if got := c.ownFrames(3); len(got) != 0 {
		t.Errorf("the second launch wrote %v", got)
	}
	w.kept(2)
	c.isolates(1)
	c.stopOne(1)
	c.next(0, 1, second, "--stops-recorded")
	c.takesAt(0, "third")
	w.kept(0)
}

// D starts with the file of the authority alone, and waits. The base comes while it waits, or D is started again with both: that start did not count.
func TestRv3cNoBase(t *testing.T) {
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprint(late), func(t *testing.T) { startsWithoutBase(t, late) })
	}
}

func startsWithoutBase(t *testing.T, late bool) {
	ofFour(t)
	l := &coldLab{wholeLab: newWholeLabWith(t, nil)}
	p := l.p
	l.secondDisk()
	p.write(1, 2, 3)
	l.stopOne(3)
	l.stopOne(0)
	l.approvesEach(l.begins(2))
	if c := l.isOver(); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	p.ends()
	l.servesAgain()
	r, _, err := l.give(2, "takeover-base", "--volume", l.configs[2].VolumeID)
	if err != nil {
		t.Fatal(err)
	}
	l.mu.Lock()
	l.rig.Boot(l.node(3), 70, true)
	l.mu.Unlock()
	l.boots(3, l.configs[3].AllOriginTakeoverGuestLaunch)
	p.ontoCopy(3)
	put := func(base bool) {
		for _, name := range r.Files {
			if strings.Contains(name, ".base-") != base {
				continue
			}
			raw, err := os.ReadFile(name)
			if err = errors.Join(err, os.WriteFile(filepath.Join(filepath.Dir(l.configs[3].AllOriginAuthority), filepath.Base(name)), raw, 0o600)); err != nil {
				t.Fatal(err)
			}
		}
	}
	put(false)
	p.starts(3)
	p.await("D waits for the base", func() bool {
		h := l.serves[3].node.AdminNotInstalled()
		return h != nil && strings.Contains(fmt.Sprintf("%+v", h), "takeover-base")
	})
	t.Logf("%+v", l.serves[3].node.AdminNotInstalled())
	if late {
		put(true)
		p.await("D under the successor", func() bool { return l.serves[3].node.Replication().Installed() })
		l.writesAt(3, "late", 3)
		return
	}
	l.stopOne(3)
	put(true)
	l.startsHere(3)
	p.await("D under the successor", func() bool { return l.serves[3].node.Replication().Installed() })
	l.writesAt(3, "both", 3)
}

// D is cut off in the middle of its writes and ends. Its second launch, on the same disk, brings what was left. The writes of C go on, or wait for a
// takeover if D had a slot open. Then B is lost under the second launch, and everything that a client was told of is there.
func TestRv3cAgain(t *testing.T) {
	r := rand.New(rand.NewPCG(reviewSeed(t), 4))
	c, second := behindOne(t)
	w := c.makes("x", 2, 3)
	w.moves(3)
	c.flaps(r, time.Duration(1000+r.IntN(2000))*time.Millisecond)
	for p := range 3 {
		c.cut(3, p, false)
	}
	w.moves(3)
	time.Sleep(time.Duration(r.IntN(50)) * time.Millisecond)
	for _, p := range r.Perm(3) { // B alone hears of the last ones, or nobody
		c.cut(3, p, true)
		time.Sleep(time.Duration(r.IntN(15)) * time.Millisecond)
	}
	c.stopOne(3)
	for p := range 3 {
		c.cut(3, p, false)
	}
	l := &coldLab{wholeLab: c.wholeLab}
	for range 2 { // and a third launch
		l.startsHere(3)
		c.p.await("D under the successor", func() bool {
			_, has, ok := c.serves[3].node.Replication().InstalledAuthority()
			return ok && has == second
		})
		if err := c.serves[3].node.Replication().Ready(); err != nil {
			t.Log(err)
		}
		at := w.count(2)
		time.Sleep(3 * time.Second)
		t.Logf("C wrote %d more beside the next launch of D", w.count(2)-at)
		c.stopOne(3)
	}
	l.startsHere(3)
	c.isolates(1)
	c.stopOne(1)
	w.ends()
	c.next(0, 1, second)
	c.takesAt(0, "third")
	w.kept(0)
}

// All four go down while D serves behind the takeover, and its last writes are at the former A only. The cold start at C has them, D serves again.
func TestRv3cCold(t *testing.T) {
	c, second := behindOne(t)
	w := c.makes("x", 2, 3)
	w.moves(3)
	c.cut(3, 2, true)
	w.moves(3)
	w.ends()
	l := &coldLab{wholeLab: c.wholeLab}
	for _, m := range []int{3, 1, 2, 0} {
		l.goesDown(m)
	}
	c.cut(3, 2, false)
	l.rises(0, 141)
	l.rises(2, 142)
	c.p.await("both under the second authority", func() bool {
		return c.serves[0].node.Replication().Installed() && c.serves[2].node.Replication().Installed()
	})
	c.next(0, 1, second, "--cold")
	c.takesAt(0, "third")
	w.kept(0)
	c.comesBackFrom(0, 3, c.authorityIs(2, 0))
	c.writesAt(3, "again", 70)
	w.kept(3)
}

// The daemon of the former A, which keeps copies, is started again on its disk, as in every upgrade. B and C take its next launch. D does not: it came
// behind the takeover itself (FollowSuccessor), so nobody told its endpoint and its authorizer that any launch of A may come (successorServer.enters does).
// D goes on with its writes and the others do. Then C is away: A is there, and could confirm the writes of D.
func TestRv3cKeeper(t *testing.T) {
	for _, writer := range []int{2, 3} {
		t.Run(nameOf(writer), func(t *testing.T) {
			c, _ := behindOne(t)
			l := &coldLab{wholeLab: c.wholeLab}
			c.stopOne(0)
			l.startsHere(0)
			c.p.await("A under the successor", func() bool { return c.serves[0].node.Replication().Installed() })
			for _, m := range []int{1, 2} {
				c.p.await("the copy of "+nameOf(m)+" at A", func() bool { return c.p.behind(m, 0) == 0 })
			}
			for _, m := range []int{1, 2, 3} {
				t.Logf("a session of %s with the next launch of A: %v", nameOf(m), c.serves[m].node.Replication().SessionReady(c.session(m, 0)))
			}
			file := c.p.must(writer, createCommand(c.p.root(writer), "far")).Attr.Object
			for i := range 150 {
				at := time.Now()
				q := fsapi.NewRequest(clientRoot)
				err := c.serves[writer].node.Client().Dispatch(t.Context(), q, fsapi.Command{Operation: fsapi.Write, Mount: uuidN(7), Object: file, Data: []byte("write " + itoa(i))})
				if err == nil {
					ctx, end := context.WithTimeout(t.Context(), 40*time.Second)
					var r fsapi.Result
					if r, err = q.Completion().Wait(ctx); err == nil && r.Code != fsapi.OK {
						err = r.Code
					}
					end()
				}
				if err != nil {
					lag, lerr := c.serves[1].catchUp.AdminReplicationLag(t.Context())
					t.Errorf("write %d at %s: %v after %v; retirement at B: %+v %v", i, nameOf(writer), err, time.Since(at), lag.Retirement, lerr)
					t.Logf("B: %s", c.logs[1].String())
					t.Logf("D: %s", c.logs[3].String())
					break
				}
			}
			c.isolates(2)
			time.Sleep(3 * time.Second)
			_, err := c.p.call(3, clientRoot, createCommand(c.p.root(2), "without C"))
			t.Logf("a write of D without C, with B and A there: %v", err)
			if err != nil {
				t.Errorf("D takes no write, and A would confirm it: %v", err)
			}
		})
	}
}

// The same without the restart of A: D goes on without C.
func TestRv3cKeeperStays(t *testing.T) {
	c, _ := behindOne(t)
	c.isolates(2)
	time.Sleep(3 * time.Second)
	if _, err := c.p.call(3, clientRoot, createCommand(c.p.root(1), "without C")); err != nil {
		t.Errorf("D without C: %v", err)
	}
}

// A is started again, and D writes on. Then B is lost, alone or with D.
func TestRv3cKeeperNext(t *testing.T) {
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprint(both), func(t *testing.T) {
			c, second := behindOne(t)
			l := &coldLab{wholeLab: c.wholeLab}
			c.stopOne(0)
			l.startsHere(0)
			c.p.await("A under the successor", func() bool { return c.serves[0].node.Replication().Installed() })
			w := c.makes("x", 2, 3)
			for range 6 {
				w.moves(3)
			}
			time.Sleep(5 * time.Second)
			copied := 0
			_ = filepath.WalkDir(filepath.Join(c.configs[0].ControlDir, "normal-journal", "replica-v3"), func(name string, d fs.DirEntry, err error) error {
				if err == nil && filepath.Ext(name) == ".hfsn" && strings.Contains(name, c.configs[3].NodeID) {
					copied++
				}
				return nil
			})
			t.Logf("D was told of %d writes; its journals have %d files, and the copies at A %d", w.count(3), len(c.ownFrames(3)), copied)
			c.isolates(1)
			if both {
				c.isolates(3)
				c.stopOne(3)
			}
			c.stopOne(1)
			w.ends()
			c.next(0, 1, second)
			c.takesAt(0, "third")
			w.kept(0)
		})
	}
}
