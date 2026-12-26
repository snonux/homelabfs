package normalnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Tests of slice 3c of part 9 of the transactions: B's copy of A's stream on B's disk is a
// journal copy of A for the slots that B released (items 1, 2 and 4).

// releasedWorld is a power world whose B releases: its disk is asked through onDisk, which
// the test sets once it put A's frames there (copyTo). The power world has no receiver.
type releasedWorld struct {
	*powerWorld
	onDisk atomic.Bool
}

func newReleasedWorld(t *testing.T, seed uint64) *releasedWorld {
	t.Helper()
	w := &releasedWorld{}
	w.powerWorld = newPowerWorldWith(t, seed, vfs.Lose, func(c *RoleConfig) {
		c.holds = func(context.Context, []record.NormalRef) error {
			if !w.onDisk.Load() {
				return receiver.ErrNotYet
			}
			return nil
		}
	})
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	return w
}

// release copies A's journal to B's disk and lets B release what may go. It returns the
// number of slots that B's ordinary role still holds and the number of its receipts.
func (w *releasedWorld) release() (held, receipts int) {
	w.t.Helper()
	w.copyTo(roleB)
	w.onDisk.Store(true)
	b := w.nodes[roleB].r
	if mine, err := b.releaseOwn(); !mine || err != nil {
		w.t.Fatalf("B's release: mine %v, %v", mine, err)
	}
	w.onDisk.Store(false)
	p := b.roles.partners.of(b.hash)
	p.lock.Lock()
	defer p.lock.Unlock()
	return len(p.Writes().Retained()), len(p.receipts.choices)
}

// withoutAsDisk hides the disk of A's node from the evidence: it cannot be read.
func (w *releasedWorld) withoutAsDisk() {
	old := w.launches[roleA][0].Node
	w.hide = func(e *runEvidence) {
		e.Disks = slices.DeleteFunc(e.Disks, func(d sealedDisk) bool { return d.Reporter.Node == old })
	}
}

// read is what origintxn.Recover reads from the evidence as the node builds it.
func (w *releasedWorld) read() (*origintxn.Recovered, error) {
	w.t.Helper()
	return origintxn.Recover(w.ownEvidence())
}

// noSuccessor requires that the node itself still refuses a successor without A's disk, by
// the name of A's ledger: the transactions of B and C had their copies in A's RAM, and
// nobody has A's grants. That rule is older than own writes, and B's disk does not lift it.
func (w *releasedWorld) noSuccessor() {
	w.t.Helper()
	_, err := w.recoverOwn()
	if !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "nobody has the ledger of A") {
		w.t.Fatalf("the node without A's disk: %v", err)
	}
}

// An own write is answered and B lets it go: B's RAM has its choice alone, and B's disk has
// the fragment and the result. Then A loses its power and its disk cannot be read. B lives
// and seals. The recovery reads the write as COMMIT with its result from B's seal and B's
// disk, as an effect of the history. Before slice 3c it waited for "the fragment of its
// grant". The node still begins no successor: nobody has A's ledger.
func TestAReleasedOwnWriteIsReadFromBsDiskWithoutAsDisk(t *testing.T) {
	w := newReleasedWorld(t, 151)
	write := w.asks("own")
	if s := write.status(); !effect(s) {
		t.Fatalf("the write: %+v", s)
	}
	if held, receipts := w.release(); held != 0 || receipts != 1 {
		t.Fatalf("B holds %d slots and %d receipts behind the release", held, receipts)
	}
	w.cut(false)
	if r, err := w.read(); err != nil || len(r.OwnWrites()) != 1 || len(r.Unledgered()) != 0 {
		t.Fatalf("with A's disk: %v", err)
	}
	w.withoutAsDisk()
	r, err := w.read()
	if err != nil {
		t.Fatalf("without A's disk: %v", err)
	}
	own, effects := r.OwnWrites(), r.Effects()
	if len(own) != 1 || own[0].Operation != write.operation || !own[0].Commit || own[0].Result == nil {
		t.Fatalf("without A's disk the recovery reads %+v", own)
	}
	if len(effects) == 0 || effects[len(effects)-1].Own == nil || effects[len(effects)-1].Own.Grant != own[0].Grant {
		t.Fatalf("the released write is not the last effect: %+v", effects)
	}
	if len(r.Unledgered()) != 1 {
		t.Fatalf("without A's disk %d authorities are without a ledger", len(r.Unledgered()))
	}
	w.noSuccessor()
}

