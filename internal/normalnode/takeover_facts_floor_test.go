package normalnode

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// Found by 9f: a C that was started again behind its answer said for a moment that it runs under no authority and that only a
// successor helps, as etcd had not answered the read of its floor yet. That is a wait of its own, with its own line.
func TestOwnFactsOfALaterLaunchBeforeItsFloor(t *testing.T) {
	h := gateAnswered(t)
	h.grants.say(errAway)
	n := h.start()
	h.held(n, HeldGates, FloorWaiting)
	f := h.facts(n)
	if !slices.Equal(f.Answered, []record.UUID{id(92)}) || !slices.Equal(factNames(f), noJournals) {
		t.Fatalf("%v %+v", f.Answered, f.Blocks)
	}
	if !slices.ContainsFunc(f.Blocks, func(b takeover.Line) bool {
		return b.Name == BlockDiscovery && strings.Contains(b.Reason, FloorWaiting) && strings.Contains(b.Needs, "etcd")
	}) {
		t.Fatalf("nothing waits for etcd: %+v", f.Blocks)
	}
}
