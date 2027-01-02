package normalnode

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/transport"
	"git.buetow.org/homelabfs/internal/vfs"
)

// What the mount at C tells the client of a call in doubt behind a takeover with transactions (r15): the history has the call; or it begins above
// the call, and C has its own result; or nobody has it, so it was not done; or a takeover that C did not hear of came between, so nobody knows.
func TestWhatACallInDoubtIsToldBehindATakeoverWithTransactions(t *testing.T) {
	w := newPowerWorld(t, 9601, vfs.Lose)
	if !w.begin() {
		t.Fatal("dark")
	}
	listed := w.asksOfC("three")
	if _, effect := w.toldC(listed); !effect {
		t.Fatal("C's client was not answered")
	}
	w.cut(true)
	start, err := w.recoverOthers()
	if err != nil {
		t.Fatal(err)
	}

	// The call of which that history knows nothing: C has its result, and the word that it is published was lost.
	x := newPowerWorld(t, 9602, vfs.Lose)
	if !x.begin() {
		t.Fatal("dark")
	}
	x.net.lose.set(func(f transport.Frame) bool {
		m, err := record.DecodeControl(f.Body)
		_, published := m.Payload.(record.Published)
		return err == nil && published && f.Source == x.nodes[roleA].launch.Node
	})
	below := x.asksOfC("four")
	o, err := x.nodes[roleC].r.Origin()
	if err != nil {
		t.Fatal(err)
	}
	if st, there := o.Status(below); !there || st.State != origin.Resulted {
		t.Fatalf("C's call: %+v, %v", st, there)
	}
	if _, told := o.Outcome(below); told {
		t.Fatal("the origin tells a result that is not published")
	}

	old, hash, between := record.Hash{8}, record.Hash{9}, record.Hash{7}
	asks := func(operation record.UUID, before ...record.Hash) (fsapi.Errno, bool, error) {
		r := &Replication{authority: &record.NormalAuthority{RecoveryGeneration: x.authority.RecoveryGeneration, Volumes: x.authority.Volumes}, hash: hash, roles: &roleState{}}
		r.roles.inherited.Store(&succession{hash: hash, before: before, runs: &inheritedRuns{start: start}})
		m := &LabMount{client: &Client{ctx: t.Context(), repl: r}}
		d := &doubt{operation: operation, hash: old, origin: o}
		_, found, err := m.earlier(hash, d)
		told, _ := m.becameOf(fsapi.Cred{}, fsapi.Command{Operation: fsapi.Unlink}, d)
		return told.Code, found, err
	}
	for _, c := range []struct {
		what      string
		operation record.UUID
		before    []record.Hash
		told      fsapi.Errno
		found     bool
		err       error
	}{
		{"the history has it", listed, []record.Hash{old}, fsapi.OK, true, nil},
		{"the history has it, behind two takeovers", listed, []record.Hash{between, old}, fsapi.OK, true, nil},
		{"only C has it", below, []record.Hash{old}, fsapi.OK, true, nil},
		{"only C has it, behind two takeovers", below, []record.Hash{between, old}, fsapi.OK, true, nil},
		{"nobody has it", id(99), []record.Hash{old}, fsapi.Unavailable, false, nil},
		{"nobody has it, behind two takeovers", id(99), []record.Hash{between, old}, fsapi.IO, false, errNotTold},
	} {
		if told, found, err := asks(c.operation, c.before...); told != c.told || found != c.found || !errors.Is(err, c.err) {
			t.Errorf("%s: the client hears %v, found %v, %v", c.what, told, found, err)
		}
	}
}
