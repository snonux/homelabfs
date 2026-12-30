package normalnode

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// review6e1Trimmed is a world whose disks are trimmed below an agreed start, behind a power cut of A and B.
func review6e1Trimmed(t *testing.T, seed uint64) (*begunWorld, madeStart) {
	t.Helper()
	w := newBegunWorld(t, seed)
	w.turn("a")
	w.turn("b")
	one := w.start()
	w.turn("c")
	w.agree(one, 0, 1, 2)
	w.cut(true)
	w.trimAt(w.loaded(one), false)
	return w, one
}

// P1: no store of the starts is handed in, and the journals are trimmed. The refusal has to ask for the stores: that is
// what helps. It said "The recovery does not read that yet, and no step of an operator changes it", since errNoStart
// came with UNSUPPORTED.
func TestReview6e1ARefusalForAMissingStartAsksForIt(t *testing.T) {
	w, _ := review6e1Trimmed(t, 6401)
	w.given = nil
	err := w.lookInstall(w.authority)
	if !errors.Is(err, errNoStart) || !errors.Is(err, fsapi.Unavailable) {
		t.Fatal(err)
	}
	if errors.Is(err, fsapi.Unsupported) || strings.Contains(err.Error(), "no step of an operator changes it") {
		t.Errorf("the advice is wrong: %v", err)
	}
	w.given = []int{0, 1, 2}
	if err := w.lookInstall(w.authority); err != nil {
		t.Fatalf("with the stores: %v", err)
	}
}

// P2: the last frame of A's journal is damaged. The full replay names it. From a start the disk was said to be "in an
// older state", so somebody would look for a newer disk, which there is none.
func TestReview6e1ADamagedJournalIsNotCalledAnOlderState(t *testing.T) {
	w, one := review6e1Trimmed(t, 6402)
	sources := w.loaded(one).Checkpoint.Manifest.Sources
	i := slices.IndexFunc(sources, func(c record.SourceCut) bool { return c.Stream.Origin == w.nodes[roleA].launch.Node })
	dir := segment.OriginDirectory(sources[i].Stream)
	names, err := journalFiles(t.Context(), w.disks[roleA], dir)
	if err != nil {
		t.Fatal(err)
	}
	names = slices.DeleteFunc(names, func(n string) bool { return !strings.HasSuffix(n, ".hfsn") })
	last := fmt.Sprintf("%s/%s", dir, slices.Max(names))
	if err := w.disks[roleA].Unlink(t.Context(), last); err != nil {
		t.Fatal(err)
	}
	w.put(w.disks[roleA], last, []byte("this is no frame"))
	_, err = w.recovered(tries)
	if !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("it does not wait: %v", err)
	}
	if strings.Contains(err.Error(), "older state") || !strings.Contains(err.Error(), "corruption") {
		t.Errorf("the refusal does not name the damage: %v", err)
	}
}
