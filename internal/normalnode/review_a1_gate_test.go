package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// C's etcd gate is shut while its client's UNLINK ends at A. C waits with the answer, and meanwhile the nodes agree on a start above it.
// Then A is lost, and the history of the successor begins above the UNLINK. C did it and has its result (review of 250b3c90e).
func TestReviewA1AGateThatEndsBelowTheStart(t *testing.T) {
	start, _ := reviewA1Edges(t) // a history without this call
	w := newTakeoverMount(t, 77003)
	w.file("file")
	repl := w.nodes[roleC].r
	g := &EtcdGate{node: w.hosts[roleC], changed: make(chan struct{})}
	repl.etcdGate = g
	old := repl.hashNow()
	g.Open(old)
	w.closesAtRequest(g)
	before := w.published()
	out := w.begins(fsapi.Command{Operation: fsapi.Unlink, Parent: w.root, Name: "file"})
	w.until("the UNLINK to be published", func() bool { return w.published() == before+1 })
	w.waits("the UNLINK at the shut gate", out)
	g.End(old) // the takeover
	w.until("the call to be in doubt", func() bool { return w.clients[roleC].open.Load() == 1 })
	now := record.Hash{9}
	repl.roles.inherited.Store(&succession{hash: now, before: []record.Hash{old}, runs: &inheritedRuns{start: start}})
	repl.mu.Lock()
	repl.hash = now
	repl.mu.Unlock()
	r := w.told("the UNLINK", out)
	if failed := w.mount.Failed(); r.Code != fsapi.OK || failed {
		t.Errorf("C did the UNLINK, the client hears %v, and the mount of all clients is over: %v", r.Code, failed)
	}
}
