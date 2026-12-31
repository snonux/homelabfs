package normalnode

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// newHandoverWorld is an endedWorld whose C has a store of takeovers of its own on its disk with the starts, and no other.
func newHandoverWorld(t *testing.T, seed uint64) (w *cutWorld, ofC func() *keepstore.Takeovers) {
	t.Helper()
	w = newEndedWorld(t, seed)
	others := w.edit
	var own *keepstore.Takeovers
	w.edit = func(m int, c *startsConfig) {
		others(m, c)
		if m != roleC {
			return
		}
		if own != nil {
			_ = own.Close()
		}
		var err error
		if own, err = keepstore.OpenTakeovers(t.Context(), w.disks[roleC], "takeovers", keepstore.Limits{}); err != nil {
			t.Fatal(err)
		}
		c.takeovers, c.old = own, own
	}
	t.Cleanup(func() { _ = own.Close() })
	return w, func() *keepstore.Takeovers { return own }
}

// given are the bytes that B gives for a.
func (w *cutWorld) given(a record.NormalAuthority) (raw []byte) {
	w.t.Helper()
	w.takeovers.mu.Lock() // the nodes look into the same store
	defer w.takeovers.mu.Unlock()
	if err := w.takeovers.on(w.takeovers.disks[roleB], func(s *keepstore.Takeovers) error {
		var out bytes.Buffer
		err := keepstore.Give(w.t.Context(), &out, review6bHash(w.t, a), s, w.stores[roleB])
		raw = out.Bytes()
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	return raw
}

func (w *cutWorld) newSimulator(seed uint64) *vfs.Simulator {
	w.t.Helper()
	d, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose})
	if err != nil {
		w.t.Fatal(err)
	}
	return d
}

// Behind a takeover C comes with a new disk, or without its stores alone. Until it has the start of the takeover nobody makes one,
// and both sides say why. B gives it, and C goes on as the others: all agree on starts, each node trims, what is over
// goes, and the next recovery has the history of the full replay.
func TestANodeWithANewDiskTakesAStart(t *testing.T) {
	for what, journals := range map[string]bool{"a new disk": true, "new stores": false} {
		t.Run(what, func(t *testing.T) {
			w, ofC := newHandoverWorld(t, 710)
			w.serve()
			if !w.work(1) {
				t.Fatal("dark")
			}
			w.known(4)
			w.trimmedAll(nil)
			first := w.authority
			w.stop2()
			w.cut(true)
			if _, err := w.find(func(e *runEvidence) { e.Takeovers = w.takeovers }); err != nil {
				t.Fatal(err)
			}
			w.stop()
			w.aside(roleC)
			_ = ofC().Close()
			w.disks[roleC] = w.newSimulator(711)
			if journals {
				w.powerWorld.disks[roleC] = w.newSimulator(712)
				w.boot(roleC)
			}
			w.serve()
			if !w.work(2) {
				t.Fatal("dark")
			}
			for range 4 {
				w.more()
			}
			w.until("word that C lacks something", func() bool {
				return w.reported(roleC, "WAITING(start)") && w.reported(roleA, "WAITING(start)", w.nodes[roleC].launch.Node.String())
			})
			if at, _ := w.stores[roleA].Agreed(); at.Authority != review6bHash(t, first) {
				t.Fatal("all agree on a start that C cannot have proved")
			}

			raw := w.given(w.authority)
			if err := keepstore.Take(t.Context(), bytes.NewReader(raw), review6bHash(t, first), ofC(), w.stores[roleC]); !errors.Is(err, keepstore.ErrHandover) {
				t.Fatal(err)
			}
			if err := keepstore.Take(t.Context(), bytes.NewReader(raw), review6bHash(t, w.authority), ofC(), w.stores[roleC]); err != nil {
				t.Fatal(err)
			}
			w.known(4)
			w.trimmedAll(nil)
			w.until("removal of what is over", func() bool {
				for m := range w.nodes {
					if err := w.trim(m); err != nil {
						t.Fatal(m, err)
					}
				}
				return w.allEndedGone(first)
			})

			w.stop2()
			w.cut(true)
			got, whole := w.recovered()
			sameHistory(t, "behind it", got, whole)
			// A recovery from C's store alone. C hears of an agreed start last, so the others may have trimmed further.
			got, err := w.find(func(e *runEvidence) {
				e.Starts = []keptStarts{w.stores[roleC]}
				for i := range e.Disks {
					e.Disks[i].Root = w.untrimmed(i)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			sameHistory(t, "from C's start", got, whole)
		})
	}
}

// The limit of it: until all agree on a start of the authority that runs, the next recovery begins at the start of the takeover
// before, and that one needs C's old journal. So it waits, by the name of the journal, and is no other history.
func TestANewDiskBeforeTheFirstStartHoldsATakeover(t *testing.T) {
	w, ofC := newHandoverWorld(t, 720)
	w.serve()
	if !w.work(1) {
		t.Fatal("dark")
	}
	w.known(4)
	w.trimmedAll(nil)
	w.stop2()
	w.cut(true)
	if _, err := w.find(func(e *runEvidence) { e.Takeovers = w.takeovers }); err != nil {
		t.Fatal(err)
	}
	w.stop()
	w.aside(roleC)
	_ = ofC().Close()
	w.disks[roleC] = w.newSimulator(711)
	w.powerWorld.disks[roleC] = w.newSimulator(712)
	w.boot(roleC)
	w.serve()
	if !w.work(2) {
		t.Fatal("dark")
	}
	w.stop2()
	w.cut(true)
	last := w.lineage[len(w.lineage)-1]
	if err := keepstore.Take(t.Context(), bytes.NewReader(w.given(last)), review6bHash(t, last), ofC(), w.stores[roleC]); err != nil {
		t.Fatal(err)
	}
	if _, err := w.find(func(*runEvidence) {}); !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "where the start cuts it: it is in an older state") {
		t.Fatal(err)
	}
}
