package normalnode

import (
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/storage"
)

// Each write that a client was told of is in the recovery from the starts, by its name, and a declined one is not. Here B
// forgot what lies below the start and was sealed, so the full replay (cutWorld.recovered) goes without the seal: that
// replay alone would not show that the recovery lost what only B's seal has.
func TestReview6f2EachAnsweredWriteIsInTheRecovery(t *testing.T) {
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprint("B dies too ", both), func(t *testing.T) {
			w := newDueWorld(t, 7900)
			w.open()
			for n := range 8 {
				w.writes(1)
				if n%3 == 0 {
					w.move(0)
				}
				w.tries(0, "nothing", "at all")
			}
			w.declined()
			w.roomy()
			if w.forgotten() == 0 {
				t.Fatal("nothing was forgotten")
			}
			w.more() // no node steps behind it: only the disks of its origin and the memory of the other node have it for sure
			w.stop2()
			w.cut(both)
			got, whole := w.recovered()
			sameHistory(t, "from the starts", got, whole)
			has := func(name string) bool {
				return slices.ContainsFunc(got.history.Images()[0].Image.Entries, func(e storage.Entry) bool { return e.Name == name && e.Target != nil })
			}
			for n := range w.cutWorld.writes {
				for _, of := range []string{"theirs", "own"} {
					if name := fmt.Sprint(of, " ", n+1); !has(name) {
						t.Errorf("%q was answered, and the recovery lacks it", name)
					}
				}
			}
			if w.cutWorld.writes < 9 || has("nothing") || slices.ContainsFunc(w.log, has) {
				t.Errorf("%d writes; or an effect that nobody had", w.cutWorld.writes)
			}
		})
	}
}

// What another node than B says of B's roles frees no room.
func TestReview6f2OnlyBSaysWhatBForgot(t *testing.T) {
	b, other, hash := record.UUID{2}, record.UUID{3}, record.Hash{1}
	s := &startRound{hash: hash, partner: b}
	c := &CatchUp{}
	c.starts.Store(s)
	if c.heardStart(other, hash, record.OrderStartProven{Below: 9}); s.let != 0 {
		t.Fatalf("another node's word counts: %d", s.let)
	}
	if c.heardStart(b, hash, record.OrderStartProven{Below: 5}); s.let != 5 {
		t.Fatalf("B's word: %d", s.let)
	}
	// Where the word is about B's origin too, B's own digest of the start that A asked for says what its roles let go.
	digest := record.Hash{9}
	s.answers, s.voices = true, map[record.UUID]*voice{b: {asked: keepstore.KeptStart{Serial: 20, Digest: digest}}}
	for _, p := range []record.OrderStartProven{{Serial: 20, Digest: record.Hash{8}, Below: 6}, {Serial: 20, Digest: digest}, {Serial: 19, Digest: digest, Below: 6}} {
		if c.heardStart(b, hash, p); s.let > 6 {
			t.Fatalf("%+v frees the room below %d", p, s.let)
		}
	}
	if c.heardStart(b, hash, record.OrderStartProven{Serial: 20, Digest: digest, Below: 7}); s.let != 20 || s.belowOf(b, s.voices[b]) != 7 {
		t.Fatalf("B keeps start 20 and awaits slot 7: %d, %d", s.let, s.belowOf(b, s.voices[b]))
	}
}