// The same, and B's disk does not have the fragment that B's choice names: it has nothing of
// A's stream, or another frame at the fragment's place. The recovery waits for the fragment:
// the write was answered, and its bytes are not there.
func TestAReleasedOwnWriteWhoseFragmentBsDiskLacksIsRefused(t *testing.T) {
	for _, how := range []string{"nothing", "another frame"} {
		t.Run(how, func(t *testing.T) {
			w := newReleasedWorld(t, 153)
			if s := w.asks("own").status(); !effect(s) {
				t.Fatalf("the write: %+v", s)
			}
			if held, receipts := w.release(); held != 0 || receipts != 1 {
				t.Fatalf("B holds %d slots and %d receipts behind the release", held, receipts)
			}
			w.cut(false)
			dir, frames := w.copyTo(roleB) // the same bytes again, for the names
			to := "replica-v3/" + strings.TrimPrefix(dir, "origin-v3/")
			for i, name := range frames {
				f, err := w.disks[roleB].Open(t.Context(), to+"/"+name, os.O_RDWR, 0)
				if err != nil {
					t.Fatal(err)
				}
				if how == "nothing" {
					err = errors.Join(f.Close(), w.disks[roleB].Unlink(t.Context(), to+"/"+name))
				} else if i > 0 { // each frame's bytes one place higher
					raw := make([]byte, 1<<20)
					from, oerr := w.disks[roleA].Open(t.Context(), dir+"/"+frames[i-1], os.O_RDONLY, 0)
					n, _ := from.ReadAt(t.Context(), raw, 0)
					_, werr := f.WriteAt(t.Context(), raw[:n], 0)
					err = errors.Join(oerr, werr, f.Truncate(t.Context(), int64(n)), f.Sync(t.Context()), f.Close(), from.Close())
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			w.withoutAsDisk()
			// A copy with other bytes at a place is in doubt as a whole, and says so first.
			want := map[string]string{"nothing": "a choice without the fragment of its grant", "another frame": "doubtful-disk"}[how]
			if _, err := w.read(); !errors.Is(err, origintxn.ErrWaiting) || !strings.Contains(err.Error(), want) {
				t.Fatalf("without the fragment on B's disk: %v", err)
			}
		})
	}
}

// A release at each step. The first own write is answered and released by B. A's power goes
// at each sync of a second one, B lives and seals, and A's disk cannot be read. The recovery
// reads the first as COMMIT with its result, from B's disk; the second as B's seal has it:
// an answered one as COMMIT. A second recovery from the same evidence reads the same, and
// the node begins no successor.
func TestAReleasedOwnWriteAtEachPowerCutOfTheNext(t *testing.T) {
	two := 0
	for at := 1; ; at++ {
		w := newReleasedWorld(t, 155)
		first := w.asks("first")
		if s := first.status(); !effect(s) {
			t.Fatalf("the first write: %+v", s)
		}
		if held, receipts := w.release(); held != 0 || receipts != 1 {
			t.Fatalf("B holds %d slots and %d receipts behind the release", held, receipts)
		}
		p := w.power[roleA]
		p.mu.Lock()
		p.at = p.syncs + at
		p.mu.Unlock()
		second := w.asks("second")
		cut := w.dark()
		answered := effect(second.status())
		w.net.lose.set(nil)
		w.cut(false)
		w.withoutAsDisk()
		r, err := w.read()
		if err != nil {
			t.Fatalf("cut %d: %v", at, err)
		}
		next, err := w.read()
		if err != nil {
			t.Fatalf("cut %d, the second recovery: %v", at, err)
		}
		own, again := r.OwnWrites(), next.OwnWrites()
		if len(own) == 0 || len(own) > 2 || own[0].Operation != first.operation || !own[0].Commit || own[0].Result == nil || len(again) != len(own) || again[0].Grant != own[0].Grant || r.Baseline() != next.Baseline() {
			t.Fatalf("cut %d: the recovery reads %+v, and then %+v", at, own, again)
		}
		if len(own) == 2 {
			two++
		}
		if answered && (len(own) != 2 || own[1].Operation != second.operation || !own[1].Commit) {
			t.Fatalf("cut %d: the second write was answered, and the recovery reads %+v", at, own)
		}
		w.noSuccessor()
		if !cut {
			if at < 5 || two == 0 {
				t.Fatalf("%d cuts, behind %d of them the second write is read", at, two)
			}
			t.Logf("%d cuts behind a released write; behind %d of them the second write is read too", at-1, two)
			return
		}
	}
}

// X1 with B's disk: an own write was answered and released, A and B lose their power, and
// A's disk cannot be read. Nothing is whole. The recovery is refused by X1's name, and the
// refusal says where the copy on B's disk ends and from which slot on nothing is known. No
// copy, however long, lets a successor begin (part 9, item 2: there is no exception).
func TestWithoutAsDiskAndBsRAMTheRefusalNamesWhereBsCopyEnds(t *testing.T) {
	w := newReleasedWorld(t, 157)
	write := w.asks("own")
	if s := write.status(); !effect(s) {
		t.Fatalf("the write: %+v", s)
	}
	w.release()
	w.cut(true)
	w.copyTo(roleB)              // B's disk kept its copy; the power world syncs no directory of it
	read, _ := w.readOwnWrites() // with A's disk
	if len(read) != 1 {
		t.Fatalf("with A's disk: %+v", read)
	}
	serial := read[0].Serial
	w.kept = nil // what that recovery kept is not there either
	w.withoutAsDisk()
	_, err := w.recoverOwn()
	want := fmt.Sprintf("from slot %d on nothing is known", serial+1)
	if !errors.Is(err, origintxn.ErrOwnUndecided) || !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), want) {
		t.Fatalf("without A's disk and B's RAM, with B's disk: %v; want %q", err, want)
	}
}
